package retention

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/vfs"
)

// fullOpenInstance makes the next append roll: frame 9 fills instance 2, so a
// trim's release frame also writes that instance's seal.
func (f *trimFixture) fullOpenInstance() {
	f.t.Helper()
	if _, err := f.src.Append(f.ctx, trimFrame(f.t, 9)); err != nil {
		f.t.Fatal(err)
	}
}

// One failed step (create, half a write, sync, rename, unlink, directory
// sync) or a cancellation before it never leaves a stream that does not open,
// live or after a crash, and the retry finishes the trim (review 105, B1).
func TestTrimFailedOrCanceledStepStaysOpenable(t *testing.T) {
	for _, mode := range []vfs.LossMode{vfs.Lose, vfs.Keep, vfs.Tear} {
		for _, crash := range []bool{false, true} {
			for _, cancel := range []bool{false, true} {
				steps := 0
				for k := 0; ; k++ {
					if !failOneStep(t, mode, crash, cancel, k) {
						break
					}
					steps++
				}
				if steps < 30 {
					t.Fatalf("only %d steps exercised", steps)
				}
			}
		}
	}
}

// failOneStep reports false when the trim has fewer than k+1 steps.
func failOneStep(t *testing.T, mode vfs.LossMode, crash, cancel bool, k int) bool {
	t.Helper()
	f := newTrimFixture(t, mode)
	f.fullOpenInstance()
	faulty := newFaultFS(f.sim, -1)
	faulty.once = true
	ctx, stop := context.WithCancel(f.ctx)
	defer stop()
	seen, armed := 0, false
	if cancel {
		faulty.before = func() {
			if armed && seen == k {
				stop()
			}
			seen++
		}
	}
	f.src = f.open(faulty)
	*faulty.ops, armed, seen = nil, true, 0
	if !cancel {
		*faulty.left = k
	}
	res, err := Trim(ctx, f.config(faulty))
	armed = false
	reached := cancel && ctx.Err() != nil || !cancel && *faulty.left == -1
	if !reached {
		return false
	}
	if cancel && err != nil && !errors.Is(err, context.Canceled) || !cancel && !errors.Is(err, errInjected) {
		t.Fatalf("mode %v crash %v step %d: %v", mode, crash, k, err)
	}
	if !res.Changed { // the caller goes on without a reopen
		if _, err := f.src.Append(f.ctx, trimFrame(t, nextSequence(f.src))); err != nil {
			t.Fatalf("step %d: unchanged source refuses an append: %v", k, err)
		}
	}
	if left := f.list(trimSpool); !crash && !res.Changed && len(left) != 0 {
		t.Fatalf("step %d: spool files left: %v", k, left)
	}
	if crash {
		f.sim.Crash()
	}
	f.src = f.open(f.sim)
	if crash {
		f.sim.Crash()
		f.src = f.open(f.sim)
	}
	if _, err := f.trim(); err != nil {
		t.Fatalf("mode %v crash %v step %d: retry: %v", mode, crash, k, err)
	}
	f.src = f.open(f.sim)
	if as := f.src.Anchors(); len(as) != 1 || as[0].First != 7 || len(f.src.LowerInstances()) != 0 || f.src.Remnant() {
		t.Fatalf("step %d: anchors %+v, lower %v", k, as, f.src.LowerInstances())
	}
	return true
}

// A damaged anchor still fails closed: only an unpublished one is retried.
func TestTrimDamagedAnchorStaysCorrupt(t *testing.T) {
	f := newTrimFixture(t, vfs.Lose)
	if _, err := f.trim(); err != nil {
		t.Fatal(err)
	}
	name := segment.OriginDirectory(trimStream) + "/" + segment.OriginAnchorName(2)
	file, err := f.sim.Open(f.ctx, name, 2, 0) // O_RDWR
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(file.Truncate(f.ctx, 0), file.Close()); err != nil {
		t.Fatal(err)
	}
	if _, err := segment.OpenRollingOriginSource(f.ctx, f.sim, trimStream, f.limit); !errors.Is(err, segment.ErrCorrupt) {
		t.Fatalf("empty anchor: %v", err)
	}
}

// The release that needs one anchor too many is refused before anything is
// written, and one that needs no new anchor is not (review 105, B2).
func TestTrimRefusesAnchorBeyondBound(t *testing.T) {
	f := newTrimFixture(t, vfs.Lose)
	f.limit.Anchors = 1
	f.src = f.open(f.sim)
	faulty := newFaultFS(f.sim, -1)
	faulty.before = func() {
		if n := len(*faulty.ops); n > 0 && strings.HasPrefix((*faulty.ops)[n-1], "unlink ") {
			*faulty.left = 0
		}
	}
	if _, err := Trim(f.ctx, f.config(faulty)); !errors.Is(err, errInjected) {
		t.Fatal(err)
	}
	f.src = f.open(f.sim)
	retry := newFaultFS(f.sim, -1)
	if _, err := Trim(f.ctx, f.config(retry)); err != nil { // finishes under the existing anchor
		t.Fatal(err)
	}
	// The anchor may be of an attempt that failed before its last barrier.
	unlink := slices.IndexFunc(*retry.ops, func(op string) bool { return strings.HasPrefix(op, "unlink ") })
	if i := slices.Index(*retry.ops, "syncdir "+trimSpool); i < 0 || i > unlink {
		t.Fatalf("no spool barrier before the first unlink: %q", *retry.ops)
	}
	f.src = f.open(f.sim)
	for n := uint64(10); n <= 13; n++ {
		if _, err := f.src.Append(f.ctx, trimFrame(t, n)); err != nil {
			t.Fatal(err)
		}
	}
	f.leases.floors, f.leases.cover = floors(nil), 13
	rec := newFaultFS(f.sim, -1)
	if _, err := Trim(f.ctx, f.config(rec)); !errors.Is(err, ErrAnchors) || len(*rec.ops) != 0 {
		t.Fatalf("%v after %q", err, *rec.ops)
	}
	if s := f.open(f.sim); nextSequence(s) != 14 {
		t.Fatal("release frame written")
	}
}

func TestTrimRefusesSpoolInsideStream(t *testing.T) {
	f := newTrimFixture(t, vfs.Lose)
	cfg := f.config(f.sim)
	for _, spool := range []string{"", segment.OriginDirectory(trimStream), segment.OriginDirectory(trimStream) + "/spool"} {
		cfg.Spool = spool
		if _, err := Trim(f.ctx, cfg); err == nil {
			t.Fatalf("spool %q accepted", spool)
		}
	}
}
