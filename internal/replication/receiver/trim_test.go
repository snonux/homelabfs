package receiver

import (
	"context"
	"errors"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
)

var errTrim = errors.New("trim failed")

// A copy may be trimmed only with a checkpoint of this lifetime that covers
// something, and the evidence names exactly the checkpointed frame.
func TestCopyEvidence(t *testing.T) {
	l := newLab(t, segment.OriginLimits{})
	f := newForeign(t, origins[0])
	kept := func(why string) {
		t.Helper()
		if e, err := l.rcv.CopyEvidence(f.stream); !errors.Is(err, ErrCopyKept) {
			t.Fatalf("%s: %+v %v", why, e, err)
		}
	}
	kept("no copy")
	if got := l.rcv.Copies(); len(got) != 0 {
		t.Fatalf("copies before the first frame: %v", got)
	}
	l.ingest(f.next())
	kept("no checkpoint")
	l.flush()
	l.ingest(f.next())
	if e, err := l.rcv.CopyEvidence(f.stream); err != nil || e.Checkpoint != 1 || e.Source == nil {
		t.Fatalf("evidence: %+v %v", e, err)
	}
	if got := l.rcv.Copies(); !slices.Equal(got, []record.OriginStream{f.stream}) {
		t.Fatalf("copies: %v", got)
	}
	l.self.Incarnation = id(61)
	l.open()
	kept("a checkpoint of an earlier lifetime")
	l.flush()
	if e, err := l.rcv.CopyEvidence(f.stream); err != nil || e.Checkpoint != 2 {
		t.Fatalf("evidence of the next lifetime: %+v %v", e, err)
	}
	r := f.record(2)
	r.Operation = id(99)
	l.ingest(f.encode(r))
	kept("a copy in conflict")
}

// A copy can be read without a checkpoint of this lifetime, but not one that is
// missing or in conflict.
func TestCopy(t *testing.T) {
	l := newLab(t, segment.OriginLimits{})
	f := newForeign(t, origins[0])
	if _, err := l.rcv.Copy(f.stream); !errors.Is(err, ErrCopyUnusable) {
		t.Fatalf("no copy: %v", err)
	}
	l.ingest(f.next())
	l.ingest(f.next())
	src, err := l.rcv.Copy(f.stream)
	if err != nil || src.Next() != 3 {
		t.Fatal(src, err)
	}
	r := f.record(2)
	r.Operation = id(99)
	l.ingest(f.encode(r))
	if _, err := l.rcv.Copy(f.stream); !errors.Is(err, ErrCopyUnusable) {
		t.Fatalf("a copy in conflict: %v", err)
	}
}

// The copy is reopened when the trim changed files, also when it failed, and
// a copy that does not reopen takes no other copy with it.
func TestTrimCopy(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	l := newLab(t, segment.OriginLimits{})
	f, other := newForeign(t, origins[0]), newForeign(t, origins[1])
	for range 3 {
		l.ingest(f.next())
	}
	l.ingest(other.next())
	never := func(*segment.OriginSource, segment.Backend) (bool, error) {
		t.Fatal("trim of a kept copy ran")
		return false, nil
	}
	if err := l.rcv.TrimCopy(ctx, f.stream, never); !errors.Is(err, ErrCopyKept) {
		t.Fatalf("no checkpoint: %v", err)
	}
	l.flush()
	unchanged := func(*segment.OriginSource, segment.Backend) (bool, error) { return false, errTrim }
	if err := l.rcv.TrimCopy(ctx, f.stream, unchanged); !errors.Is(err, errTrim) {
		t.Fatalf("a trim that changed nothing: %v", err)
	}
	// A canceled pass still leaves a copy that goes on.
	cut := func(*segment.OriginSource, segment.Backend) (bool, error) { cancel(); return true, errTrim }
	if err := l.rcv.TrimCopy(ctx, f.stream, cut); !errors.Is(err, errTrim) || errors.Is(err, context.Canceled) {
		t.Fatalf("a failed trim: %v", err)
	}
	if rep := l.ingest(f.next()); rep.Action != Appended || rep.Through != 4 {
		t.Fatalf("the next frame after a failed trim: %+v", rep)
	}
	damage := func(_ *segment.OriginSource, copies segment.Backend) (bool, error) {
		return true, copies.Unlink(t.Context(), segment.OriginDirectory(f.stream)+"/s00000000000000000002.hfsn")
	}
	if err := l.rcv.TrimCopy(t.Context(), f.stream, damage); err == nil {
		t.Fatal("a copy with a missing frame reopened")
	}
	if st := l.rcv.Status(f.stream); st.State != StateFailed {
		t.Fatalf("status after a failed reopen: %+v", st)
	}
	if err := l.rcv.TrimCopy(t.Context(), f.stream, never); !errors.Is(err, ErrCopyKept) {
		t.Fatalf("a failed copy: %v", err)
	}
	if rep := l.ingest(other.next()); rep.Action != Appended || rep.Through != 2 {
		t.Fatalf("the other copy: %+v", rep)
	}
}
