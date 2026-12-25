package normalnode

// B's ordinary role for A's own writes under B's right as the memory (T6 slice 6f-2;
// docs/spec/Takeover/14-the-rights-of-a-serving-node.md, "B's memory of transactions", item 4).
// A's end is carried by hand, as in run_own_write_test.go.

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/fence"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/replication/memory"
	"git.buetow.org/homelabfs/internal/transport"
)

func newOwnWorld(t *testing.T, seed uint64) *runWorld {
	t.Helper()
	r := newRunWorldWith(t, seed, func(_ int, c *RoleConfig) { withRunRights(c) })
	r.ready()
	return r
}

// durableFor is A's DURABLE for its own frame ref.
func (r *runWorld) durableFor(ref record.NormalRef) record.NormalControl {
	return record.NormalControl{Header: r.net.b.header(roleA, roleB), Payload: record.Durable{Stream: ref.Stream, Through: ref.Sequence, Last: ref}}
}

// certified makes A's certificate of w and its result, which part 2 of the own writes will make.
func (r *runWorld) certified(w ownWrite) (certificate, result []byte, ref record.NormalRef) {
	r.t.Helper()
	h, held := r.heldAtB(w)
	raw := r.a.grants[len(r.a.grants)-1]
	rec, err := record.DecodeNormal(raw)
	g, ok := rec.Payload.(record.NormalGrant)
	if err != nil || !ok || !held || len(h.Accepted) != 2 {
		r.t.Fatalf("no slot to certify: %v, %T, %+v", err, rec.Payload, h)
	}
	accepted, err := record.DecodeNormal(h.Accepted[1].Frame)
	if err != nil {
		r.t.Fatal(err)
	}
	choice := accepted.Payload.(record.MemoryAcceptance).Target
	add := func(sequence uint64, payload any) ([]byte, record.NormalRef) {
		rec.Sequence, rec.Payload = sequence, payload
		raw, err := record.EncodeNormal(rec)
		if err != nil {
			r.t.Fatal(err)
		}
		ref, err := record.NormalReference(raw)
		if err != nil {
			r.t.Fatal(err)
		}
		return raw, ref
	}
	certificate, selected := add(choice.Sequence+1, record.SlotSelection{Grant: w.grant, Slot: g.Slot, Predecessor: g.Predecessor, Outcome: 1, Choice: choice, Acceptance: h.Accepted[1].Ref, Volumes: []record.UUID{g.Origin.Volume}})
	result, ref = add(choice.Sequence+2, record.NormalResult{Grant: w.grant, Selected: record.SelectedRef{Slot: g.Slot, Certificate: selected}, Value: g.Result})
	return certificate, result, ref
}

// ownPlaces are the steps of B's ordinary role that end in an acceptance. Each brings a write of A
// up to before its step, and returns the message that begins it.
var ownPlaces = map[string]func(*testing.T, *runWorld) (step func(context.Context, *Replication) error){
	"the fragment": func(t *testing.T, r *runWorld) func(context.Context, *Replication) error {
		var mu sync.Mutex
		var fragment []byte
		r.net.lose.set(func(f transport.Frame) bool {
			ref, err := record.NormalReference(f.Body)
			if f.Kind != transport.Data || err != nil || ref.Kind != record.NormalFragmentKind || f.Source != r.nodes[roleA].launch.Node {
				return false
			}
			mu.Lock()
			defer mu.Unlock()
			fragment = append([]byte(nil), f.Body...)
			return true
		})
		if _, ok := r.own("own"); !ok || fragment == nil {
			t.Fatal("A sent no fragment")
		}
		return dataOf(r, fragment)
	},
	"the fragment again": func(t *testing.T, r *runWorld) func(context.Context, *Replication) error {
		h := r.holdBack(true, true)
		if _, ok := r.own("own"); !ok {
			t.Fatal("no grant")
		}
		fragment, _, _ := h.get(t)
		return dataOf(r, fragment)
	},
	"the DURABLE of the choice": func(t *testing.T, r *runWorld) func(context.Context, *Replication) error {
		h := r.holdBack(false, true)
		if _, ok := r.own("own"); !ok {
			t.Fatal("no grant")
		}
		_, _, durable := h.get(t)
		return func(ctx context.Context, b *Replication) error { return b.Control(ctx, durable) }
	},
	"the choice behind its DURABLE": func(t *testing.T, r *runWorld) func(context.Context, *Replication) error {
		h := r.holdBack(true, true)
		if _, ok := r.own("own"); !ok {
			t.Fatal("no grant")
		}
		_, choice, durable := h.get(t)
		if err := r.nodes[roleB].r.Control(t.Context(), durable); err != nil {
			t.Fatal(err)
		}
		return dataOf(r, choice)
	},
	"the DURABLE of the result": func(t *testing.T, r *runWorld) func(context.Context, *Replication) error {
		_, result, ref := certifiedAtB(t, r)
		if err := dataOf(r, result)(t.Context(), r.nodes[roleB].r); err != nil {
			t.Fatal(err)
		}
		return func(ctx context.Context, b *Replication) error { return b.Control(ctx, r.durableFor(ref)) }
	},
	"the result behind its DURABLE": func(t *testing.T, r *runWorld) func(context.Context, *Replication) error {
		_, result, ref := certifiedAtB(t, r)
		if err := r.nodes[roleB].r.Control(t.Context(), r.durableFor(ref)); err != nil {
			t.Fatal(err)
		}
		return dataOf(r, result)
	},
}

func dataOf(r *runWorld, frame []byte) func(context.Context, *Replication) error {
	return func(ctx context.Context, b *Replication) error {
		return b.Data(ctx, r.net.b.header(roleA, roleB), frame)
	}
}

func certifiedAtB(t *testing.T, r *runWorld) (certificate, result []byte, ref record.NormalRef) {
	t.Helper()
	w, ok := r.own("own")
	if err := r.accepted(w); !ok || err != nil {
		t.Fatal(ok, err)
	}
	certificate, result, ref = r.certified(w)
	if err := dataOf(r, certificate)(t.Context(), r.nodes[roleB].r); err != nil {
		t.Fatal(err)
	}
	return certificate, result, ref
}

// answersOfB counts what B sends A as DATA from now on. Nothing is held back any more.
func (r *runWorld) answersOfB(at func()) *atomic.Int64 {
	n, b := new(atomic.Int64), r.nodes[roleB].launch.Node
	r.net.lose.set(func(f transport.Frame) bool {
		if f.Source == b && f.Kind == transport.Data {
			n.Add(1)
			if at != nil {
				at()
			}
		}
		return false
	})
	return n
}

// lastSlot is what B holds of the last slot that A granted.
func (r *runWorld) lastSlot() (memory.Holding, bool) {
	r.t.Helper()
	ref, err := record.NormalReference(r.a.grants[len(r.a.grants)-1])
	if err != nil {
		r.t.Fatal(err)
	}
	return r.partner().Writes().Holding(ref)
}

// At each place of B's ordinary role: with its right B gives one answer. With the right stopped it
// takes no slot, accepts nothing and sends nothing, a repeat neither, and the session stays.
func TestAStoppedMemoryTakesNoOwnWrite(t *testing.T) {
	for name, place := range ownPlaces {
		t.Run(name, func(t *testing.T) {
			for _, stopped := range []bool{false, true} {
				r := newOwnWorld(t, 9800)
				step, b := place(t, r), r.nodes[roleB].r
				before, _ := r.lastSlot()
				sent := r.answersOfB(nil)
				if stopped {
					stopAll(t, b, fence.PartnerMemory)
				}
				if err := step(t.Context(), b); err != nil {
					t.Fatalf("stopped %v: %v", stopped, err)
				}
				r.net.settle()
				after, held := r.lastSlot()
				if !stopped {
					if sent.Load() == 0 || !held || name != "the fragment again" && len(after.Accepted) <= len(before.Accepted) {
						t.Fatalf("with its right B sent %d answers and has %d acceptances after %d", sent.Load(), len(after.Accepted), len(before.Accepted))
					}
					continue
				}
				if sent.Load() != 0 || len(after.Accepted) != len(before.Accepted) || held != (name != "the fragment") {
					t.Fatalf("a stopped B sent %d answers, holds the slot %v and has %d acceptances after %d", sent.Load(), held, len(after.Accepted), len(before.Accepted))
				}
				if !r.partner().Known().Lost || r.closure().machine.RunsBlocked() == nil {
					t.Fatalf("B says %+v, and A %v", r.partner().Known(), r.closure().machine.RunsBlocked())
				}
				if held && !b.roles.partners.Holds(b.hash) {
					t.Fatal("B says that it kept nothing, over a slot of its ordinary role")
				}
				r.carriersWell()
			}
		})
	}
}

// Drain waits for a B that is sending an answer of its ordinary role, at each of the places.
func TestDrainWaitsForAnAnswerToAnOwnWrite(t *testing.T) {
	for name, place := range ownPlaces {
		t.Run(name, func(t *testing.T) {
			r := newOwnWorld(t, 9810)
			step, b := place(t, r), r.nodes[roleB].r
			right := rightOf(t, b, fence.PartnerMemory)
			var early atomic.Bool
			var once sync.Once
			sent := r.answersOfB(func() {
				once.Do(func() {
					right.Stop()
					early.Store(drainedNow(right))
				})
			})
			if err := step(t.Context(), b); err != nil {
				t.Fatal(err)
			}
			drained(t, right)
			if sent.Load() == 0 || early.Load() {
				t.Fatalf("B sent %d answers, and was drained while one was on its way: %v", sent.Load(), early.Load())
			}
		})
	}
}

func drainedNow(p *fence.Participant) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	return p.Drain(ctx) == nil
}

// The stop comes when B has its right and waits for its lock. B's roles may be ended before the step
// then, which refuses the slot. That is the stop and no fault of A: the session stays.
func TestAStopBetweenTheRightAndTheLock(t *testing.T) {
	for range 20 {
		r := newOwnWorld(t, 9820)
		step, b, p := ownPlaces["the fragment"](t, r), r.nodes[roleB].r, r.partner()
		right, sent := rightOf(t, b, fence.PartnerMemory), r.answersOfB(nil)
		p.lock.Lock()
		out := make(chan error, 1)
		go func() { out <- step(t.Context(), b) }()
		time.Sleep(20 * time.Millisecond)
		right.Stop()
		inside := !drainedNow(right)
		p.Stop() // as watchMemory, had it got the lock first
		p.lock.Unlock()
		if err := <-out; err != nil {
			t.Fatal(err)
		}
		r.net.settle()
		if _, held := r.lastSlot(); held || sent.Load() != 0 {
			t.Fatalf("B took the slot %v and sent %d answers", held, sent.Load())
		}
		r.carriersWell()
		if inside {
			return
		}
	}
	t.Fatal("the step never had its right before the stop")
}

// D4 at a B that holds nothing but an ordinary slot says that its RAM is lost.
func TestD4AtABThatHoldsAnOwnWrite(t *testing.T) {
	r := newRunWorldWith(t, 9830, func(_ int, c *RoleConfig) { withRunRights(c) })
	b := r.nodes[roleB].r
	ram := func() participant.RAM {
		t.Helper()
		_, ram, err := partnerLedger{streamLedger{b.roles.cfg.Journals.(*SharedJournals), r.authority, b.local.Node, b.roles.cfg.Journal}, &b.roles.partners}.Preserve(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		return ram
	}
	if got := ram(); got != participant.RAMEmpty {
		t.Fatalf("before any slot: %v", got)
	}
	r.net.open(roleA, roleB)
	r.net.open(roleA, roleC)
	w, ok := r.own("own")
	if err := r.accepted(w); !ok || err != nil {
		t.Fatal(ok, err)
	}
	stopAll(t, b, fence.PartnerMemory)
	if got := ram(); got != participant.RAMLost {
		t.Fatalf("behind an own write of A: %v", got)
	}
}
