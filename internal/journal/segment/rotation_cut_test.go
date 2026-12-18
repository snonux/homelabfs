package segment

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Task b65: a rotation cut short (a65 F1/F2) reopens as a torn tail; a
// genuinely corrupt stream is still refused.

// sealedStream appends n records and seals: the stream ends in its SEAL, as
// after a kill between the SEAL and the next segment's file.
func sealedStream(t *testing.T, s Stream, n int) (*vfs.Simulator, uint64) {
	t.Helper()
	sim := simulator(t, vfs.Config{}, s)
	w, err := NewWriter(context.Background(), sim, s, testOptions(s))
	if err != nil {
		t.Fatal(err)
	}
	for range n {
		mustAppend(t, w, s)
	}
	if err := w.Flush(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := w.Seal(context.Background()); err != nil {
		t.Fatal(err)
	}
	_ = w.Close()
	entries := readAll(t, sim, s)
	return sim, entries[len(entries)-1].Record.Header.Sequence + 1
}

func putFile(t *testing.T, b Backend, name string, data []byte) {
	t.Helper()
	ctx := context.Background()
	f, err := b.Open(ctx, name, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if len(data) > 0 {
		if _, err := f.WriteAt(ctx, data, 0); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	// The name is durable too, so a crash can only undo what recovery does
	// to it later (task b65 review M4).
	if err := b.SyncDir(ctx, path.Dir(name)); err != nil {
		t.Fatal(err)
	}
}

// laterOptions are writer options for a reopen: segment identities that
// the first writer did not use.
func laterOptions(s Stream) Options {
	o := testOptions(s)
	n := byte(100)
	o.NewSegment = func() record.UUID { n++; return id(n) }
	return o
}

func openName(s Stream, first uint64) string {
	return fmt.Sprintf("%s/%020d-open.hfj", s.Directory(), first)
}

// nextSegmentFrames returns the OPEN and first record frame a writer puts
// in the next segment of a sealed stream, from a copy of that stream.
func nextSegmentFrames(t *testing.T, s Stream, n int) (open, rec []byte) {
	t.Helper()
	sim, next := sealedStream(t, s, n)
	w := mustWriter(t, sim, s, laterOptions(s))
	mustAppend(t, w, s)
	if err := w.Flush(context.Background()); err != nil {
		t.Fatal(err)
	}
	entries := readAll(t, sim, s)
	for i, e := range entries {
		if e.Record.Header.Sequence == next {
			return e.Bytes, entries[i+1].Bytes
		}
	}
	t.Fatal("next OPEN not found")
	return nil, nil
}

// TestReopenAfterSealAddsNoFrame is F1: NewWriter on a stream that ends in
// its SEAL adds no frame; the first Append writes the next OPEN and the
// record.
func TestReopenAfterSealAddsNoFrame(t *testing.T) {
	for _, kind := range []uint8{1, 2} {
		t.Run(fmt.Sprint(kind), func(t *testing.T) {
			s := testStream(kind)
			sim, next := sealedStream(t, s, 3)
			before := readAll(t, sim, s)
			w := mustWriter(t, sim, s, laterOptions(s))
			if got := readAll(t, sim, s); len(got) != len(before) {
				t.Fatalf("NewWriter changed the stream: %d frames, had %d", len(got), len(before))
			}
			if _, err := sim.Stat(context.Background(), openName(s, next)); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("NewWriter created the next segment: %v", err)
			}
			if u := w.Usage(); u.Frames != int64(len(before)) {
				t.Fatalf("usage %d frames, stream has %d", u.Frames, len(before))
			}
			r := mustAppend(t, w, s)
			if err := w.Flush(context.Background()); err != nil {
				t.Fatal(err)
			}
			if r.Reference.Position.Sequence != next+1 {
				t.Fatalf("record at %d, want %d after the next OPEN", r.Reference.Position.Sequence, next+1)
			}
			got := readAll(t, sim, s)
			if len(got) != len(before)+2 {
				t.Fatalf("%d frames after one append, want %d", len(got), len(before)+2)
			}
			open, ok := got[len(before)].Record.Payload.(record.SegmentOpen)
			if !ok || open.PreviousSeal == nil || open.PreviousSeal.Position.Sequence != next-1 {
				t.Fatalf("frame %d is not the OPEN citing the SEAL: %#v", next, got[len(before)].Record.Payload)
			}
		})
	}
}

// TestAbandonedNextSegmentIsTornTail is F2: an empty next segment, or one
// holding only a torn OPEN, after a verified SEAL is removed at recovery and
// every frame before it reads back.
func TestAbandonedNextSegmentIsTornTail(t *testing.T) {
	for _, kind := range []uint8{1, 2} {
		open, _ := nextSegmentFrames(t, testStream(kind), 3)
		for _, cut := range []int{0, 1, 20, 143, 144, 145, len(open) - 1} {
			t.Run(fmt.Sprintf("%d/%d", kind, cut), func(t *testing.T) {
				ctx := context.Background()
				s := testStream(kind)
				sim, next := sealedStream(t, s, 3)
				before := readAll(t, sim, s)
				putFile(t, sim, openName(s, next), open[:cut])
				r, err := Recover(ctx, sim, s, RecoveryOptions{})
				if err != nil {
					t.Fatalf("recover: %v", err)
				}
				if r.Next != next || len(r.Segments) == 0 || r.Segments[len(r.Segments)-1].Seal == nil {
					t.Fatalf("recovery next %d (want %d), segments %d", r.Next, next, len(r.Segments))
				}
				if _, err := sim.Stat(ctx, openName(s, next)); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("abandoned segment not removed: %v", err)
				}
				// Removal is durable: the planted file's name was synced
				// (putFile), so a crash that loses unsynced namespace
				// changes would bring it back without the directory sync.
				sim.Crash()
				if _, err := sim.Stat(ctx, openName(s, next)); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("removal not durable: %v", err)
				}
				got := readAll(t, sim, s)
				if len(got) != len(before) {
					t.Fatalf("%d frames, want %d", len(got), len(before))
				}
				for i := range got {
					if !bytes.Equal(got[i].Bytes, before[i].Bytes) {
						t.Fatalf("frame %d changed", i+1)
					}
				}
				w := mustWriter(t, sim, s, laterOptions(s))
				mustAppend(t, w, s)
				if err := w.Flush(ctx); err != nil {
					t.Fatal(err)
				}
				if got := readAll(t, sim, s); len(got) != len(before)+2 {
					t.Fatalf("%d frames after one append, want %d", len(got), len(before)+2)
				}
			})
		}
	}
}

// TestCorruptRotationStillRefused are the mutants: a genuinely corrupt
// stream around an interrupted rotation is refused and left on disk.
func TestCorruptRotationStillRefused(t *testing.T) {
	s := testStream(1)
	open, rec := nextSegmentFrames(t, s, 3)
	cases := []struct {
		name string
		// mutate damages the sealed stream; it returns the tail it planted.
		mutate func(t *testing.T, b Backend, next uint64) string
	}{
		{"corrupt SEAL, empty tail", func(t *testing.T, b Backend, next uint64) string {
			flipLastByteOfSealed(t, b, s)
			putFile(t, b, openName(s, next), nil)
			return openName(s, next)
		}},
		{"corrupt SEAL, torn OPEN tail", func(t *testing.T, b Backend, next uint64) string {
			flipLastByteOfSealed(t, b, s)
			putFile(t, b, openName(s, next), open[:100])
			return openName(s, next)
		}},
		{"record in the empty tail", func(t *testing.T, b Backend, next uint64) string {
			putFile(t, b, openName(s, next), rec)
			return openName(s, next)
		}},
		{"complete OPEN and torn record still need repair", func(t *testing.T, b Backend, next uint64) string {
			putFile(t, b, openName(s, next), append(bytes.Clone(open), rec[:len(rec)-1]...))
			return openName(s, next)
		}},
		{"torn record instead of OPEN", func(t *testing.T, b Backend, next uint64) string {
			putFile(t, b, openName(s, next), rec[:len(rec)-1])
			return openName(s, next)
		}},
		{"torn OPEN at the wrong sequence", func(t *testing.T, b Backend, next uint64) string {
			putFile(t, b, openName(s, next+1), open[:200])
			return openName(s, next+1)
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ctx := context.Background()
			sim, next := sealedStream(t, s, 3)
			planted := c.mutate(t, sim, next)
			want := fileBytes(t, sim, planted)
			if _, err := Recover(ctx, sim, s, RecoveryOptions{}); err == nil {
				t.Fatal("recovered a corrupt stream")
			}
			if _, err := NewWriter(ctx, sim, s, laterOptions(s)); err == nil {
				t.Fatal("opened a writer on a corrupt stream")
			}
			if got := fileBytes(t, sim, planted); !bytes.Equal(got, want) {
				t.Fatal("refused tail was changed")
			}
		})
	}
}

// TestEmptyFirstSegmentStillRefused: without a verified SEAL before it, an
// empty open segment is not an interrupted rotation.
func TestEmptyFirstSegmentStillRefused(t *testing.T) {
	s := testStream(1)
	sim := simulator(t, vfs.Config{}, s)
	putFile(t, sim, openName(s, 1), nil)
	if _, err := Recover(context.Background(), sim, s, RecoveryOptions{}); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("empty first segment: %v, want corruption", err)
	}
	if _, err := sim.Stat(context.Background(), openName(s, 1)); err != nil {
		t.Fatalf("refused segment not preserved: %v", err)
	}
}

// flipLastByteOfSealed damages the newest sealed segment's SEAL.
func flipLastByteOfSealed(t *testing.T, b Backend, s Stream) {
	t.Helper()
	ctx := context.Background()
	names, err := discover(ctx, b, s.Directory(), Limits{})
	if err != nil {
		t.Fatal(err)
	}
	last := names[len(names)-1]
	if last.open {
		t.Fatal("newest segment is not sealed")
	}
	name := s.Directory() + "/" + last.base
	data := fileBytes(t, b, name)
	f, err := b.Open(ctx, name, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	if _, err := f.WriteAt(ctx, []byte{data[len(data)-1] ^ 0xff}, int64(len(data)-1)); err != nil {
		t.Fatal(err)
	}
	if err := f.Sync(ctx); err != nil {
		t.Fatal(err)
	}
}
