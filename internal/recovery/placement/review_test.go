package placement

import (
	"context"
	"crypto/sha256"
	"errors"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/transition"
)

// A plan that was valid at Begin ends as superseded when the view changes
// before D1 or D5 (here: the registry revision moves). Before D1 nothing is
// reserved, and in neither case does a later step reserve, quiesce, install
// or activate.
func TestViewChangeBeforeDiscoveryEnds(t *testing.T) {
	for _, point := range []string{"D1.before-intent", "D5.before-intent"} {
		t.Run(point, func(t *testing.T) {
			f := newFixture(t, []record.UUID{nA, nB, nC, nD}, vol1)
			p := f.move(1, vol1, nC, nD)
			c := mustBegin(t, f, p)
			f.crashAt = point
			if _, err := c.Run(f.ctx); !errors.Is(err, errCrash) {
				t.Fatalf("no crash: %v", err)
			}
			before, berr := f.ctl.GetReservation(f.ctx, vol1)
			f.registry = 1
			c = f.restart(p)
			if s, err := c.Run(f.ctx); err != nil || c.Result() != transition.Superseded {
				t.Fatalf("attempt not ended: %v %+v %v", c.Result(), s, err)
			}
			after, aerr := f.ctl.GetReservation(f.ctx, vol1)
			if errors.Is(berr, coord.ErrNotFound) != errors.Is(aerr, coord.ErrNotFound) || before.Reservation.Attempt != after.Reservation.Attempt || before.Revision != after.Revision {
				t.Fatalf("a step after the refusal reserved: %+v %v -> %+v %v", before, berr, after, aerr)
			}
			if point == "D1.before-intent" && !errors.Is(aerr, coord.ErrNotFound) {
				t.Fatalf("reservation before D2: %+v %v", after, aerr)
			}
			if _, h := f.activated(); h != f.initial || f.nodes[nA].gate.Closed() || len(f.nodes[nD].installed) != 0 || f.nodes[nA].promised != 0 {
				t.Fatal("ended attempt promised, quiesced, installed or activated")
			}
			fresh := f.move(2, vol1, nC, nD)
			fresh.RegistryRevision = 2
			f.serving(mustBegin(t, f, fresh))
		})
	}
}

// rolledBack is a coordination client that no longer shows any activation.
type rolledBack struct{ Coordination }

func (rolledBack) GetActivation(context.Context, record.UUID) (coord.ActivationRecord, error) {
	return coord.ActivationRecord{}, coord.ErrNotFound
}

// A recorded I4 whose activation is gone while the reservation is still this
// attempt's has lost its evidence: the resumed attempt is quarantined, it is
// not waved through as "superseded later".
func TestActivationEvidenceMissingQuarantines(t *testing.T) {
	f := newFixture(t, []record.UUID{nA, nB, nC, nD}, vol1)
	p := f.move(1, vol1, nC, nD)
	c := mustBegin(t, f, p)
	f.crashAt = "I4.after-complete"
	if _, err := c.Run(f.ctx); !errors.Is(err, errCrash) {
		t.Fatal(err)
	}
	f.coord = rolledBack{f.ctl}
	c = f.restart(p)
	s, err := c.Run(f.ctx)
	if err != nil || s.WaitReason != "quarantined:evidence:I4" || len(f.nodes[nA].served) != 0 {
		t.Fatalf("resumed over a missing activation: %+v %+v %v", s, s.Transition, err)
	}
}

// forged returns a tamper hook that rewrites the answer of one step.
func forged(code uint16, edit func(a *Answer)) func(transition.Key, *Answer) {
	return func(k transition.Key, a *Answer) {
		if k.Code == code {
			edit(a)
		}
	}
}

// The controller accepts no answer that does not bind exactly its request:
// each forged or wrong answer stops the attempt before activation.
func TestAnswersBindTheRequest(t *testing.T) {
	other := record.Launch{Node: nC, Incarnation: uid(0x53)}
	type forgery struct {
		step string
		arm  func(f *fixture)
	}
	cases := map[string]forgery{
		"P1 receipt held by C": {"P1", func(f *fixture) {
			f.tamper = forged(codeP1, func(a *Answer) {
				rc := *a.Receipt
				rc.Holder = other
				a.Receipt, a.Digest = &rc, ackDigest(codeP1, a.Launch, rc)
			})
		}},
		"P1 receipt under another authority": {"P1", func(f *fixture) {
			f.tamper = forged(codeP1, func(a *Answer) {
				rc := *a.Receipt
				rc.Predecessor = sha256.Sum256([]byte("old authority"))
				a.Receipt, a.Digest = &rc, ackDigest(codeP1, a.Launch, rc)
			})
		}},
		"I8 answered by another incarnation": {"I8", func(f *fixture) {
			f.tamper = forged(codeI8, func(a *Answer) { a.Launch.Incarnation = uid(0x5e) })
		}},
		"I3 installation digest": {"I3", func(f *fixture) {
			f.tamper = forged(codeI3, func(a *Answer) { a.Digest[0] ^= 1 })
		}},
		"I6 boundary above the issued frontier": {"I6", func(f *fixture) { f.nodes[nA].overFrontier = true }},
		"P2 readiness through another cut":      {"P2", func(f *fixture) { f.nodes[nD].otherThrough = true }},
	}
	for name, forge := range cases {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t, []record.UUID{nA, nB, nC, nD}, vol1)
			c := mustBegin(t, f, f.move(1, vol1, nC, nD))
			forge.arm(f)
			// The step that received the answer refuses it, not a later
			// record check.
			if s, err := c.Run(f.ctx); err == nil || !strings.Contains(err.Error(), "transition: "+forge.step+": ") {
				t.Fatalf("not refused at %s: %+v %v", forge.step, s.Transition, err)
			}
			if _, h := f.activated(); h != f.initial || len(f.nodes[nA].served) != 0 {
				t.Fatal("activated or served over a refused answer")
			}
		})
	}
}

// A participant answers only as the addressed incarnation: a request for an
// earlier launch has no effect and stores no answer.
func TestParticipantRefusesOtherIncarnation(t *testing.T) {
	f := newFixture(t, []record.UUID{nA, nB, nC, nD}, vol1)
	l := f.nodes[nD]
	stale := l.launch
	stale.Incarnation = uid(0x5d)
	k := transition.Key{Attempt: uid(1), Code: codeP1, Instance: nD}
	req := Request{Catchup: &Catchup{Volume: vol1, Predecessor: f.initial}}
	if _, err := (&Participant{Local: l}).Handle(f.ctx, k, stale, req); !errors.Is(err, ErrUnreachable) {
		t.Fatalf("answered for another incarnation: %v", err)
	}
	if len(l.answers) != 0 || len(l.effects) != 0 {
		t.Fatal("a request for another incarnation had an effect")
	}
	if a, err := (&Participant{Local: l}).Handle(f.ctx, k, l.launch, req); err != nil || a.Launch != l.launch || a.Receipt == nil {
		t.Fatalf("current incarnation: %+v %v", a, err)
	}
}

// A re-install also supersedes an ADMIT attempt stuck past its I6: A's gate
// is closed the same way, and no other placement path would reopen it. S
// stays as it was; the admission is started again afterwards.
func TestReinstallSupersedesStuckAdmit(t *testing.T) {
	f := newFixture(t, []record.UUID{nA, nB, nC}, vol1)
	p := f.admit(1, nD)
	c := mustBegin(t, f, p)
	f.crashAt = "I8.before-intent"
	if _, err := c.Run(f.ctx); !errors.Is(err, errCrash) {
		t.Fatal(err)
	}
	f.down[nD] = true
	c = f.restart(p)
	if s, err := c.Run(f.ctx); err != nil || s.WaitReason != ReasonPromise || !f.nodes[nA].gate.Closed() {
		t.Fatalf("stuck admit: %+v %v", s, err)
	}
	f.serving(mustBegin(t, f, f.reinstall(2, p.Attempt)))
	succ, h := f.activated()
	if h == f.initial || slices.Contains(succ.Admitted, nD) || f.nodes[nA].gate.Closed() {
		t.Fatalf("re-install over a stuck admit: S %v gate closed %v", succ.Admitted, f.nodes[nA].gate.Closed())
	}
	f.down[nD] = false
	if _, err := c.Run(f.ctx); err != nil || c.Result() != transition.Superseded {
		t.Fatalf("stuck admit after the re-install: %v %v", c.Result(), err)
	}
}
