package normalnode

import (
	"fmt"
	"math/rand/v2"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/transport"
)

// Attacks of the durability review of a Sync that loses its session (9b5, R2).

// lastSync is what the wire had of the last barrier of node i since frame from.
type lastSync struct {
	cut       uint64 // the newest slot that its cut covers
	done      *record.BarrierDone
	cancelled bool
}

func (c *clientWorld) syncOf(i, from int) (out lastSync) {
	c.net.mu.Lock()
	defer c.net.mu.Unlock()
	var op record.UUID
	for _, f := range c.net.sent[from:] {
		m, err := record.DecodeControl(f.Body)
		if err != nil || f.Kind != transport.NormalControl {
			continue
		}
		node := c.nodes[i].launch.Node
		switch p := m.Payload.(type) {
		case record.BarrierRequest:
			if m.Header.Sender.Node == node {
				op, out = p.Operation, lastSync{}
			}
		case record.BarrierCut:
			if p.Operation == op {
				out.cut = p.Body.Cuts[0].Selected.Slot.Serial
			}
		case record.BarrierDone:
			if p.Operation == op {
				out.done = &p
			}
		case record.Cancel:
			out.cancelled = out.cancelled || p.Operation == op
		}
	}
	return out
}

func (c *clientWorld) sentSoFar() int {
	c.net.mu.Lock()
	defer c.net.mu.Unlock()
	return len(c.net.sent)
}

// B and C write and sync at once, while the session of one or of both is lost at a random
// message, the return included. A Sync that succeeds has a cut with every write that was
// acknowledged before it, attested on the session it was sent on, and never given up. In the end nothing is held.
func TestReviewLostSyncsRandom(t *testing.T) {
	for seed := range uint64(80) {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			t.Parallel()
			rng := rand.New(rand.NewPCG(seed, 95))
			c := newClientWorldWith(t, 9500+seed, ClientOptions{Barriers: true, HolderWait: time.Hour})
			c.writes(roleB, "first of B")
			c.writes(roleC, "first of C")
			c.net.settle()
			for round := range 12 {
				acked, from := c.published(), c.sentSoFar()
				var calls [roles]*fsapi.Request
				var syncs [roles]bool
				cuts := rng.IntN(3)
				victims := []int{roleB, roleC}[rng.IntN(2):]
				session := map[fsapi.UUID]bool{}
				for _, v := range victims {
					session[c.sessionOf(v)] = true
				}
				at, n := make(chan struct{}, 1), int64(1+rng.IntN(14))
				if cuts > 0 {
					left := n
					c.net.lose.set(func(f transport.Frame) bool {
						c.net.mu.Lock()
						defer c.net.mu.Unlock()
						if !session[f.Session] {
							return false
						}
						if left--; left == 0 {
							at <- struct{}{}
						}
						return left <= 0
					})
				}
				for _, i := range []int{roleB, roleC} {
					if syncs[i] = rng.IntN(2) == 0; syncs[i] {
						calls[i] = reviewRootSync(c, i)
						continue
					}
					var err error
					if calls[i], err = c.create(i, fmt.Sprintf("%d of %d", round, i)); err != nil {
						t.Fatal(err)
					}
				}
				for k := range cuts {
					select {
					case <-at:
					case <-time.After(20 * time.Millisecond):
					}
					for _, v := range victims {
						c.away(v, c.sessionOf(v))
					}
					c.net.settle()
					if k == cuts-1 {
						c.net.lose.set(nil)
					}
					for _, v := range victims {
						id := c.net.open(roleA, v)
						c.net.mu.Lock()
						if k < cuts-1 { // lost again, during the return
							session[id] = true
						}
						c.net.mu.Unlock()
					}
				}
				for _, i := range []int{roleB, roleC} {
					code := c.code(calls[i])
					if !syncs[i] || code != fsapi.OK {
						continue
					}
					if s := c.syncOf(i, from); s.done == nil || s.done.Code != 0 || s.done.Barrier == nil || s.cancelled || s.cut < acked {
						t.Fatalf("round %d: a Sync of %d succeeded with %+v behind slot %d", round, i, s, acked)
					}
				}
				c.net.settle()
				c.until("A holds nothing", c.quiescent)
			}
			for _, i := range []int{roleB, roleC} {
				c.writes(i, fmt.Sprint("last of ", i))
				if err := c.nodes[i].r.OriginGate(); err != nil {
					t.Fatal(err)
				}
				if code := c.code(reviewRootSync(c, i)); code != fsapi.OK {
					t.Fatalf("the last Sync of %d: %v", i, code)
				}
			}
			c.slots()
		})
	}
}

// A BARRIER of the ended session that A takes up behind the CANCEL for it must not count:
// its origin has forgotten it.
func TestReviewLateBarrierBehindItsCancel(t *testing.T) {
	c := newClientWorldWith(t, 9700, ClientOptions{Barriers: true, HolderWait: time.Hour})
	c.writes(roleC, "file")
	c.net.settle()
	first := c.sessionOf(roleC)
	from := c.sentSoFar()
	at := c.lost(first, 3) // GETATTR, its reply, BARRIER
	q := reviewRootSync(c, roleC)
	<-at
	c.away(roleC, first)
	_ = c.code(q)
	var late record.NormalControl
	c.net.mu.Lock()
	for _, f := range c.net.sent[from:] {
		if m, err := record.DecodeControl(f.Body); err == nil {
			if _, ok := m.Payload.(record.BarrierRequest); ok {
				late = m
			}
		}
	}
	c.net.mu.Unlock()
	if late.Payload == nil {
		t.Fatal("no BARRIER was sent")
	}
	c.net.lose.set(nil)
	c.net.open(roleA, roleC)
	c.net.settle()
	if err := c.nodes[roleA].r.Control(t.Context(), late); err == nil {
		t.Error("A took a BARRIER of an ended session")
	}
	c.until("A holds nothing", c.quiescent)
	c.writes(roleC, "later")
}
