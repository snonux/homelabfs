package normalnode

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/replication/origin"
	"git.buetow.org/homelabfs/internal/transport"
)

// Tests of the review of slice 6f1 (docs/spec/Transactions/15-memory-below-a-start.md).

// ofC6f1 are all frames of C's journal under the present authority.
func (w *cutWorld) ofC6f1() (all []record.NormalRef, raws [][]byte) {
	w.t.Helper()
	own := w.svc[roleC].current().own
	if err := eachFrame(w.t.Context(), CheckpointStream{Stream: own.Stream(), Source: own}, func(raw []byte, ref record.NormalRef) (bool, error) {
		all, raws = append(all, ref), append(raws, slices.Clone(raw))
		return true, nil
	}); err != nil {
		w.t.Fatal(err)
	}
	return all, raws
}

// A dies right after its view gave up what lies below a start of which B and C have not noted that all agree. B dies
// too, or lives and is sealed. Whichever stores of starts are read, no recovery has another history than the full
// replay; with A's it has one.
func TestReview6f1ADiesRightAfterTheTurn(t *testing.T) {
	for _, both := range []bool{true, false} {
		t.Run(fmt.Sprint("B dies ", both), func(t *testing.T) {
			w := newBelowWorld(t, 7300, 10)
			w.serveBelow(1)
			for range 8 {
				w.more()
				w.room(5)
			}
			for m := range w.nodes {
				if err := w.trim(m); err != nil && !errors.Is(err, errTrimNoStart) {
					t.Fatal(m, err)
				}
			}
			for range 2 {
				w.more()
			}
			w.room(5)
			var at [roles]uint64
			for m, s := range w.stores {
				k, _ := s.Agreed()
				at[m] = k.Serial
			}
			w.stop2()
			w.cut(both)
			got, whole := w.recovered()
			sameHistory(t, "all stores", got, whole)
			for _, of := range [][]int{{roleA}, {roleB}, {roleC}, {roleB, roleC}} {
				got, err := w.find(func(e *runEvidence) {
					e.Starts = nil
					for _, m := range of {
						e.Starts = append(e.Starts, w.stores[m])
					}
				})
				t.Logf("agreed at %v; stores of %v: %v", at, of, err)
				if err != nil && of[0] != roleA && (errors.Is(err, origintxn.ErrWaiting) || errors.Is(err, fsapi.Unavailable)) {
					continue
				}
				if err != nil {
					t.Fatal(err)
				}
				sameHistory(t, fmt.Sprint("stores of ", of), got, whole)
			}
		})
	}
}

// A trim ends inside a slot that A's memory role still holds: the first frames of the slot are gone, and the last ones,
// with the frame at the start's cut, stay until C's next instance is full too. Until then the role does not let that
// slot go, so the view gives up nothing and is full. A role that let the slot go before the trim serves on.
func TestReview6f1ATrimThatEndsInsideASlot(t *testing.T) {
	for _, late := range []bool{false, true} {
		t.Run(fmt.Sprint("late ", late), func(t *testing.T) {
			var closed atomic.Bool
			w := newBelowWorld(t, 7301, 32)
			edit := w.edit
			w.edit = func(m int, s *startsConfig) {
				edit(m, s)
				s.frames = 1
				c := &w.nodes[m].r.roles.cfg
				holds := c.holds
				c.holds = func(ctx context.Context, frames []record.NormalRef) error {
					if closed.Load() {
						return ErrNotReady // the release has not come so far
					}
					return holds(ctx, frames)
				}
			}
			w.serveBelow(1)
			closed.Store(late)
			// C writes until the frames of its last write lie in two instances.
			var low, last uint64
			for n := 0; low == 0; n++ {
				if n > 20 {
					t.Fatal("no write in two instances")
				}
				before := lastOf(w.svc[roleC].current().own.OriginSource)
				if s, effect := w.toldC(w.asksOfC(fmt.Sprint("theirs ", n))); !effect {
					t.Fatalf("%+v", s)
				}
				last = lastOf(w.svc[roleC].current().own.OriginSource)
				for _, i := range w.svc[roleC].current().own.Instances() {
					if i.First > before+1 && i.First <= last {
						low = i.First
					}
				}
			}
			newest, _ := w.closure().published.Newest()
			own := func(what string) {
				if s := w.asks(what).status(); s.Denied != nil {
					first := fsapi.Errno(s.Denied.Code)
					w.step2(100)
					if s = w.asks("again").status(); s.Denied != nil {
						at, _ := w.stores[roleA].Agreed()
						var held []uint64
						for _, s := range w.closure().recipient.Settled() {
							held = append(held, s.Slot.Serial)
						}
						t.Fatalf("own write %q is denied with %v, and 100 steps later with %v: %d claims, start at slot %d, A's memory role holds the slots %v; A's copy of C's journal begins at %d of %d",
							what, first, fsapi.Errno(s.Denied.Code), len(w.closure().view.Claims()), at.Serial, held, w.gone(roleA)[roleC]+1, last)
					}
				}
			}
			own("behind it")
			own("and another")
			at := w.agreed(newest.Slot.Serial)
			own("the next question")
			w.agreed(at.Serial)
			w.everyone(at)
			trims := func() {
				for m := range w.nodes {
					if err := w.trim(m); err != nil {
						t.Fatal(m, err)
					}
				}
			}
			for n := 0; w.gone(roleA)[roleC]+1 != low; n++ {
				if n > 50 {
					t.Fatalf("A's copy of C's journal begins at %d, not at %d", w.gone(roleA)[roleC]+1, low)
				}
				w.step2(3)
				trims()
			}
			closed.Store(false)
			w.step2(20)
			for n := range 40 { // C is idle, and A goes on with starts. The instance that has the rest of the slot fills later
				own(fmt.Sprint("alone ", n))
				w.step2(5)
			}
		})
	}
}

// ofC6f1x are C's frames from A's untrimmed disk as the test kept it: C trims its own journal too.
func (w *cutWorld) ofC6f1x() (all []record.NormalRef, raws [][]byte) {
	w.t.Helper()
	stream := w.svc[roleC].current().own.Stream()
	for _, raw := range w.was[roleC] {
		if ref, err := record.NormalReference(raw); err == nil && ref.Stream == stream {
			all, raws = append(all, ref), append(raws, raw)
		}
	}
	return all, raws
}

// A version that a reader pins stays at a retirement, and the one at the cut goes. The next look at the same start
// must not take the older one for the version at the cut.
func TestReview6f1APinnedOlderVersion(t *testing.T) {
	w := newBelowWorld(t, 7302, 24)
	edit := w.edit
	w.edit = func(m int, s *startsConfig) { edit(m, s); s.frames = 1 }
	w.serveBelow(1)
	w.more()
	w.rounds()
	cl := w.closure()
	old, ok := cl.view.NewestAt(1 << 40)
	if !ok {
		t.Fatal("no version")
	}
	pin, err := cl.view.PinVersion(&old)
	if err != nil {
		t.Fatal(err)
	}
	at := w.unretired()
	w.more() // behind the start
	r := w.svc[roleA].current()
	r.starts.again = time.Time{}
	w.until("turn below the start", func() bool { return r.starts.run != nil && r.starts.run.over() && r.starts.retired >= at.Serial })
	start, images, _, err := w.stores[roleA].LoadDigest(t.Context(), at.Digest)
	if err != nil {
		t.Fatal(err)
	}
	b, err := cl.below(start, images)
	t.Logf("old %d, start %d: %+v, %v", old.Slot.Serial, at.Serial, b, err)
	if errors.Is(err, errContradiction) {
		t.Errorf("the second look at a start that agrees: %v", err)
	}
	pin.Release()
}

// A copy of a frame behind the start is bad. The view gave up what the start covers, so it has room, and says so.
func TestReview6f1DamageBehindTheStart(t *testing.T) {
	var from atomic.Uint64
	w := newBelowWorld(t, 7303, 10)
	edit := w.edit
	w.edit = func(m int, s *startsConfig) {
		edit(m, s)
		c := &w.nodes[m].r.roles.cfg
		holds := c.holds
		c.holds = func(ctx context.Context, frames []record.NormalRef) error {
			if n := from.Load(); m == roleA && n > 0 && frames[0].Sequence > n {
				return errors.New("a frame of the copy is bad")
			}
			return holds(ctx, frames)
		}
	}
	w.serveBelow(1)
	at := w.unretired()
	all, _ := w.ofC6f1()
	from.Store(all[len(all)-1].Sequence)
	w.more()
	before := len(w.closure().view.Claims())
	s := w.svc[roleA].current().starts
	s.again = time.Time{}
	w.step2(30)
	after := len(w.closure().view.Claims())
	t.Logf("start %d: %d claims, then %d; retired %d, stuck %v", at.Serial, before, after, s.retired, s.stuck.Load())
	if after >= before {
		t.Error("damage behind the start keeps what the start covers")
	}
}

// PUBLISHED and RESULT_ACCEPT of a write of C are lost. A goes on with writes of its own, its view gives the slot up and
// all trim. Then C comes back with a new session: its client is answered, and so is the next write of C. A repeat of
// C's frames of older slots changes nothing.
func TestReview6f1AnOriginThatComesBackForASlotBelow(t *testing.T) {
	w := newBelowWorld(t, 7304, 10)
	w.serveBelow(1)
	for range 4 {
		w.more()
		w.room(5)
	}
	a, c := w.nodes[roleA].launch.Node, w.nodes[roleC].launch.Node
	w.net.lose.set(func(f transport.Frame) bool {
		if f.Source != a || f.Destination != c {
			return false
		}
		if f.Kind == transport.NormalControl {
			x, err := record.DecodeControl(f.Body)
			_, published := x.Payload.(record.Published)
			return err == nil && published
		}
		x, err := record.DecodeNormal(f.Body)
		p, ok := x.Payload.(record.MemoryAcceptance)
		return err == nil && ok && p.Phase == resultPhase
	})
	op := w.asksOfC("lost")
	if s, _ := w.toldC(op); s.State == origin.Replied {
		t.Fatal("C has its answer")
	}
	newest, _ := w.closure().published.Newest()
	for n := range 6 {
		if s := w.asks(fmt.Sprint("alone ", n)).status(); s.State != origin.Replied || s.NoEffect || s.Denied != nil {
			t.Fatalf("%+v", s)
		}
		w.room(5)
	}
	w.agreed(newest.Slot.Serial)
	w.room(5)
	for m := range w.nodes {
		if err := w.trim(m); err != nil && !errors.Is(err, errTrimNoStart) {
			t.Fatal(m, err)
		}
	}
	if low := w.closure().view.Claims(); slices.ContainsFunc(low, func(c logicalview.Claim) bool { return c.Stage.Slot.Serial <= newest.Slot.Serial }) {
		t.Fatal("the view still has the slot")
	}
	w.net.lose.set(nil)
	between := func(x, y int) {
		id := w.net.b.sessions[[2]int{x, y}]
		for _, i := range []int{x, y} {
			w.nodes[i].r.CloseSession(id)
		}
		w.net.settle()
		w.net.open(x, y)
	}
	between(roleA, roleC)
	between(roleA, roleB)
	if s, effect := w.toldC(op); !effect || s.Result == nil {
		t.Fatalf("C after its return: %+v, carriers %v, %v", s, w.net.carriers[roleA].LastError(), w.net.carriers[roleC].LastError())
	}
	frames := len(w.closure().frames.Refs())
	all, raws := w.ofC6f1x()
	header := w.net.b.header(roleC, roleA)
	for i, ref := range all {
		_ = w.closure().data(t.Context(), header, ref, raws[i])
		_ = w.closure().durable(t.Context(), header, record.Durable{Stream: ref.Stream, Through: ref.Sequence, Last: ref})
	}
	w.net.settle()
	if now := len(w.closure().frames.Refs()); now != frames {
		t.Errorf("A has %d frames behind the repeats, and %d before", now, frames)
	}
	w.more()
	w.room(5)
	w.stop2()
	w.cut(false)
	got, whole := w.recovered()
	sameHistory(t, "behind the return", got, whole)
}
