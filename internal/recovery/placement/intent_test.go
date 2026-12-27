package placement

import (
	"context"
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/transition"
)

// The conditions N2, N7 and N8 of Takeover part 17: the INTENT of I6 is the
// point of no return, I6 answers after A's own open slot, and what can only
// fail later is asked before the INTENT.

// waits runs the attempt and requires WAITING(reason) at step.
func (f *fixture) waits(c *transition.Controller, step, reason string) {
	f.t.Helper()
	s, err := c.Run(f.ctx)
	if err != nil || c.Result() != transition.Active || s.Transition.Step != step || s.WaitReason != reason || s.OperatorNeeded {
		f.t.Fatalf("want %s WAITING(%s): %v %+v %+v %v", step, reason, c.Result(), s, s.Transition, err)
	}
}

// ends runs the attempt and requires that it ended by itself with A's gate
// untouched, no promise and the activation as it was.
func (f *fixture) ends(c *transition.Controller) {
	f.t.Helper()
	_, before := f.activated()
	if s, err := c.Run(f.ctx); err != nil || c.Result() != transition.Superseded {
		f.t.Fatalf("attempt not ended: %v %+v %+v %v", c.Result(), s, s.Transition, err)
	}
	if _, h := f.activated(); h != before || f.nodes[nA].gate.Closed() {
		f.t.Fatal("ended attempt left an activation or a closed gate")
	}
}

// profiles are the attempts with an I6 that a plan can start directly.
func profiles(t *testing.T, run func(t *testing.T, f *fixture, p Plan)) {
	t.Run("move", func(t *testing.T) {
		f := newFixture(t, []record.UUID{nA, nB, nC, nD}, vol1)
		run(t, f, f.move(1, vol1, nC, nD))
	})
	t.Run("admit", func(t *testing.T) {
		f := newFixture(t, []record.UUID{nA, nB, nC}, vol1)
		run(t, f, f.admit(1, nD))
	})
}

// N2: A shut its gate and the answer is lost. No plan but a re-install may
// follow, and the re-install brings the V1 that opens the gate.
func TestReinstallAfterLostQuiesceAnswer(t *testing.T) {
	profiles(t, func(t *testing.T, f *fixture, p Plan) {
		c := mustBegin(t, f, p)
		f.loseQuiesce = true
		f.waits(c, "I6", ReasonQuiesce)
		if !f.nodes[nA].gate.Closed() || len(f.nodes[nA].answers) != 0 {
			t.Fatal("not the case: A must have a shut gate and no stored answer")
		}
		f.loseQuiesce = false
		other := p
		other.Attempt = uid(2)
		if _, err := f.begin(other); reason(err) != ReasonLive {
			t.Fatalf("second plan over a shut gate: %v", err)
		}
		f.serving(mustBegin(t, f, f.reinstall(3, p.Attempt)))
		if f.nodes[nA].gate.Closed() {
			t.Fatal("gate still shut after the re-install")
		}
		if _, err := c.Run(f.ctx); err != nil || c.Result() != transition.Superseded {
			t.Fatalf("superseded attempt: %v %v", c.Result(), err)
		}
	})
}

// N2: the line is the INTENT itself. A crash before it leaves an attempt that
// no re-install names; one crash later the re-install is admitted.
func TestReinstallAdmittedFromTheIntent(t *testing.T) {
	for point, want := range map[string]string{"I6.before-intent": ReasonReinstall, "I6.after-intent": ""} {
		t.Run(point, func(t *testing.T) {
			f := newFixture(t, []record.UUID{nA, nB, nC, nD}, vol1)
			p := f.move(1, vol1, nC, nD)
			c := mustBegin(t, f, p)
			f.crashAt = point
			if _, err := c.Run(f.ctx); !errors.Is(err, errCrash) {
				t.Fatal(err)
			}
			f.restart(p)
			rc, err := f.begin(f.reinstall(2, p.Attempt))
			if reason(err) != want {
				t.Fatalf("re-install: %v, want %q", err, want)
			}
			if want == "" {
				f.serving(rc)
			}
		})
	}
}

// N2: B is away for one look only after A shut its gate. The attempt waits
// and goes on; it never just ends, for then nobody could open the gate.
func TestPairAwayAfterIntentWaits(t *testing.T) {
	profiles(t, func(t *testing.T, f *fixture, p Plan) {
		c := mustBegin(t, f, p)
		f.loseQuiesce = true
		f.waits(c, "I6", ReasonQuiesce)
		f.loseQuiesce, f.down[nB] = false, true
		f.waits(c, "I6", ReasonQuiesce)
		f.down[nB] = false
		f.serving(c)
	})
}

// Before the INTENT a lost pair still ends the attempt, also when it goes
// away between the last step and the INTENT, and the next plan can start.
func TestPairAwayBeforeIntentEnds(t *testing.T) {
	profiles(t, func(t *testing.T, f *fixture, p Plan) {
		c := mustBegin(t, f, p)
		f.hook = func(point string) { f.down[nB] = f.down[nB] || point == "I6.before-intent" }
		f.ends(c)
		f.hook, f.down[nB] = nil, false
		next := p
		next.Attempt = uid(2)
		f.serving(mustBegin(t, f, next))
	})
}

// openSlots are the ways in which A's node can describe a write of its own
// that is open at I6.
func openSlots() map[string]func(*Quiesced) {
	behind := func(q *Quiesced) {
		for i := range q.Boundary {
			q.Boundary[i].Selected.Slot.Serial = 8
		}
	}
	return map[string]func(*Quiesced){
		"cuts below the frontier": behind,
		"A named as the head":     func(q *Quiesced) { behind(q); a := nA; q.Head = &a },
		"two slots behind a head": func(q *Quiesced) { behind(q); q.IssuedThrough++; c := nC; q.Head = &c },
	}
}

// N7: a write of A is open at I6. A answers when the slot has ended, not
// before: nothing is stored, and b is then the issued frontier.
func TestQuiesceWaitsForOwnOpenSlot(t *testing.T) {
	for name, open := range openSlots() {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t, []record.UUID{nA, nB, nC, nD}, vol1, vol2)
			p := f.move(1, vol1, nC, nD)
			c := mustBegin(t, f, p)
			f.nodes[nA].open = open
			f.waits(c, "I6", ReasonQuiesce)
			if !f.nodes[nA].gate.Closed() || len(f.nodes[nA].answers) != 0 || f.nodes[nA].promised != 0 {
				t.Fatal("A answered, or promised, with a slot of its own open")
			}
			f.nodes[nA].open = nil
			f.serving(c)
			q := f.nodes[nA].answers[transition.Key{Attempt: p.Attempt, Code: codeI6, Instance: nA}].Quiesced
			if q == nil || highest(q.Boundary) != q.IssuedThrough {
				t.Fatalf("boundary %+v", q)
			}
		})
	}
}

// N7: the controller refuses such an answer too, whatever A's node says.
func TestControllerRefusesCutBelowFrontier(t *testing.T) {
	for name, open := range openSlots() {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t, []record.UUID{nA, nB, nC, nD}, vol1, vol2)
			c := mustBegin(t, f, f.move(1, vol1, nC, nD))
			f.tamper = forged(codeI6, func(a *Answer) {
				q := *a.Quiesced
				q.Boundary = append([]record.NormalCut(nil), q.Boundary...)
				open(&q)
				a.Quiesced, a.Digest = &q, ackDigest(codeI6, a.Launch, q)
			})
			s, err := c.Run(f.ctx)
			if err == nil || s.Transition.Step != "I6" || f.nodes[nA].promised != 0 {
				t.Fatalf("accepted a boundary with an open slot: %+v %v", s.Transition, err)
			}
		})
	}
}

// N7: a head slot of another origin does not hold A's answer up. I7 settles
// it, and then b has to be the frontier too, whether the slot had an effect or
// not: b then names its selection.
func TestHeadOfAnotherOriginIsSettledByI7(t *testing.T) {
	for name, serial := range map[string]uint64{"settled": 9, "still open": 8} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t, []record.UUID{nA, nB, nC, nD}, vol1, vol2)
			f.nodes[nA].open = func(q *Quiesced) {
				q.Boundary[0].Selected.Slot.Serial, q.Boundary[1].Selected.Slot.Serial = 8, 7
				c := nC
				q.Head = &c
			}
			f.nodes[nC].closed = func(q *Quiesced) { q.Boundary[1].Selected.Slot.Serial = serial }
			c := mustBegin(t, f, f.move(1, vol1, nC, nD))
			if serial == 9 {
				f.serving(c)
				return
			}
			if s, err := c.Run(f.ctx); err == nil || s.Transition.Step != "I7" || f.nodes[nA].promised != 0 {
				t.Fatalf("b below the frontier after I7: %+v %v", s.Transition, err)
			}
		})
	}
}

// Only one member has to reach the frontier: slots are numbered over the
// whole closure.
func TestBoundaryReachesFrontierInOneMember(t *testing.T) {
	f := newFixture(t, []record.UUID{nA, nB, nC, nD}, vol1, vol2)
	f.nodes[nA].open = func(q *Quiesced) { q.Boundary[0].Selected.Slot.Serial = 3 }
	f.serving(mustBegin(t, f, f.move(1, vol1, nC, nD)))
}

// N8: right after an admission A has published nothing under the new
// authority. A move is refused before anything is written, and again at D5
// and before the INTENT; one write later it runs.
func TestVolumeWithoutSlotIsRefused(t *testing.T) {
	f := newFixture(t, []record.UUID{nA, nB, nC}, vol1)
	f.serving(mustBegin(t, f, f.admit(1, nD)))
	_, h := f.activated()
	f.unwritten[h] = true
	if _, err := f.begin(f.move(2, vol1, nC, nD)); reason(err) != ReasonNoSlot || f.nodes[nA].gate.Closed() {
		t.Fatalf("move without a slot: %v", err)
	}
	for i, point := range []string{"D5.before-intent", "I6.before-intent"} {
		f.unwritten[h] = false
		c := mustBegin(t, f, f.move(byte(3+i), vol1, nC, nD))
		f.hook = func(at string) { f.unwritten[h] = f.unwritten[h] || at == point }
		f.ends(c)
		f.hook = nil
	}
	f.unwritten[h] = false
	f.serving(mustBegin(t, f, f.move(5, vol1, nC, nD)))
}

// One member without a slot is enough to refuse the closure.
func TestEveryMemberNeedsASlot(t *testing.T) {
	f := newFixture(t, []record.UUID{nA, nB, nC, nD}, vol1, vol2)
	v, _ := f.view(f.ctx)
	v.Published = []record.UUID{vol1}
	for _, p := range []Plan{f.move(1, vol1, nC, nD), f.move(1, vol2, nC, nD)} {
		if err := Check(p, v); reason(err) != ReasonNoSlot {
			t.Fatalf("V2 has no slot: %v", err)
		}
	}
}

// N8: a policy change before the INTENT ends the attempt with the volume
// serving, and a new plan under the new revision runs.
func TestPolicyChangeBeforeIntentEnds(t *testing.T) {
	for _, point := range []string{"D5.before-intent", "P1.before-intent", "I6.before-intent"} {
		t.Run(point, func(t *testing.T) {
			f := newFixture(t, []record.UUID{nA, nB, nC, nD}, vol1)
			c := mustBegin(t, f, f.move(1, vol1, nC, nD))
			f.changeAt(point)
			f.ends(c)
			f.serving(mustBegin(t, f, f.move(2, vol1, nC, nD)))
		})
	}
}

// changeAt changes the policy the first time the controller is at point.
func (f *fixture) changeAt(point string) {
	f.hook = func(at string) {
		if at == point {
			f.hook = nil
			f.changePolicy()
		}
	}
}

// needsReinstall requires NEEDS_OPERATOR(policy-changed), also of a resumed
// controller, and that a re-install under the new policy serves again.
func (f *fixture) needsReinstall(c *transition.Controller, p Plan) {
	f.t.Helper()
	_, before := f.activated()
	for range 2 {
		if s, err := c.Run(f.ctx); err != nil || !s.OperatorNeeded || s.WaitReason != ReasonPolicy {
			f.t.Fatalf("want NEEDS_OPERATOR(%s): %+v %+v %v", ReasonPolicy, s, s.Transition, err)
		}
		if _, h := f.activated(); h != before {
			f.t.Fatal("activated under another policy")
		}
		c = f.restart(p)
	}
	f.serving(mustBegin(f.t, f, f.reinstall(7, p.Attempt)))
	if f.nodes[nA].gate.Closed() {
		f.t.Fatal("gate still shut after the re-install")
	}
	if _, err := c.Run(f.ctx); err != nil || c.Result() != transition.Superseded {
		f.t.Fatalf("superseded attempt: %v %v", c.Result(), err)
	}
}

// N8: from the INTENT until I4 has committed a policy change needs a person,
// at every step between, and is no wait.
func TestPolicyChangeAfterIntentNeedsOperator(t *testing.T) {
	for _, point := range []string{"I6.after-intent", "I6.after-complete", "I7.after-complete", "P2.after-complete", "I8.after-effect",
		"I1.before-intent", "I2.after-intent", "I3.after-complete", "I4.before-intent", "I4.after-intent"} {
		t.Run(point, func(t *testing.T) {
			f := newFixture(t, []record.UUID{nA, nB, nC, nD}, vol1)
			p := f.move(1, vol1, nC, nD)
			c := mustBegin(t, f, p)
			f.changeAt(point)
			f.needsReinstall(c, p)
		})
	}
}

// The gate is not even asked for when the policy changed right after the
// INTENT, and no promise is asked for when it changed after I6.
func TestPolicyChangeStopsBeforeTheNextEffect(t *testing.T) {
	f := newFixture(t, []record.UUID{nA, nB, nC, nD}, vol1)
	c := mustBegin(t, f, f.move(1, vol1, nC, nD))
	f.changeAt("I6.after-intent")
	if s, err := c.Run(f.ctx); err != nil || !s.OperatorNeeded || f.nodes[nA].gate.Closed() {
		t.Fatalf("%+v %v", s, err)
	}
	f = newFixture(t, []record.UUID{nA, nB, nC, nD}, vol1)
	c = mustBegin(t, f, f.move(1, vol1, nC, nD))
	f.changeAt("I6.after-complete")
	if s, err := c.Run(f.ctx); err != nil || !s.OperatorNeeded || f.nodes[nA].promised != 0 || f.nodes[nB].promised != 0 {
		t.Fatalf("%+v %v", s, err)
	}
}

// racingPolicy changes the policy inside I4: after the last look and before
// (or, with after set, behind) the activation transaction, whose answer is
// then lost.
type racingPolicy struct {
	Coordination
	f     *fixture
	after bool
}

func (r racingPolicy) Activate(ctx context.Context, req coord.ActivateRequest) (coord.ActivatedClosure, error) {
	if !r.after {
		r.f.changePolicy()
		return r.Coordination.Activate(ctx, req)
	}
	if _, err := r.Coordination.Activate(ctx, req); err != nil {
		r.f.t.Errorf("activate: %v", err)
	}
	r.f.changePolicy()
	return coord.ActivatedClosure{}, coord.ErrUnavailable
}

// N8: the change meets the I4 transaction itself.
func TestPolicyChangeDuringActivation(t *testing.T) {
	f := newFixture(t, []record.UUID{nA, nB, nC, nD}, vol1)
	p := f.move(1, vol1, nC, nD)
	f.coord = racingPolicy{Coordination: f.ctl, f: f}
	c := mustBegin(t, f, p)
	f.hook = func(at string) {
		if at == "I4.after-effect" {
			f.coord = nil
		}
	}
	f.needsReinstall(c, p)

	f = newFixture(t, []record.UUID{nA, nB, nC, nD}, vol1)
	f.coord = racingPolicy{Coordination: f.ctl, f: f, after: true}
	f.serving(mustBegin(t, f, f.move(1, vol1, nC, nD)))
}

// N8: once I4 has committed a policy change holds back nothing, also when
// only the read of the activation shows that it did.
func TestPolicyChangeAfterActivationIsNothing(t *testing.T) {
	for _, point := range []string{"I4.after-effect", "I4.after-complete", "I5.before-intent", "V1.after-intent"} {
		t.Run(point, func(t *testing.T) {
			f := newFixture(t, []record.UUID{nA, nB, nC, nD}, vol1)
			p := f.move(1, vol1, nC, nD)
			c := mustBegin(t, f, p)
			f.crashAt = point
			if _, err := c.Run(f.ctx); !errors.Is(err, errCrash) {
				t.Fatal(err)
			}
			f.changePolicy()
			f.serving(f.restart(p))
			if act, err := f.ctl.GetActivation(f.ctx, vol1); err != nil || act.Activation.Attempt != p.Attempt {
				t.Fatalf("activation: %+v %v", act, err)
			}
		})
	}
}
