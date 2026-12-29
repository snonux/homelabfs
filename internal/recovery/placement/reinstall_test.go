package placement

import (
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/transition"
)

// A re-install starts over a gate that may be shut, so it is past the point of
// no return from its first record on (Takeover, part 17). It never just ends:
// then no attempt would be left whose V1 opens the gate.

// stuck is a move past I6 whose D is lost, with A's gate shut.
func stuck(t *testing.T) (*fixture, Plan) {
	t.Helper()
	f := newFixture(t, []record.UUID{nA, nB, nC, nD}, vol1)
	p := f.move(1, vol1, nC, nD)
	c := mustBegin(t, f, p)
	f.hook = func(at string) { f.down[nD] = f.down[nD] || at == "I6.after-complete" }
	f.waits(c, "P2", ReasonReadiness)
	f.hook = nil
	if !f.nodes[nA].gate.Closed() {
		t.Fatal("gate not shut")
	}
	return f, p
}

// at runs edit the first time the controller is at point.
func (f *fixture) at(point string, edit func()) {
	f.hook = func(at string) {
		if at == point {
			f.hook = nil
			edit()
		}
	}
}

// reopened begins a next re-install over held and requires that it serves.
func (f *fixture) reopened(attempt byte, held record.UUID) {
	f.t.Helper()
	f.serving(mustBegin(f.t, f, f.reinstall(attempt, held)))
	if f.nodes[nA].gate.Closed() {
		f.t.Fatal("gate still shut")
	}
}

var reinstallPoints = []string{"D1.before-intent", "D1.after-intent", "D2.before-intent", "D5.before-intent", "I6.before-intent", "I6.after-intent"}

// The policy changes under a re-install, wherever it is: a person is needed,
// and a next re-install that names it serves. That holds also where the first
// one has not reserved yet and the reservation is still the stuck move's.
func TestReinstallPolicyChangeIsHeld(t *testing.T) {
	for _, point := range reinstallPoints {
		t.Run(point, func(t *testing.T) {
			f, p := stuck(t)
			r := f.reinstall(2, p.Attempt)
			c := mustBegin(t, f, r)
			f.at(point, f.changePolicy)
			if s, err := c.Run(f.ctx); err != nil || !s.OperatorNeeded || s.WaitReason != ReasonPolicy {
				t.Fatalf("%v %+v %+v %v", c.Result(), s, s.Transition, err)
			}
			f.reopened(3, r.Attempt)
		})
	}
}

// The same when the view shows the newer registry, which the plan does not
// name: at D1 nothing but the view can tell.
func TestReinstallRegistryChangeIsHeld(t *testing.T) {
	for _, point := range []string{"D1.before-intent", "D5.before-intent"} {
		t.Run(point, func(t *testing.T) {
			f, p := stuck(t)
			r := f.reinstall(2, p.Attempt)
			c := mustBegin(t, f, r)
			f.at(point, func() { f.registry = 1; f.changePolicy() })
			if s, err := c.Run(f.ctx); err != nil || !s.OperatorNeeded || s.WaitReason != ReasonPolicy {
				t.Fatalf("%v %+v %+v %v", c.Result(), s, s.Transition, err)
			}
			next := f.reinstall(3, r.Attempt)
			next.RegistryRevision = 2
			f.serving(mustBegin(t, f, next))
		})
	}
}

// B is away for one look: the re-install waits and goes on. A next re-install
// may also take over from it.
func TestReinstallWaitsForPair(t *testing.T) {
	for _, point := range reinstallPoints {
		t.Run(point, func(t *testing.T) {
			f, p := stuck(t)
			r := f.reinstall(2, p.Attempt)
			c := mustBegin(t, f, r)
			f.at(point, func() { f.down[nB] = true })
			if s, err := c.Run(f.ctx); err != nil || c.Result() != transition.Active || s.OperatorNeeded || s.Transition.Hold != "WAITING" {
				t.Fatalf("%v %+v %+v %v", c.Result(), s, s.Transition, err)
			}
			f.down[nB] = false
			if point == "D1.before-intent" {
				f.reopened(3, r.Attempt)
				return
			}
			f.serving(c)
			if f.nodes[nA].gate.Closed() {
				t.Fatal("gate still shut")
			}
		})
	}
}

// The I4 of the stuck attempt commits after the re-install began and before it
// reserved. The re-install names the replaced authority and cannot go on; it
// says so instead of ending in silence with the gate shut.
func TestReinstallOverLateActivationIsHeld(t *testing.T) {
	f := newFixture(t, []record.UUID{nA, nB, nC, nD}, vol1)
	l := &lateActivation{Coordination: f.ctl, f: f}
	f.coord = l
	p := f.move(1, vol1, nC, nD)
	c := mustBegin(t, f, p)
	f.hook = func(at string) { f.crashAt = map[bool]string{true: "I4.before-intent"}[l.sent != nil] }
	if _, err := c.Run(f.ctx); !errors.Is(err, errCrash) {
		t.Fatal(err)
	}
	f.hook, f.coord = nil, nil
	rc := mustBegin(t, f, f.reinstall(2, p.Attempt))
	if _, err := f.ctl.Activate(f.ctx, *l.sent); err != nil {
		t.Fatal(err)
	}
	if s, err := rc.Run(f.ctx); err != nil || !s.OperatorNeeded || s.WaitReason != ReasonAuthority {
		t.Fatalf("%v %+v %v", rc.Result(), s, err)
	}
}

// A takeover that replaced the authority brings its own V1: then the
// re-install ends.
func TestReinstallEndsForATakeover(t *testing.T) {
	f := newFixture(t, []record.UUID{nA, nB, nC}, vol1)
	f.serving(mustBegin(t, f, f.admit(1, nD)))
	p := f.move(2, vol1, nC, nD)
	c := mustBegin(t, f, p)
	f.crashAt = "I8.before-intent"
	if _, err := c.Run(f.ctx); !errors.Is(err, errCrash) {
		t.Fatal(err)
	}
	rc := mustBegin(t, f, f.reinstall(3, p.Attempt))
	supersedeByCrashPath(t, f, uid(8))
	if s, err := rc.Run(f.ctx); err != nil || rc.Result() != transition.Superseded {
		t.Fatalf("%v %+v %v", rc.Result(), s, err)
	}
}
