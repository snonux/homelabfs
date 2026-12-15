package sequencer_test

import (
	"context"
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
)

// memorySource is a contiguous synced stream; fail makes the next append
// uncertain, as an fsync error would.
type memorySource struct {
	frames [][]byte
	fail   bool
}

func (s *memorySource) Append(_ context.Context, frame []byte) (record.NormalRef, error) {
	if s.fail {
		return record.NormalRef{}, fsapi.IO
	}
	s.frames = append(s.frames, append([]byte(nil), frame...))
	return record.NormalReference(frame)
}

func newAllocator(t *testing.T, f *fixture, source sequencer.Source) *sequencer.StreamAllocator {
	t.Helper()
	a, err := sequencer.NewStreamAllocator(f.stream(launchA.Node), 1, source)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

// frameAt encodes one frame at seq without retaining it: in A's stream a copy
// of a real grant A issued to O1, in O1's stream O1's fragment of it.
func frameAt(t *testing.T, f *fixture, stream record.OriginStream, seq uint64) (record.NormalRef, []byte) {
	t.Helper()
	if f.grantRaw == nil {
		f.submit(launchO1, 9, fsapi.Command{Operation: fsapi.Truncate, Object: file, Size: 1})
		f.step(sequencer.Granted)
		f.grantRaw = f.net.last(t, "grant").frame
	}
	r, err := record.DecodeNormal(f.grantRaw)
	if err != nil {
		t.Fatal(err)
	}
	r.Stream, r.Sequence = stream, seq
	if stream.Origin == launchO1.Node {
		r.Creator, r.Payload = launchO1, record.OriginFragment{GrantBytes: f.grantRaw}
	}
	raw, err := record.EncodeNormal(r)
	if err != nil {
		t.Fatal(err)
	}
	ref, err := record.NormalReference(raw)
	if err != nil {
		t.Fatal(err)
	}
	return ref, raw
}

// The sequencer's installs and A's own origin frames (O = A) take successive
// positions of the one stream, in the order they arrive.
func TestStreamAllocatorInterleavesLedgerAndOriginFrames(t *testing.T) {
	f := newFixture(t)
	source := &memorySource{}
	a := newAllocator(t, f, source)
	stream := f.stream(launchA.Node)
	for seq := uint64(1); seq <= 4; seq++ {
		if a.Next() != seq {
			t.Fatalf("next %d, want %d", a.Next(), seq)
		}
		ref, raw := frameAt(t, f, stream, seq)
		var err error
		if seq%2 == 1 {
			err = a.Install(t.Context(), ref, raw)
		} else {
			var got record.NormalRef
			got, err = a.Append(t.Context(), raw)
			if err == nil && got != ref {
				t.Fatalf("append ref %+v, want %+v", got, ref)
			}
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	if len(source.frames) != 4 || a.Next() != 5 || a.Stream() != stream {
		t.Fatalf("frames %d next %d", len(source.frames), a.Next())
	}
}

// A frame for another stream, at any position but the next one, or whose ref
// differs from the bytes is refused before anything is written.
func TestStreamAllocatorRefusesWithoutWriting(t *testing.T) {
	f := newFixture(t)
	source := &memorySource{}
	a := newAllocator(t, f, source)
	stream := f.stream(launchA.Node)
	_, other := frameAt(t, f, f.stream(launchO1.Node), 1)
	_, gap := frameAt(t, f, stream, 2)
	ref, raw := frameAt(t, f, stream, 1)
	wrong := ref
	wrong.SHA256[0] ^= 1
	for name, try := range map[string]func() error{
		"wrong stream": func() error { _, err := a.Append(t.Context(), other); return err },
		"gap":          func() error { _, err := a.Append(t.Context(), gap); return err },
		"garbage":      func() error { _, err := a.Append(t.Context(), []byte("x")); return err },
		"ref mismatch": func() error { return a.Install(t.Context(), wrong, raw) },
	} {
		if err := try(); !errors.Is(err, fsapi.Invalid) {
			t.Fatalf("%s: err %v, want Invalid", name, err)
		}
	}
	if len(source.frames) != 0 || a.Next() != 1 {
		t.Fatalf("refusals wrote %d frames, next %d", len(source.frames), a.Next())
	}
	if _, err := a.Append(t.Context(), raw); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Append(t.Context(), raw); !errors.Is(err, fsapi.Invalid) {
		t.Fatalf("replayed position: %v", err)
	}
}

// A failed sync is uncertain: the allocator gates every later install and
// append, from either role, and never reuses the position.
func TestStreamAllocatorGatesAfterUncertainSync(t *testing.T) {
	f := newFixture(t)
	source := &memorySource{fail: true}
	a := newAllocator(t, f, source)
	stream := f.stream(launchA.Node)
	ref, raw := frameAt(t, f, stream, 1)
	if err := a.Install(t.Context(), ref, raw); !errors.Is(err, sequencer.ErrStreamGated) {
		t.Fatalf("uncertain install: %v", err)
	}
	source.fail = false
	if _, err := a.Append(t.Context(), raw); !errors.Is(err, sequencer.ErrStreamGated) {
		t.Fatalf("append after uncertain sync: %v", err)
	}
	if err := a.Install(t.Context(), ref, raw); !errors.Is(err, sequencer.ErrStreamGated) {
		t.Fatalf("install after uncertain sync: %v", err)
	}
	if len(source.frames) != 0 || a.Next() != 1 {
		t.Fatalf("gated allocator wrote %d frames, next %d", len(source.frames), a.Next())
	}
}

// lyingSource syncs the frame but reports another ref, as a source bug or a
// misdirected write would.
type lyingSource struct{ memorySource }

func (s *lyingSource) Append(ctx context.Context, frame []byte) (record.NormalRef, error) {
	ref, err := s.memorySource.Append(ctx, frame)
	ref.SHA256[0] ^= 1
	return ref, err
}

// A source that reports a ref other than the frame's leaves the position
// uncertain: the allocator gates and does not advance.
func TestStreamAllocatorGatesWhenSourceReportsAnotherRef(t *testing.T) {
	f := newFixture(t)
	source := &lyingSource{}
	a := newAllocator(t, f, source)
	ref, raw := frameAt(t, f, f.stream(launchA.Node), 1)
	if err := a.Install(t.Context(), ref, raw); !errors.Is(err, sequencer.ErrStreamGated) {
		t.Fatalf("install with a lying source: %v", err)
	}
	if _, err := a.Append(t.Context(), raw); !errors.Is(err, sequencer.ErrStreamGated) || a.Next() != 1 {
		t.Fatalf("after a lying source: err %v next %d", err, a.Next())
	}
}

func TestStreamAllocatorRefusesIncompleteConfig(t *testing.T) {
	f := newFixture(t)
	if _, err := sequencer.NewStreamAllocator(f.stream(launchA.Node), 0, &memorySource{}); !errors.Is(err, fsapi.Invalid) {
		t.Fatalf("next 0: %v", err)
	}
	if _, err := sequencer.NewStreamAllocator(f.stream(launchA.Node), 1, nil); !errors.Is(err, fsapi.Invalid) {
		t.Fatalf("nil source: %v", err)
	}
	if _, err := sequencer.NewStreamAllocator(record.OriginStream{}, 1, &memorySource{}); !errors.Is(err, fsapi.Invalid) {
		t.Fatalf("zero stream: %v", err)
	}
}

// The owner-origin handshake (O = A, M = B) runs through the real Machine with
// the allocator as A's ledger: A's grant, its own fragment, COMMIT, selection
// and result share one contiguous stream, and the slot publishes.
func TestOwnerOriginHandshakeOnSharedStream(t *testing.T) {
	f := newFixture(t)
	source := &memorySource{}
	f.shared = newAllocator(t, f, source)
	f.rebuildMachine(f.shared)
	h := f.appendHandle()
	f.submit(launchA, 1, fsapi.Command{Operation: fsapi.Write, Handle: h, Data: []byte("ab")})
	f.step(sequencer.Granted)
	o := f.origin(launchA)
	o.complete(true)
	if o.g.Recipient != launchB {
		t.Fatalf("owner-origin recipient %v, want B", o.g.Recipient)
	}
	if got := f.content(); got != "ab" {
		t.Fatalf("committed content %q", got)
	}
	if p := f.net.last(t, "published"); p.to != launchA || p.pub.Selected != o.cut {
		t.Fatalf("published %+v", p)
	}
	kinds := []string{}
	for i, raw := range source.frames {
		r, err := record.DecodeNormal(raw)
		if err != nil || r.Sequence != uint64(i+1) {
			t.Fatalf("frame %d: seq %d err %v", i, r.Sequence, err)
		}
		kinds = append(kinds, kindName(r.Payload))
	}
	want := []string{"grant", "fragment", "choice", "selection", "result"}
	if len(kinds) != len(want) {
		t.Fatalf("stream %v, want %v", kinds, want)
	}
	for i := range want {
		if kinds[i] != want[i] {
			t.Fatalf("stream %v, want %v", kinds, want)
		}
	}
}

func kindName(p any) string {
	switch p.(type) {
	case record.NormalGrant:
		return "grant"
	case record.OriginFragment:
		return "fragment"
	case record.OriginChoice:
		return "choice"
	case record.SlotSelection:
		return "selection"
	case record.NormalResult:
		return "result"
	}
	return "other"
}

// Place hands encode the next position under the allocator's lock and places
// what it returns: an install between two placements moves the position the
// next encode sees, so the origin's frame is never stale.
func TestStreamAllocatorPlaceEncodesAtNext(t *testing.T) {
	f := newFixture(t)
	source := &memorySource{}
	a := newAllocator(t, f, source)
	stream := f.stream(launchA.Node)
	var seen []uint64
	encode := func(position uint64) ([]byte, error) {
		seen = append(seen, position)
		_, raw := frameAt(t, f, stream, position)
		return raw, nil
	}
	if _, err := a.Place(t.Context(), encode); err != nil {
		t.Fatal(err)
	}
	ref, raw := frameAt(t, f, stream, 2)
	if err := a.Install(t.Context(), ref, raw); err != nil {
		t.Fatal(err)
	}
	got, err := a.Place(t.Context(), encode)
	if err != nil || got.Sequence != 3 {
		t.Fatalf("place after install: %+v %v", got, err)
	}
	if len(seen) != 2 || seen[0] != 1 || seen[1] != 3 || len(source.frames) != 3 || a.Next() != 4 {
		t.Fatalf("positions %v frames %d next %d", seen, len(source.frames), a.Next())
	}
}

// An encode error is returned unchanged and writes nothing; a frame encoded
// for another position is still refused unwritten (fail closed). Neither
// gates; a gated allocator does not call encode at all.
func TestStreamAllocatorPlaceRefusals(t *testing.T) {
	f := newFixture(t)
	source := &memorySource{}
	a := newAllocator(t, f, source)
	stream := f.stream(launchA.Node)
	boom := errors.New("encode refused")
	if _, err := a.Place(t.Context(), func(uint64) ([]byte, error) { return nil, boom }); !errors.Is(err, boom) {
		t.Fatalf("encode error: %v", err)
	}
	stale := func(position uint64) ([]byte, error) { _, raw := frameAt(t, f, stream, position+1); return raw, nil }
	if _, err := a.Place(t.Context(), stale); !errors.Is(err, fsapi.Invalid) {
		t.Fatalf("mismatched position: %v", err)
	}
	if len(source.frames) != 0 || a.Next() != 1 {
		t.Fatalf("refusals wrote %d frames, next %d", len(source.frames), a.Next())
	}
	source.fail = true
	ok := func(position uint64) ([]byte, error) { _, raw := frameAt(t, f, stream, position); return raw, nil }
	if _, err := a.Place(t.Context(), ok); !errors.Is(err, sequencer.ErrStreamGated) {
		t.Fatalf("uncertain sync: %v", err)
	}
	called := false
	if _, err := a.Place(t.Context(), func(p uint64) ([]byte, error) { called = true; return ok(p) }); !errors.Is(err, sequencer.ErrStreamGated) || called {
		t.Fatalf("gated place: %v, encode called %v", err, called)
	}
}
