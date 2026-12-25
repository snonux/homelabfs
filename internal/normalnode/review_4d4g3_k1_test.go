package normalnode

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/recovery/fence"
	"git.buetow.org/homelabfs/internal/replication/origin"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Review of the cure of K1 (r15-one-order-4d4g3, e8ae0f48), my own attacks. Report:
// REVIEW-r15-4d4g.md, part 2f.

// lookEnds waits shortly at A's origin and says how the wait ended.
func lookEnds(t *testing.T, w ownAsk) (origin.Status, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	_, err := w.origin.Wait(ctx, w.operation)
	return w.status(), err
}

// The rights of A are stopped in each order in the middle of an own write, behind each
// number of frames between A and B: the sequencer alone, the origin alone, one behind the
// other with a sweep between, and both at once. Then, behind the next looks at the holder
// and a new session:
//   - nobody waits on at A's origin, for this write or for the next one;
//   - a client is told a result only for a write that the volume shows, and no effect only
//     for one that it does not show;
//   - A names an own slot to the operator exactly when the Machine has one open;
//   - the session with B lives and no carrier has an error.
func TestLook4d4g3K1TheStopsInEachOrder(t *testing.T) {
	for _, order := range []string{"sequencer", "origin", "sequencer, origin", "origin, sequencer", "at once"} {
		t.Run(order, func(t *testing.T) {
			t.Parallel()
			named, told, doubt := 0, 0, 0
			var says string
			for cut := 0; ; cut++ {
				r := newRunWorldWith(t, 210, func(_ int, c *RoleConfig) { c.planner = resumingPlanner; withRunRights(c) })
				r.readyChecked()
				_, lost := r.cutAfter(cut)
				w := r.asks("own")
				wasLost := lost()
				r.net.lose.set(nil)
				a, cl := r.nodes[roleA].r, r.closure()
				sweep := func() {
					t.Helper()
					if err := a.checkSlotHolder(time.Now, time.Hour); err != nil {
						t.Fatalf("cut %d: the look at the holder: %v", cut, err)
					}
				}
				switch order {
				case "sequencer":
					stopAll(t, a, fence.SequencerGate)
				case "origin":
					stopAll(t, a, fence.OriginChoice)
				case "sequencer, origin":
					stopAll(t, a, fence.SequencerGate)
					r.net.settle()
					sweep()
					stopAll(t, a, fence.OriginChoice)
				case "origin, sequencer":
					stopAll(t, a, fence.OriginChoice)
					r.net.settle()
					sweep()
					stopAll(t, a, fence.SequencerGate)
				default:
					var wg sync.WaitGroup
					for _, k := range ofA {
						wg.Go(func() { rightOf(t, a, k).Stop() })
					}
					wg.Go(func() { _ = a.checkSlotHolder(time.Now, time.Hour) }) //nolint:errcheck // the sweep below asserts it
					wg.Wait()
					stopAll(t, a, ofA...)
				}
				r.net.settle()
				sweep()
				r.reopen()
				sweep()
				s, werr := lookEnds(t, w)
				if errors.Is(werr, context.DeadlineExceeded) {
					t.Fatalf("cut %d: the client waits on; the write is %+v, the origin says %v", cut, s, w.origin.Blocked())
				}
				switch {
				case s.State == origin.Replied && s.NoEffect == r.shows("own"):
					t.Fatalf("cut %d: the client is told %+v and the volume shows the write: %v", cut, s, r.shows("own"))
				case s.State == origin.Replied:
					told++
				case !errors.Is(werr, origin.ErrStopped) && s.Denied == nil && !s.Withdrawn:
					t.Fatalf("cut %d: the client hears %v for a write that is %+v", cut, werr, s)
				default:
					doubt++
				}
				h, open := cl.machine.Holder()
				own := open && !cl.machine.RunSlot() && h.Launch == r.nodes[roleA].launch
				var wait *ownWait
				err := a.RestartWait()
				if errors.As(err, &wait) != own || (err != nil && wait == nil) {
					t.Fatalf("cut %d: an own slot is open: %v; A says: %v", cut, own, err)
				}
				if own {
					named++
					says = err.Error()
				}
				next := r.asks("next")
				if ns, nerr := lookEnds(t, next); errors.Is(nerr, context.DeadlineExceeded) && next.err == nil {
					t.Fatalf("cut %d: the next own write waits on: %+v", cut, ns)
				} else if ns.State == origin.Replied && ns.NoEffect == r.shows("next") {
					t.Fatalf("cut %d: the next own write is told %+v, shown %v", cut, ns, r.shows("next"))
				}
				if !r.sessionReady(r.net.b.sessions[[2]int{roleA, roleB}]) {
					t.Fatalf("cut %d: the session with B is gone", cut)
				}
				r.carriersWell()
				if wasLost == 0 {
					t.Logf("%d cuts: %d times the client has its result, %d times it hears the stop; %d times A names the slot", cut+1, told, doubt, named)
					if says != "" {
						t.Logf("to the operator: %s", says)
					}
					return
				}
			}
		})
	}
}

// The sweep stops only an origin whose sequencer lost its right. With rights that stand,
// and without rights at all, looks at the holder in the middle of an own write stop
// nothing: the write ends as it does without them, and the next one is published.
func TestLook4d4g3K1TheSweepStopsNoOriginWhoseRightStands(t *testing.T) {
	for _, rights := range []bool{false, true} {
		t.Run(fmt.Sprintf("rights %v", rights), func(t *testing.T) {
			t.Parallel()
			for cut := 0; ; cut++ {
				r := newRunWorldWith(t, 211, func(_ int, c *RoleConfig) {
					c.planner = resumingPlanner
					if rights {
						withRunRights(c)
					}
				})
				r.readyChecked()
				_, lost := r.cutAfter(cut)
				w := r.asks("own")
				wasLost := lost()
				a := r.nodes[roleA].r
				for range 3 {
					if err := a.checkSlotHolder(time.Now, time.Hour); err != nil {
						t.Fatal(err)
					}
				}
				r.net.lose.set(nil)
				r.reopen()
				if err := a.checkSlotHolder(time.Now, time.Hour); err != nil {
					t.Fatal(err)
				}
				if why := w.origin.Blocked(); why != nil {
					t.Fatalf("cut %d: the origin is gated behind a look at the holder: %v", cut, why)
				}
				switch s := w.status(); {
				case s.State == origin.Replied && r.shows("own") != s.NoEffect:
				case s.Grant == nil && !r.shows("own"):
				default:
					t.Fatalf("cut %d: the write is %+v, shown %v", cut, s, r.shows("own"))
				}
				if err := r.published(r.asks("next"), "next"); err != nil {
					t.Fatalf("cut %d: the next own write: %v", cut, err)
				}
				if wasLost == 0 {
					return
				}
			}
		})
	}
}

// A restart of A behind the sweep: the sequencer's right is stopped in the middle of an own
// write, the sweep stops the origin, and the power of A goes. The successor on A's disk
// begins without the write or is refused by name (part 8, item 5); it never shows a write
// whose client was not told, and never lacks one whose client was told a result.
func TestLook4d4g3K1ARestartBehindTheSweep(t *testing.T) {
	began, refused := 0, 0
	for cut := 0; ; cut++ {
		w := newPowerWorldWith(t, 212, vfs.Lose, func(c *RoleConfig) { withRunRights(c) })
		if !w.begin() || !w.work(1) {
			t.Fatal("dark")
		}
		_, lost := w.cutAfter(cut)
		write := w.asks("own")
		wasLost := lost()
		w.net.lose.set(nil)
		a := w.nodes[roleA].r
		stopAll(t, a, fence.SequencerGate)
		w.net.settle()
		// the closure's own sweep: this world has no client path, which the node's look needs (K2)
		if err := w.closure().checkHolder(time.Now, time.Hour); err != nil {
			t.Fatal(err)
		}
		s, werr := lookEnds(t, write)
		if errors.Is(werr, context.DeadlineExceeded) {
			t.Fatalf("cut %d: the client waits on: %+v", cut, s)
		}
		told := s.State == origin.Replied && !s.NoEffect
		w.cut(false)
		if w.refusedForAnOwnWrite() {
			refused++
		} else {
			began++
			w.finish()
			if w.shows("own") != told {
				t.Fatalf("cut %d: the client was told a result: %v; the successor shows the write: %v", cut, told, w.shows("own"))
			}
		}
		if wasLost == 0 {
			t.Logf("%d cuts: %d successors began, %d were refused by name", cut+1, began, refused)
			return
		}
	}
}

// K2. The cure of K1 is in the sweep, and the sweep runs only at a node that has the client
// path (Replication.checkSlotHolder asks clientClosure, which needs resumes). At an A with
// runs and without it the look at the holder does nothing: the client waits on behind a
// stop of the sequencer alone, and nothing names the slot. The test shows what A does.
func TestLook4d4g3K1TheSweepNeedsTheClientPath(t *testing.T) {
	r := newRunWorldWith(t, 213, func(_ int, c *RoleConfig) { withRunRights(c) })
	r.ready()
	w, _ := r.heldAcceptance(t, acceptedChoice)
	a := r.nodes[roleA].r
	stopAll(t, a, fence.SequencerGate)
	if err := a.checkSlotHolder(time.Now, time.Hour); err != nil {
		t.Fatal(err)
	}
	s, werr := lookEnds(t, w)
	_, open := r.closure().machine.Holder()
	if open && errors.Is(werr, context.DeadlineExceeded) && a.RestartWait() == nil {
		t.Logf("K2: without the client path the look at the holder sweeps nothing: the slot is open, the client waits on (%v), and A names nothing", s.State)
		return
	}
	t.Logf("K2 is cured: the slot is open %v, the client hears %v, A says %v", open, werr, a.RestartWait())
}
