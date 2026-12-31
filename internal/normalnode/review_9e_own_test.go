package normalnode

import (
	"context"
	"fmt"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/fence"
	"git.buetow.org/homelabfs/internal/replication/origin"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
)

// cuts9e ends the session with B at the first n messages of a kind of A to itself, and counts all of that kind.
type cuts9e struct {
	sequencer.Network
	self record.Launch
	kind string
	cut  func()
	n    atomic.Int64
	sent atomic.Int64
}

func (c *cuts9e) at(to record.Launch, kind string) {
	if to == c.self && kind == c.kind {
		c.sent.Add(1)
		if c.n.Add(-1) >= 0 {
			go c.cut() // it waits for the stream lock behind the lock of the node
			time.Sleep(30 * time.Millisecond)
		}
	}
}

func (c *cuts9e) Selected(ctx context.Context, to record.Launch, frame []byte) error {
	c.at(to, "selected")
	return c.Network.Selected(ctx, to, frame)
}

func (c *cuts9e) Published(ctx context.Context, to record.Launch, p record.Published) error {
	c.at(to, "published")
	return c.Network.Published(ctx, to, p)
}

func (r *runWorld) cutsAt9e(kind string) *cuts9e {
	a, log := r.nodes[roleA].r, r.closure().published
	c := &cuts9e{Network: log.next, self: a.local, kind: kind}
	c.cut = func() { a.CloseSession(r.net.b.sessions[[2]int{roleA, roleB}]) }
	log.next = c
	return c
}

// The answer to a repeated acceptance is lost too, again and again, over a second install that keeps the closure in between, and once A forgot every
// frame of the slots before it, as below a start. The last session ends the write.
func TestReview9eTheAnswerIsLostAgain(t *testing.T) {
	for _, kind := range []string{"selected", "published"} {
		for _, between := range []string{"nothing", "install", "forget"} {
			t.Run(kind+" "+between, func(t *testing.T) {
				r := newRunWorldWith(t, 9500, func(_ int, c *RoleConfig) { c.planner = resumingPlanner })
				r.readyChecked()
				at := r.cutsAt9e(kind)
				if err := r.published(r.asks("plain"), "plain"); err != nil || at.sent.Load() != 1 {
					t.Fatalf("an ordinary write: %v; %d messages", err, at.sent.Load())
				}
				at.n.Store(3)
				var w ownAsk
				within9c(t, "the write", func() {
					w = r.asks("own")
					for range 4 {
						time.Sleep(20 * time.Millisecond)
						r.net.settle()
						switch between {
						case "install":
							a := r.nodes[roleA].r
							if err := a.Install(r.authority); err != nil {
								t.Error(err)
							}
							a.selfChecked(a.hash)
							for _, role := range []int{roleB, roleC} {
								_ = a.peerChecked(r.net.open(roleA, role), earlierRuleClients|earlierRulePhaseSlots) // the cut may have ended it
							}
							r.net.settle()
						case "forget":
							cl := r.closure()
							for ref := range cl.framesBelow(cl.view.Selected().Slot) {
								cl.frames.Forget(ref)
							}
							r.reopen()
						default:
							r.reopen()
						}
					}
				})
				t.Logf("%d messages were cut", 3-max(at.n.Load(), 0))
				if at.n.Swap(0) > 2 {
					t.Error("nothing was cut")
				}
				if s := w.status(); s.State != origin.Replied || s.NoEffect || !r.shows("own") {
					t.Fatalf("the write is %+v; %d messages; %v; %v", s, at.sent.Load(), r.net.carriers[roleA].LastError(), r.net.carriers[roleB].LastError())
				}
				before := r.closure().machine.Last().Slot.Serial
				for n := range 2 {
					if err := r.published(r.asks(fmt.Sprint("next ", n)), fmt.Sprint("next ", n)); err != nil {
						t.Error(err)
					}
				}
				r.create("of C")
				if now := r.closure().machine.Last().Slot.Serial; now != before+3 || !r.shows("of C") {
					t.Errorf("three writes took the slots from %d to %d", before, now)
				}
				if !r.sessionReady(r.net.b.sessions[[2]int{roleA, roleB}]) {
					t.Errorf("no session with B: %v", r.net.carriers[roleA].LastError())
				}
			})
		}
	}
}

// B gives the acceptance of a result again long after the write, when A forgot its frames: the session stays, and nothing changes.
func TestReview9eALateRepeatOfAPublishedWrite(t *testing.T) {
	for _, phase := range []uint8{1, acceptedChoice, acceptedResult} {
		r := newRunWorldWith(t, 9510, func(_ int, c *RoleConfig) { c.planner = resumingPlanner })
		r.readyChecked()
		var kept [][]byte
		sent := r.data()
		if err := r.published(r.asks("own"), "own"); err != nil {
			t.Fatal(err)
		}
		_, fromB := sent()
		for _, raw := range fromB {
			if rec, err := record.DecodeNormal(raw); err == nil {
				if a, ok := rec.Payload.(record.MemoryAcceptance); ok && uint8(a.Phase) == phase {
					kept = append(kept, slices.Clone(raw))
				}
			}
		}
		r.net.lose.set(nil)
		if len(kept) != 1 {
			t.Fatalf("phase %d: B gave %d acceptances", phase, len(kept))
		}
		for _, forget := range []bool{false, true} {
			cl := r.closure()
			if forget {
				k := cl.view.Selected().Slot
				k.Serial++
				for ref := range cl.framesBelow(k) {
					cl.frames.Forget(ref)
				}
			}
			before := *cl.machine.Last()
			if err := r.nodes[roleA].r.Data(t.Context(), r.net.b.header(roleB, roleA), kept[0]); err != nil {
				t.Errorf("phase %d, forgotten %v: %v", phase, forget, err)
			}
			r.net.settle()
			if *cl.machine.Last() != before {
				t.Error("the head moved")
			}
			if err := r.published(r.asks(fmt.Sprint("next ", forget)), fmt.Sprint("next ", forget)); err != nil {
				t.Errorf("phase %d, forgotten %v: %v", phase, forget, err)
			}
			r.carriersWell()
		}
	}
}

// A denial of a stopped A ends no session, and one behind a gate that stays shut ends one session each time and no more; with the gate open the
// write has its end.
func TestReview9eADenialAtAStoppedAAndAShutGate(t *testing.T) {
	t.Run("stopped", func(t *testing.T) {
		for _, kinds := range [][]fence.Kind{{fence.SequencerGate}, ofA} {
			r := newRunWorldWith(t, 9520, func(_ int, c *RoleConfig) { withRunRights(c); c.planner = resumingPlanner })
			r.readyChecked()
			if err := r.published(r.asks("own"), "own"); err != nil {
				t.Fatal(err)
			}
			a, id := r.nodes[roleA].r, r.net.b.sessions[[2]int{roleA, roleB}]
			stopAll(t, a, kinds...)
			for n := range 3 {
				w := r.asks(fmt.Sprint("late ", n))
				ctx, end := context.WithTimeout(t.Context(), 2*time.Second)
				_, err := w.origin.Wait(ctx, w.operation)
				end()
				if ctx.Err() == context.DeadlineExceeded && w.err == nil {
					t.Errorf("%d rights stopped: who asks waits on: %v", len(kinds), err)
				}
				t.Log(len(kinds), w.err, err, w.status().State, w.status().Denied)
			}
			if !r.sessionReady(id) {
				t.Errorf("%d rights stopped: a denial ended the session: %v", len(kinds), r.net.carriers[roleA].LastError())
			}
		}
	})
	t.Run("shut", func(t *testing.T) {
		r := newRunWorldWith(t, 9530, func(_ int, c *RoleConfig) { c.planner = resumingPlanner })
		r.readyChecked()
		a := r.nodes[roleA].r
		a.mu.Lock()
		a.clients = true
		a.mu.Unlock()
		shut, open := r.gated9d()
		log := r.closure().published
		at := &atSelf9d{Network: log.next, self: a.local, kind: "grant", beside: shut}
		log.next = at
		w := r.asks("own")
		for n := range 4 {
			id := r.net.b.sessions[[2]int{roleA, roleB}]
			if r.sessionReady(id) {
				t.Logf("round %d: the session lives behind a shut gate", n)
			}
			r.reopen()
		}
		open()
		r.reopen()
		if s := w.status(); s.State != origin.Replied && !s.Withdrawn {
			t.Errorf("behind the gate the write is %+v", s)
		}
		if err := r.published(r.asks("next"), "next"); err != nil {
			t.Error(err)
		}
	})
}

// drop9e loses one PUBLISHED of A to itself, as the end of its session does.
type drop9e struct {
	sequencer.Network
	self record.Launch
	lose atomic.Bool
}

func (c *drop9e) Published(ctx context.Context, to record.Launch, p record.Published) error {
	if to == c.self && c.lose.CompareAndSwap(true, false) {
		return nil
	}
	return c.Network.Published(ctx, to, p)
}

// A's origin still lacks PUBLISHED of a slot as all nodes agree on a start above it. Whoever takes the frames of that slot away from A has to leave the
// origin a way to its answer, or the session with B ends each time: A does not hold the certificate that goes before the result.
func TestReview9eAStartAboveASlotWithoutItsAnswer(t *testing.T) {
	w := newBelowWorld(t, 9540, 24) // whose view gives up what lies below a start
	edit := w.edit
	w.edit = func(m int, s *startsConfig) { edit(m, s); s.frames = 1 } // and starts are made all the time
	w.serveBelow(1)
	log := w.closure().published
	at := &drop9e{Network: log.next, self: w.nodes[roleA].r.local}
	at.lose.Store(true)
	log.next = at
	own := w.asks("unanswered")
	s := own.status()
	if at.lose.Load() || s.State != origin.Resulted {
		t.Fatalf("the write is %+v", s)
	}
	cl := w.closure()
	slot := cl.view.Selected().Slot
	next := slot
	next.Serial++
	held := len(cl.framesBelow(next))
	w.known(4)
	w.known(4)
	for end := time.Now().Add(2 * time.Second); len(cl.framesBelow(next)) > 2 && time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
	}
	left := len(cl.framesBelow(next))
	agreed, _ := w.stores[roleA].Agreed()
	t.Logf("slot %d; the agreed start is at %d; A held %d frames up to the slot, and holds %d", slot.Serial, agreed.Serial, held, left)
	for range 2 {
		w.reopen()
	}
	if s := own.status(); s.State != origin.Replied || !w.sessionReady(w.net.b.sessions[[2]int{roleA, roleB}]) {
		t.Errorf("the write is %+v, the session with B lives %v: %v", s, w.sessionReady(w.net.b.sessions[[2]int{roleA, roleB}]), w.net.carriers[roleA].LastError())
	}
}
