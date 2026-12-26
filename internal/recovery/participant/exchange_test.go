package participant

// The exchange of the steps at an install, and what a launch says that serves (T6 slice 6i-5a, task ad5;
// docs/spec/Takeover/16-the-steps-at-a-serving-node.md, "The door of a serving node").

import (
	"errors"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/fence"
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

// promised are the two steps that keep a promise, and stops the two that only stop.
var stops, promised = []uint16{StepGate, StepPreserve}, []uint16{StepPromise, StepRights}

// servedDoor is a door whose launch served under one of the two authorities that each request names, and lost it.
func servedDoor(t *testing.T, barred func() error) (*faultFS, daemon, *Door) {
	t.Helper()
	root, d, door := behindDoor(t, barred)
	done, err := door.Shut(record.Hash{})
	if err != nil {
		t.Fatal(err)
	}
	door.Served(hashOf(t, authority(0x30)))
	done(false) // the install failed after that
	return root, d, door
}

// A launch that served under an authority keeps no promise about it, before any effect, for its whole life. The
// header is compared first, and an emergency goes before all. Another authority is not concerned.
func TestALaunchThatServedKeepsNoPromise(t *testing.T) {
	var barred error
	root, d, door := servedDoor(t, func() error { return barred })
	self := launch(nodeA, life1)
	root.set(func(int, string, string) error { return nil })
	refused := func(want error, steps []uint16) {
		t.Helper()
		for _, step := range steps {
			resp, err := askDoor(t, door, requestTo(t, step, self))
			if verdict, reason := named(err); !errors.Is(err, want) || resp.Answer != nil || want == ErrServed && (verdict != record.StepPerson || reason != record.StepPersonOther) {
				t.Fatalf("step %d: %v, %d %d", step, err, verdict, reason)
			}
		}
		if root.n != 0 || len(d.node.store.gates.stopped) != 0 {
			t.Fatal("a refused ask did something")
		}
		for _, r := range d.rights {
			leave, err := r.Admit()
			if err != nil {
				t.Fatalf("%s is stopped: %v", r.Domain().Kind, err)
			}
			leave()
		}
	}
	refused(ErrServed, promised)
	barred = errors.New("the gate denies all")
	refused(ErrEmergency, fourSteps)
	barred = nil
	wrong := requestTo(t, StepGate, self)
	wrong.Closure = id(0x77)
	if _, err := askDoor(t, door, wrong); !errors.Is(err, ErrInvalid) {
		t.Fatalf("a wrong closure: %v", err)
	}
	if err := door.Open(d.stepsUnder(t, self, false), noEmergency); err != nil { // the node looks at its disk again
		t.Fatal(err)
	}
	refused(ErrServed, promised)
	if err := door.Open(d.stepsUnder(t, self, true), noEmergency); err != nil { // a successor is here
		t.Fatal(err)
	}
	refused(ErrUnknownPredecessor, fourSteps)
}

// It stops, and says what is only in RAM: D3 and D4 are answered, each as at a held node, and stored. The two
// others go on being refused behind them, and leave the stop and the answers as they are.
func TestALaunchThatServedStops(t *testing.T) {
	for _, step := range stops {
		_, d, door := servedDoor(t, noEmergency)
		ask := requestTo(t, step, launch(nodeA, life1))
		first, err := askDoor(t, door, ask)
		if err != nil {
			t.Fatalf("step %d: %v", step, err)
		}
		if a, handedOn, err := ReadResponse(ask, first); err != nil || handedOn || len(a.Results) != 2 || a.Results[0].Outcome != Done {
			t.Fatalf("step %d: %+v, %v", step, a, err)
		}
		for _, r := range d.rights {
			if _, err := r.Admit(); err == nil {
				t.Fatalf("step %d: %s still acts", step, r.Domain().Kind)
			}
		}
		if err := d.node.store.Held(hashOf(t, authority(0x30))); !errors.Is(err, ErrGatesStopped) || errors.Is(err, ErrGatesUnanswered) {
			t.Fatalf("step %d: its answer does not hold the node: %v", step, err)
		}
		for _, late := range promised {
			if _, err := askDoor(t, door, requestTo(t, late, launch(nodeA, life1))); !errors.Is(err, ErrServed) || kept(d, late) != nil {
				t.Fatalf("step %d behind step %d: %v", late, step, err)
			}
		}
		if again, err := askDoor(t, door, ask); err != nil || !slices.Equal(again.Answer, first.Answer) {
			t.Fatalf("step %d again: %v", step, err)
		}
	}
}
