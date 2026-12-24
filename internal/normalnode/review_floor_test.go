package normalnode

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
	"git.buetow.org/homelabfs/internal/retention"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Second look of the review of the write floor (REVIEW-hb5-floor.md): what A asks in which order
// since the plan also compares itself with the request. The ledger comes first, then the floor,
// then the comparison. With the permanent ledger a known ID is "known" whatever the disk has. A request that is refused by
// the floor or by the comparison leaves nothing behind, and its ID can be used again.
func TestReviewLedgerThenFloorThenComparison(t *testing.T) {
	t.Run("ledger", func(t *testing.T) { reviewOrder(t, 9970, true) })
	t.Run("no ledger", func(t *testing.T) { reviewOrder(t, 9971, false) })
}

func reviewOrder(t *testing.T, seed uint64, ledger bool) {
	var free atomic.Uint64
	var asked, broken atomic.Int64
	free.Store(1 << 40)
	room := newDiskRoom(func(context.Context) (vfs.Space, error) {
		asked.Add(1)
		if broken.Load() != 0 {
			return vfs.Space{}, errInjected
		}
		return vfs.Space{Free: free.Load()}, nil
	}, simLimits)
	limits := simLimits
	if ledger {
		limits = ledgerLimits(64)
	}
	// Only A plans, so only A has this disk.
	var planner clientWrites
	c := newClientWorldLimited(t, seed, ClientOptions{ReadTimeout: gcWait, HolderWait: testHolderWait, Retirement: ledger}, limits, func(rc *RoleConfig) {
		rc.planner = func(p *fsservice.LogicalPlanner) sequencer.Planner {
			planner = clientWrites{p, room}
			return planner
		}
	})
	a, b := c.file(roleC, "a"), c.file(roleC, "b")
	c.net.settle()
	slots, frames := c.published(), c.frames(roleA)
	wrong, right := c.unlinks(roleC, "a", b), c.unlinks(roleC, "a", a)
	set := func(bytes uint64, silent int64) { free.Store(bytes); broken.Store(silent) }
	low := room.floor() - 1
	refused := func(what string, code, want fsapi.Errno) {
		t.Helper()
		c.net.settle()
		if code != want || !c.quiescent() || c.published() != slots || c.frames(roleA) != frames {
			t.Fatalf("%s: %v, not %v; A free %v, slot %d of %d, %d frames of %d", what, code, want, c.quiescent(), c.published(), slots, c.frames(roleA), frames)
		}
		if ledger {
			c.enters()
		}
	}
	set(low, 0)
	before := asked.Load()
	refused("another plan below the floor", c.asks(roleC, wrong, b), fsapi.NoSpace)
	if n := asked.Load() - before; n != 1 {
		t.Errorf("the disk was asked %d times for one plan", n)
	}
	refused("the right one below the floor", c.asks(roleC, right, a), fsapi.NoSpace)
	set(1<<40, 1)
	refused("the disk does not say", c.asks(roleC, right, a), fsapi.Unavailable)
	set(room.floor(), 0)
	refused("another plan at the floor", c.asks(roleC, wrong, b), fsapi.Unavailable)
	refused("another plan with the same ID", c.asks(roleC, wrong, b), fsapi.Unavailable)
	if code := c.asks(roleC, right, a); code != fsapi.OK {
		t.Fatalf("the same ID at the floor: %v", code)
	}
	c.net.settle()
	slots, frames = c.published(), c.frames(roleA)
	known := c.unlinks(roleB, "b", b)
	known.Operation = right.Operation
	// Without the permanent ledger the plan would find the ID only after the floor, so a low disk
	// hides it. No origin sends a request twice (replication/origin/resume.go), so nobody hears it.
	for _, d := range []struct {
		free   uint64
		silent int64
		plain  fsapi.Errno // without the ledger
	}{{1 << 40, 0, fsapi.Stale}, {low, 0, fsapi.NoSpace}, {0, 0, fsapi.NoSpace}, {0, 1, fsapi.Unavailable}} {
		set(d.free, d.silent)
		before, want := asked.Load(), d.plain
		if ledger {
			want = fsapi.Stale
		}
		refused("a known ID", c.asks(roleB, known, b), want)
		if ledger && asked.Load() != before {
			t.Error("the disk was asked for a known ID")
		}
		// A hears of a known ID before it plans. The planner alone says the same.
		if _, err := planner.PlanExact(t.Context(), nil, fsapi.Cred{}, fsapi.Command{Operation: fsapi.Unlink}, right.Operation, fsapi.ObjectID{}, nil); ledger && !errors.Is(err, fsapi.Stale) {
			t.Errorf("the planner with %+v: %v", d, err)
		}
	}
	set(1<<40, 0)
	c.writes(roleB, "of B")
	c.writes(roleC, "of C")
	if ledger {
		c.enters()
	}
}

// Shows what no floor stops: the node that trims appends its own release, whatever its disk has.
// C is without room too and takes no copy of it, so the trim waits. No pass writes a second one,
// so it is one frame for a stream and not one for a pass.
func TestReviewShowsAReleaseIsWrittenWithoutRoom(t *testing.T) {
	w := newTrimWorld(t, 9980)
	var free atomic.Uint64
	free.Store(1 << 40)
	for _, svc := range w.svc {
		svc.roles.room = newDiskRoom(func(context.Context) (vfs.Space, error) { return vfs.Space{Free: free.Load()}, nil }, simLimits)
	}
	s := w.own(roleB)
	before := s.Next()
	free.Store(0)
	for range 50 {
		if p := w.pass(s.Stream()); !errors.Is(p.err, retention.ErrNotDischarged) {
			t.Fatalf("%+v", p)
		}
		w.tick()
	}
	if n := s.Next() - before; n != 1 {
		t.Errorf("%d frames without any room", n)
	}
	if w.trimmed(s.Stream()) {
		t.Error("trimmed without the others")
	}
	free.Store(1 << 40)
	w.finish(s.Stream())
}
