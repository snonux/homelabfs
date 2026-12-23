package segment

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"syscall"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Task gc5: a frame write that failed or came up short is undone by the
// writer that made it, so the journal ends at its last complete frame.

// Frame kinds a fault can pick (record kinds of the owner stream).
const (
	openKind = 67
	sealKind = 68
)

// cutBackend cuts one chosen frame write short.
type cutBackend struct {
	Backend
	// pick chooses the write to fail (nil: none); it fails once.
	pick func(kind uint16) bool
	// keep is how much of the frame of n bytes reaches the file.
	keep func(n int) int
	// err is what the write returns; nil is a short count without an error.
	err error
	// before runs right before the failing write returns.
	before func()
	// truncateErr and syncErr fail the undo; syncErr counts from the fault.
	truncateErr, syncErr error
	// truncates, when set, is how many truncates fail; then they work.
	truncates int
	failed    bool
}

type undoFile struct {
	vfs.File
	b *cutBackend
}

func (b *cutBackend) Open(ctx context.Context, name string, flags int, mode fs.FileMode) (vfs.File, error) {
	f, err := b.Backend.Open(ctx, name, flags, mode)
	if err != nil {
		return nil, err
	}
	return &undoFile{f, b}, nil
}

func (f *undoFile) WriteAt(ctx context.Context, p []byte, off int64) (int, error) {
	if f.b.pick == nil || f.b.failed || !f.b.pick(binary.BigEndian.Uint16(p[14:])) {
		return f.File.WriteAt(ctx, p, off)
	}
	f.b.failed = true
	n, err := f.File.WriteAt(ctx, p[:f.b.keep(len(p))], off)
	if err != nil {
		return n, err
	}
	if f.b.before != nil {
		f.b.before()
	}
	return n, f.b.err
}

func (f *undoFile) Truncate(ctx context.Context, size int64) error {
	if f.b.failed && f.b.truncateErr != nil {
		err := f.b.truncateErr
		if f.b.truncates--; f.b.truncates == 0 {
			f.b.truncateErr = nil
		}
		return err
	}
	return f.File.Truncate(ctx, size)
}

func (f *undoFile) Sync(ctx context.Context) error {
	if f.b.failed && f.b.syncErr != nil {
		return f.b.syncErr
	}
	return f.File.Sync(ctx)
}

// kinds picks a write by its frame kind; 0 is any record.
func kinds(want uint16) func(uint16) bool {
	return func(k uint16) bool { return k == want || want == 0 && k != openKind && k != sealKind }
}

// untilFault appends (each append flushed) until one fails, and returns the
// error and the frames in the journal before that append.
func untilFault(t *testing.T, w *Writer, b Backend, s Stream) (before []Entry, err error) {
	t.Helper()
	for range 40 {
		before = readAll(t, b, s)
		if _, err = w.Append(context.Background(), testRecord(s)); err == nil {
			err = w.Flush(context.Background())
		}
		if err != nil {
			return before, err
		}
	}
	t.Fatal("fixture: the fault was never reached")
	return nil, nil
}

// requireStuck requires the sticky error and an End that vouches for nothing.
func requireStuck(t *testing.T, w *Writer, s Stream, cause error) {
	t.Helper()
	if _, err := w.Append(context.Background(), testRecord(s)); !errors.Is(err, cause) {
		t.Fatalf("append after the failure: %v, want %v", err, cause)
	}
	if end, ok := w.End(); ok {
		t.Fatalf("End vouches for frame %d after the failure", end)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
}

// requireGoesOn opens the stream with no Repair callback, requires exactly
// the frames of before (a rotation may have added its complete SEAL), appends
// once more and reads everything back.
func requireGoesOn(t *testing.T, b Backend, s Stream, before []Entry) {
	t.Helper()
	w, err := NewWriter(context.Background(), b, s, testOptionsFrom(s, 100))
	if err != nil {
		t.Fatalf("the stream does not open: %v", err)
	}
	mustAppend(t, w, s)
	if err = w.Close(); err != nil {
		t.Fatal(err)
	}
	after := readAll(t, b, s)
	if got, want := records(after), records(before)+1; got != want {
		t.Fatalf("%d records after one more append, want %d: the failed one must be gone", got, want)
	}
	for i, e := range before {
		if !bytes.Equal(e.Bytes, after[i].Bytes) {
			t.Fatalf("frame %d changed", i+1)
		}
	}
}

// records counts the frames that are neither OPEN nor SEAL.
func records(entries []Entry) (n int) {
	for _, e := range entries {
		if kinds(0)(binary.BigEndian.Uint16(e.Bytes[14:])) {
			n++
		}
	}
	return n
}

// testOptionsFrom is testOptions with segment identities after n.
func testOptionsFrom(s Stream, n byte) Options {
	o := testOptions(s)
	o.NewSegment = func() record.UUID { n++; return id(n) }
	return o
}

// TestFailedWriteIsUndone: a record, a SEAL and a rotation's OPEN, each cut
// at every kind of place, with ENOSPC, EIO and a silent short count. The
// writer reports the first error and stays failed; the stream opens with
// every earlier frame, and also after a power cut that drops unsynced bytes.
func TestFailedWriteIsUndone(t *testing.T) {
	cuts := map[string]func(int) int{
		"none": func(int) int { return 0 }, "one": func(int) int { return 1 },
		"half": func(n int) int { return n / 2 }, "header": func(int) int { return 144 },
		"last": func(n int) int { return n - 1 }, "all": func(n int) int { return n },
	}
	for frame, kind := range map[string]uint16{"record": 0, "seal": sealKind, "open": openKind} {
		for cut, keep := range cuts {
			for _, cause := range []error{syscall.ENOSPC, syscall.EIO, io.ErrShortWrite} {
				for _, crash := range []bool{false, true} {
					if cut == "all" && cause == io.ErrShortWrite {
						continue // that is a complete write
					}
					t.Run(fmt.Sprintf("%s/%s/%v/crash-%v", frame, cut, cause, crash), func(t *testing.T) {
						s := testStream(1)
						sim := simulator(t, vfs.Config{}, s)
						b := &cutBackend{Backend: sim, keep: keep, err: cause}
						if cause == io.ErrShortWrite {
							b.err = nil
						}
						o := testOptions(s)
						o.GroupCommit = true
						w := mustWriter(t, b, s, o)
						mustAppend(t, w, s)
						if err := w.Flush(context.Background()); err != nil {
							t.Fatal(err)
						}
						b.pick = kinds(kind)
						before, err := untilFault(t, w, b, s)
						if !errors.Is(err, cause) {
							t.Fatalf("append: %v, want %v", err, cause)
						}
						if crash {
							sim.Crash()
						}
						if !crash {
							requireStuck(t, w, s, cause)
						}
						requireGoesOn(t, sim, s, before)
					})
				}
			}
		}
	}
}

// TestUndoKeepsPendingFrames: the complete frames written before the failed
// one stay, although no sync covered them and their receipts fail: a receipt
// for them was handed out. The undo's own sync makes them durable.
func TestUndoKeepsPendingFrames(t *testing.T) {
	s := testStream(1)
	sim := simulator(t, vfs.Config{}, s)
	b := &cutBackend{Backend: sim, keep: func(n int) int { return n / 2 }, err: syscall.ENOSPC}
	o := testOptions(s)
	o.GroupCommit = true
	w := mustWriter(t, b, s, o)
	pending := mustAppend(t, w, s)
	want := readAll(t, sim, s)
	b.pick = kinds(0)
	if _, err := w.Append(context.Background(), testRecord(s)); !errors.Is(err, syscall.ENOSPC) {
		t.Fatal(err)
	}
	if err := pending.Wait(context.Background()); !errors.Is(err, syscall.ENOSPC) {
		t.Fatalf("the pending receipt: %v, want the failure", err)
	}
	sim.Crash()
	got := readAll(t, sim, s)
	if len(got) != len(want) || !bytes.Equal(got[len(got)-1].Bytes, want[len(want)-1].Bytes) {
		t.Fatalf("%d frames after the undo and a power cut, want the %d complete ones", len(got), len(want))
	}
}

// TestUndoRunsWithACanceledContext: the write fails because its context ended
// with half the frame in the file; the undo must not fail for that.
func TestUndoRunsWithACanceledContext(t *testing.T) {
	s := testStream(1)
	sim := simulator(t, vfs.Config{}, s)
	ctx, cancel := context.WithCancel(context.Background())
	b := &cutBackend{Backend: sim, keep: func(n int) int { return n / 2 }, err: context.Canceled, before: cancel}
	w := mustWriter(t, b, s, testOptions(s))
	before := readAll(t, sim, s)
	b.pick = kinds(0)
	if _, err := w.Append(ctx, testRecord(s)); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	requireStuck(t, w, s, context.Canceled)
	requireGoesOn(t, sim, s, before)
}

// TestFailedUndo: if the truncate fails, the torn tail stays and refuses, as
// before gc5. If only its sync fails, the shorter file is not durable: a power
// cut may bring any state back that the disk held, but no complete frame is
// lost. Both errors are reported, the write's first.
func TestFailedUndo(t *testing.T) {
	broken := errors.New("undo fault")
	for name, arm := range map[string]struct {
		set  func(*cutBackend, *Options)
		torn bool
	}{
		"truncate":       {func(b *cutBackend, _ *Options) { b.truncateErr = broken }, true},
		"sync":           {func(b *cutBackend, _ *Options) { b.syncErr = broken }, false},
		"before-undo":    {func(_ *cutBackend, o *Options) { o.Failpoint = failStage("before-undo", broken) }, true},
		"undo-truncated": {func(_ *cutBackend, o *Options) { o.Failpoint = failStage("undo-truncated", broken) }, false},
		"undo-synced":    {func(_ *cutBackend, o *Options) { o.Failpoint = failStage("undo-synced", broken) }, false},
	} {
		t.Run(name, func(t *testing.T) {
			s := testStream(1)
			sim := simulator(t, vfs.Config{DataLoss: vfs.Keep}, s)
			b := &cutBackend{Backend: sim, keep: func(n int) int { return n / 2 }, err: syscall.ENOSPC}
			o := testOptions(s)
			arm.set(b, &o)
			w := mustWriter(t, b, s, o)
			mustAppend(t, w, s)
			before := readAll(t, sim, s)
			b.pick = kinds(0)
			_, err := w.Append(context.Background(), testRecord(s))
			if !errors.Is(err, syscall.ENOSPC) || !errors.Is(err, broken) {
				t.Fatalf("append: %v, want both errors", err)
			}
			requireStuck(t, w, s, syscall.ENOSPC)
			if !arm.torn {
				requireGoesOn(t, sim, s, before)
				return
			}
			var tail *TornTail
			if _, err = Recover(context.Background(), sim, s, RecoveryOptions{}); !errors.As(err, &tail) {
				t.Fatalf("recover: %v, want the torn tail", err)
			}
		})
	}
}

func failStage(stage string, err error) func(string) error {
	return func(p string) error {
		if p == stage {
			return err
		}
		return nil
	}
}

// TestUndoPowerCut: a power cut between the truncate and its sync, in the
// simulator's model: the stream opens with every synced frame.
//
// It does not show what the undo's own sync is for. The simulator keeps two
// states of a file, the last synced one and the current one, and here both
// end before the half frame. A disk can also have written the half frame
// back and then lose the truncate; the start then refuses the torn tail, and
// the sync closes that window. Only TestUndoKeepsPendingFrames and
// TestFailedUndo fail without the sync.
func TestUndoPowerCut(t *testing.T) {
	for _, mode := range []vfs.LossMode{vfs.Lose, vfs.Keep, vfs.Tear} {
		for seed := range uint64(40) {
			s := testStream(1)
			sim := simulator(t, vfs.Config{Seed: seed, DataLoss: mode}, s)
			b := &cutBackend{Backend: sim, keep: func(n int) int { return n / 2 }, err: syscall.ENOSPC}
			o := testOptions(s)
			o.Failpoint = failStage("undo-truncated", errors.New("power cut"))
			w := mustWriter(t, b, s, o)
			mustAppend(t, w, s)
			before := readAll(t, sim, s)
			b.pick = kinds(0)
			if _, err := w.Append(context.Background(), testRecord(s)); err == nil {
				t.Fatal("the cut append succeeded")
			}
			sim.Crash()
			if _, err := Recover(context.Background(), sim, s, RecoveryOptions{}); err != nil {
				t.Fatalf("mode %v seed %d: %v", mode, seed, err)
			}
			requireGoesOn(t, sim, s, before)
		}
	}
}
