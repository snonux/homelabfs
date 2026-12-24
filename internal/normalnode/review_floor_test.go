package normalnode

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/journal/segment"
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

// The node that trims asks for room before it appends its own release (D1). Without room no pass
// writes one, for its own stream or for a copy, and that ends no writing: its stream takes the
// next frame. Above its own limit the release is written once, and with room the trim ends. The first look of the
// review had this test show the gap: one release with no room at all.
func TestReviewAReleaseAsksForRoom(t *testing.T) {
	for kind := range trimKinds {
		t.Run(fmt.Sprint(kind), func(t *testing.T) {
			t.Parallel()
			w := newTrimWorld(t, 9980+uint64(kind))
			var free atomic.Uint64
			free.Store(1 << 40)
			for _, svc := range w.svc {
				svc.roles.room = newDiskRoom(func(context.Context) (vfs.Space, error) { return vfs.Space{Free: free.Load()}, nil }, simLimits)
			}
			s, own := w.kind(kind), w.own(roleB)
			limit := w.svc[roleB].roles.room.slot + segment.CheckpointRoomBytes + floorFrameDisk
			before := own.Next()
			for _, low := range []uint64{0, limit - 1} {
				free.Store(low)
				for range 20 {
					if p := w.pass(s); !errors.Is(p.err, ErrWriteFloor) || p.stop != nil || p.trim.Changed {
						t.Fatalf("%+v", p)
					}
					w.tick()
				}
			}
			if n := own.Next() - before; n != 0 {
				t.Errorf("%d frames without any room", n)
			}
			w.write(roleB, 1) // a granted write goes on
			free.Store(limit)
			before = own.Next()
			for range 20 {
				if p := w.pass(s); !errors.Is(p.err, retention.ErrNotDischarged) {
					t.Fatalf("%+v", p)
				}
			}
			if n := own.Next() - before; n != 1 {
				t.Errorf("%d frames for one release", n)
			}
			free.Store(1 << 40)
			w.finish(s)
		})
	}
}

// Somebody else takes the last bytes between the question and the write: the release fails in
// its spool file, and the stream goes on all the same.
func TestAFailedReleaseEndsNoWriting(t *testing.T) {
	w := newTrimWorld(t, 9990)
	s := w.own(roleB)
	var spool, failed atomic.Bool
	full := func(op string) error {
		if strings.Contains(op, segment.OriginSpool+"/") {
			spool.Store(true)
		} else if op == "write" && spool.Swap(false) {
			failed.Store(true)
			return syscall.ENOSPC
		}
		return nil
	}
	w.disks[roleB].step.Store(&full)
	before := s.Next()
	for range 5 {
		if p := w.pass(s.Stream()); !errors.Is(p.err, syscall.ENOSPC) || p.stop != nil {
			t.Fatalf("%+v", p)
		}
	}
	if !failed.Load() || s.Next() != before || s.Err() != nil {
		t.Fatalf("from %d to %d: %v", before, s.Next(), s.Err())
	}
	w.disks[roleB].step.Store(nil)
	w.write(roleB, 1)
	w.finish(s.Stream())
}
