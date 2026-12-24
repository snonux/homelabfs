package receiver

import (
	"context"
	"errors"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
)

func (f *foreign) ref(n int) record.NormalRef {
	f.t.Helper()
	ref, err := record.NormalReference(f.frames[n-1])
	if err != nil {
		f.t.Fatal(err)
	}
	return ref
}

// Holds is true for exactly the frames that the disk has.
func TestHolds(t *testing.T) {
	ctx := t.Context()
	l := newLab(t, segment.OriginLimits{})
	f, g := newForeign(t, origins[0]), newForeign(t, origins[1])
	for range 4 {
		f.next()
	}
	g.next()
	notYet := func(why string, refs ...record.NormalRef) {
		t.Helper()
		if err := l.rcv.Holds(ctx, refs...); !errors.Is(err, ErrNotYet) {
			t.Fatalf("%s: %v", why, err)
		}
	}
	never := func(why string, refs ...record.NormalRef) {
		t.Helper()
		if err := l.rcv.Holds(ctx, refs...); err == nil || errors.Is(err, ErrNotYet) {
			t.Fatalf("%s: %v", why, err)
		}
	}
	notYet("no copy", f.ref(1))
	l.ingest(f.frames[0])
	l.ingest(f.frames[1])
	l.ingest(g.frames[0])
	if err := l.rcv.Holds(ctx, f.ref(1), f.ref(2)); err != nil {
		t.Fatal(err)
	}
	notYet("one frame is missing", f.ref(1), f.ref(3))
	never("no frame")
	never("two streams", f.ref(1), g.ref(1))
	later := g.ref(1)
	later.Sequence = 9
	never("two streams, beyond the end of the copy", f.ref(1), later)
	other := f.ref(2)
	other.SHA256[0] ^= 1
	never("another hash", f.ref(1), other)
	l.ingest(f.frames[3])
	notYet("a gap", f.ref(1))
	l.ingest(f.frames[2])
	l.ingest(f.frames[3])
	if err := l.rcv.Holds(ctx, f.ref(4)); err != nil {
		t.Fatalf("the gap is closed: %v", err)
	}
	l.sim.Crash()
	l.open()
	if err := l.rcv.Holds(ctx, f.ref(1), f.ref(2), f.ref(3), f.ref(4)); err != nil {
		t.Fatalf("after a power loss: %v", err)
	}
}

// A copy in a state that is not good has nothing, also not the frames before.
func TestHoldsNotInABadCopy(t *testing.T) {
	refused := func(t *testing.T, l *lab, ref record.NormalRef, why string) {
		t.Helper()
		if bad := l.rcv.Refused(); len(bad) != 1 || bad[0].Stream != ref.Stream || !strings.Contains(bad[0].Err.Error(), why) {
			t.Fatalf("the refused copies are %v, want one that is %q", bad, why)
		}
		if err := l.rcv.Holds(t.Context(), ref); !errors.Is(err, ErrCopyUnusable) || errors.Is(err, ErrNotYet) {
			t.Fatalf("%v", err)
		}
	}
	t.Run("conflict", func(t *testing.T) {
		l := newLab(t, segment.OriginLimits{})
		f := newForeign(t, origins[0])
		l.ingest(f.next())
		l.ingest(f.next())
		r := f.record(2)
		r.Operation = id(99)
		l.ingest(f.encode(r))
		refused(t, l, f.ref(1), "in conflict")
	})
	t.Run("full", func(t *testing.T) {
		l := newLab(t, segment.OriginLimits{})
		l.copyLimit = segment.OriginLimits{Instance: segment.Limits{Segments: 2, Bytes: 1 << 20}, Instances: 1}
		l.open()
		f := newForeign(t, origins[0])
		for n := 0; l.rcv.Status(f.stream).State != StateCapped; n++ {
			if n == 10 {
				t.Fatal("never full")
			}
			l.ingest(f.next())
		}
		refused(t, l, f.ref(1), "full")
	})
	t.Run("failed", func(t *testing.T) {
		l := newLab(t, segment.OriginLimits{})
		f := newForeign(t, origins[0])
		l.ingest(f.next())
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if _, err := l.rcv.Ingest(ctx, id(30), f.next()); err == nil {
			t.Fatal("a cancelled append succeeded")
		}
		if l.rcv.Status(f.stream).State != StateFailed {
			t.Fatal("the copy did not fail")
		}
		refused(t, l, f.ref(1), "canceled")
	})
}

// A copy that is behind, with a gap or not, is not refused, nor is one without a frame.
func TestRefusedNotIfOnlyBehind(t *testing.T) {
	l := newLab(t, segment.OriginLimits{})
	f, g := newForeign(t, origins[0]), newForeign(t, origins[1])
	l.ingest(f.next())
	f.next()
	l.ingest(f.next()) // the second is missing
	g.next()
	l.ingest(g.next()) // the first is missing
	if bad := l.rcv.Refused(); len(bad) != 0 {
		t.Fatalf("refused: %v", bad)
	}
}
