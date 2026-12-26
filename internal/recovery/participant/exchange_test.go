package participant

// The exchange of the steps at an install (T6 slice 6i-5a), and the four steps beside each other, which a launch
// that serves answers as any other (6i-6; task ad5;
// docs/spec/Takeover/16-the-steps-at-a-serving-node.md, "The door of a serving node").

import (
	"errors"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/fence"
	"git.buetow.org/homelabfs/internal/recovery/promise"
)

// stepsUnder is what a node hands to its door for the steps under its two authorities, or their successors.
func (d daemon) stepsUnder(t *testing.T, self record.Launch, successors bool) Config {
	t.Helper()
	cfg := Config{Self: self, Store: d.node.store, Promises: d.promises, Revision: d.node.revision}
	for _, v := range []byte{0x20, 0x30} {
		a := authority(v)
		if !successors {
			cfg.Closures = append(cfg.Closures, d.node.closures[hashOf(t, a)]) // its one set of rights
			continue
		}
		a.Closure = id(0x71)
		c := Closure{Authority: a, Ledger: d.ledger}
		for _, k := range Rights(a, hashOf(t, a), self) {
			p, err := fence.NewParticipant(fence.ParticipantConfig{Domain: fence.Domain{Key: k}, Predecessor: a, Store: d.promises, Grants: noGrants{}, Flush: granted(0)})
			if err != nil {
				t.Fatal(err)
			}
			c.Rights = append(c.Rights, p)
		}
		cfg.Closures = append(cfg.Closures, c)
	}
	return cfg
}

// The steps of an install come behind the door with it, or not at all, and never those of an install that
// failed before. Nobody makes them past the shut door.
func TestAnInstallBringsItsSteps(t *testing.T) {
	_, d, door := behindDoor(t, noEmergency)
	self := launch(nodeA, life1)
	next := d.stepsUnder(t, self, true)
	if err := door.Next(next); !errors.Is(err, ErrInvalid) || door.next != nil {
		t.Fatalf("steps of nobody's install: %v", err)
	}
	try := func(cfg *Config, installed bool) (err error) {
		t.Helper()
		done, e := door.Shut(record.Hash{})
		if e != nil {
			t.Fatal(e)
		}
		if cfg != nil {
			err = door.Next(*cfg)
		}
		if _, asked := askDoor(t, door, requestTo(t, StepGate, self)); !errors.Is(asked, ErrInstalling) {
			t.Fatalf("asked meanwhile: %v", asked)
		}
		done(installed)
		return err
	}
	if err := try(&next, false); err != nil || door.node != d.node || door.next != nil {
		t.Fatalf("a failed install changes the steps: %v", err)
	}
	bad := next
	bad.Closures = []Closure{{}}
	if err := try(&bad, false); !errors.Is(err, ErrInvalid) || door.node != d.node {
		t.Fatalf("steps of nothing: %v", err)
	}
	if err := try(&next, true); err != nil || door.node == nil || door.node == d.node {
		t.Fatalf("no new steps: %v", err)
	}
	if _, err := askDoor(t, door, requestTo(t, StepGate, self)); !errors.Is(err, ErrUnknownPredecessor) {
		t.Fatalf("about the one that is gone: %v", err)
	}
	if err := try(nil, true); err != nil || door.node != nil {
		t.Fatal("an install that brought nothing has steps", err)
	}
}

// Rule 3 of the door: once a successor is here nothing is said about its predecessor, also nothing stored, and
// that alike for each step. Before slice 6i-5a a stored D3 or D4 was still given.
func TestAStoredAnswerAboutOneThatIsGone(t *testing.T) {
	for _, step := range fourSteps {
		_, d, door := behindDoor(t, noEmergency)
		self := launch(nodeA, life1)
		ask := requestTo(t, step, self)
		if _, err := askDoor(t, door, ask); err != nil {
			t.Fatal(step, err)
		}
		if err := door.Open(d.stepsUnder(t, self, true), noEmergency); err != nil {
			t.Fatal(err)
		}
		resp, err := askDoor(t, door, ask)
		if verdict, reason := named(err); !errors.Is(err, ErrUnknownPredecessor) || resp.Answer != nil || verdict != record.StepPerson || reason != record.StepPersonPredecessor {
			t.Fatalf("step %d: %v, %d %d", step, err, verdict, reason)
		}
		other := requestTo(t, step, self)
		other.Closes = other.Closes[:1]
		if _, err := askDoor(t, door, other); !errors.Is(err, ErrOtherRequest) {
			t.Fatalf("step %d for another request: %v", step, err)
		}
	}
}

// A refused ask leaves everything as it is, whichever of the four steps it is for: an emergency goes before all, the
// header is compared before the step, and once a successor is here its predecessor is unknown. Before that, also after
// the node looked at its disk again, the ask reaches the steps, which are for this launch only.
func TestARefusedStepDoesNothing(t *testing.T) {
	var barred error
	root, d, door := behindDoor(t, func() error { return barred })
	self := launch(nodeA, life1)
	root.set(func(int, string, string) error { return nil })
	refused := func(when string, want error, ask func(uint16) Request) {
		t.Helper()
		for _, step := range fourSteps {
			if resp, err := askDoor(t, door, ask(step)); !errors.Is(err, want) || resp.Answer != nil {
				t.Fatalf("%s, step %d: %v", when, step, err)
			}
		}
		if root.n != 0 || len(d.node.store.gates.stopped) != 0 {
			t.Fatalf("%s: a refused ask did something", when)
		}
		for _, r := range d.rights {
			leave, err := r.Admit()
			if err != nil {
				t.Fatalf("%s: %s is stopped: %v", when, r.Domain().Kind, err)
			}
			leave()
		}
	}
	plain := func(step uint16) Request { return requestTo(t, step, self) }
	barred = errors.New("the gate denies all")
	refused("an emergency", ErrEmergency, plain)
	barred = nil
	refused("a wrong closure", ErrInvalid, func(step uint16) Request {
		r := plain(step)
		r.Closure = id(0x77)
		return r
	})
	refused("another launch", ErrOtherLaunch, func(step uint16) Request { return requestTo(t, step, launch(nodeA, life2)) })
	if err := door.Open(d.stepsUnder(t, self, false), noEmergency); err != nil { // the node looks at its disk again
		t.Fatal(err)
	}
	refused("another launch, after the look", ErrOtherLaunch, func(step uint16) Request { return requestTo(t, step, launch(nodeA, life2)) })
	if err := door.Open(d.stepsUnder(t, self, true), noEmergency); err != nil { // a successor is here
		t.Fatal(err)
	}
	refused("the predecessor is gone", ErrUnknownPredecessor, plain)
}

// Each step behind each other one: both are answered and stored, the first one stops every right, and each repeat
// gets the same bytes. A C2 closes each right of both predecessors, whatever came before it, with A's count.
func TestEachStepBehindEachOther(t *testing.T) {
	for _, first := range fourSteps {
		for _, then := range fourSteps {
			_, d, door := behindDoor(t, noEmergency)
			var asks []Request
			var said [][]byte
			for _, step := range []uint16{first, then} {
				ask := requestTo(t, step, launch(nodeA, life1))
				resp, err := askDoor(t, door, ask)
				if err != nil {
					t.Fatalf("step %d behind step %d: %v", then, first, err)
				}
				a, handedOn, err := ReadResponse(ask, resp)
				if err != nil || handedOn || len(a.Results) != 2 {
					t.Fatalf("step %d: %+v, %v", step, a, err)
				}
				for i, r := range a.Results {
					c := d.node.closures[ask.Closes[i].Predecessor]
					if r.Outcome != Done || step == StepRights && len(r.Rights) != len(c.Rights) || step != StepRights && r.Rights != nil {
						t.Fatalf("step %d: %+v", step, r)
					}
				}
				for _, r := range d.rights {
					if _, err := r.Admit(); err == nil {
						t.Fatalf("step %d: %s still acts", step, r.Domain().Kind)
					}
				}
				asks, said = append(asks, ask), append(said, resp.Answer)
			}
			for _, v := range []byte{0x20, 0x30} {
				a := authority(v)
				if err := d.node.store.Held(hashOf(t, a)); !errors.Is(err, ErrGatesStopped) || errors.Is(err, ErrGatesUnanswered) {
					t.Fatalf("its answer does not hold the node: %v", err)
				}
				if kept := errors.Is(d.promises.Shut(a), promise.ErrClosed); kept != (hasPromise(first) || hasPromise(then)) {
					t.Fatalf("steps %d and %d: a promise is kept: %v", first, then, kept)
				}
			}
			for i, ask := range asks {
				if again, err := askDoor(t, door, ask); err != nil || !slices.Equal(again.Answer, said[i]) {
					t.Fatalf("step %d again: %v", ask.Key.Code, err)
				}
			}
		}
	}
}
