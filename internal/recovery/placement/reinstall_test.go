package placement

import (
	"context"
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/coord"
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

// lostActivation is a move whose I4 is on the way and whose controller is gone.
func lostActivation(t *testing.T) (*fixture, Plan, *lateActivation) {
	t.Helper()
	f := newFixture(t, []record.UUID{nA, nB, nC, nD}, vol1)
	l := &lateActivation{Coordination: f.ctl, f: f}
	f.coord = l
	p := f.move(1, vol1, nC, nD)
	c := mustBegin(t, f, p)
	f.hook = func(at string) { f.crashAt = map[bool]string{true: "I4.before-intent"}[l.sent != nil] }
	if _, err := c.Run(f.ctx); !errors.Is(err, errCrash) {
		t.Fatal(err)
	}
	f.hook, f.coord, f.crashAt = nil, nil, ""
	return f, p, l
}

// The I4 of the stuck attempt commits after the re-install began and before it
// reserved. The re-install names the replaced authority and cannot go on; it
// says so instead of ending in silence with the gate shut. That holds for a
// second re-install, too, whose plan names only the first.
func TestReinstallOverLateActivationIsHeld(t *testing.T) {
	for _, chain := range []bool{false, true} {
		f, p, l := lostActivation(t)
		rc := mustBegin(t, f, f.reinstall(2, p.Attempt))
		if chain {
			f.down[nB] = true
			f.waits(rc, "D1", ReasonPair)
			f.down[nB] = false
			rc = mustBegin(t, f, f.reinstall(3, uid(2)))
		}
		if _, err := f.ctl.Activate(f.ctx, *l.sent); err != nil {
			t.Fatal(err)
		}
		if s, err := rc.Run(f.ctx); err != nil || !s.OperatorNeeded || s.WaitReason != ReasonAuthority {
			t.Fatalf("chain %v: %v %+v %v", chain, rc.Result(), s, err)
		}
	}
}

// lateReserve loses the first Reserve on the way. It commits after all when
// arrives is called: before the next Reserve (atReserve), or behind the first
// read after the loss, together with a policy change.
type lateReserve struct {
	Coordination
	f         *fixture
	sent      *coord.ReserveRequest
	atReserve bool
	done      bool
}

func (l *lateReserve) arrives() {
	if l.sent == nil || l.done {
		return
	}
	l.done = true
	if _, err := l.Coordination.Reserve(l.f.ctx, *l.sent); err != nil {
		l.f.t.Errorf("late reservation: %v", err)
	}
}

func (l *lateReserve) Reserve(ctx context.Context, req coord.ReserveRequest) (coord.AttemptRecord, error) {
	if l.sent == nil {
		l.sent = &req
		return coord.AttemptRecord{}, coord.ErrUnavailable
	}
	if l.atReserve && req.Attempt != l.sent.Attempt {
		l.arrives()
	}
	return l.Coordination.Reserve(ctx, req)
}

func (l *lateReserve) read() {
	if !l.atReserve && l.sent != nil && !l.done {
		l.arrives()
		l.f.changePolicy()
	}
}

func (l *lateReserve) GetPolicy(ctx context.Context) (coord.Snapshot, error) {
	s, err := l.Coordination.GetPolicy(ctx)
	l.read()
	return s, err
}

func (l *lateReserve) GetAttempt(ctx context.Context, id record.UUID) (coord.AttemptRecord, error) {
	a, err := l.Coordination.GetAttempt(ctx, id)
	l.read()
	return a, err
}

// The reservation of the first re-install arrives while the second one, which
// took over from it, reserves. The second one is not over for that.
func TestReinstallSurvivesLateReservation(t *testing.T) {
	f, p := stuck(t)
	f.coord = &lateReserve{Coordination: f.ctl, f: f, atReserve: true}
	r := f.reinstall(2, p.Attempt)
	c := mustBegin(t, f, r)
	f.crashAt = "D2.before-intent"
	if _, err := c.Run(f.ctx); !errors.Is(err, errCrash) {
		t.Fatal(err)
	}
	if _, err := c.Step(f.ctx); !errors.Is(err, coord.ErrNotFound) {
		t.Fatalf("reservation not lost: %v", err)
	}
	f.reopened(3, r.Attempt)
}

// At D2 the policy is read before the attempt. In the other order a
// reservation that commits between the two reads would be taken for none.
func TestPolicyIsReadBeforeTheReservation(t *testing.T) {
	f := newFixture(t, []record.UUID{nA, nB, nC, nD}, vol1)
	f.coord = &lateReserve{Coordination: f.ctl, f: f}
	p := f.move(1, vol1, nC, nD)
	f.ends(mustBegin(t, f, p))
	if intents(f.logs[p.Attempt], codeD5) != 1 {
		t.Fatal("ended at D2 although it had reserved")
	}
}

// A takeover that has reserved goes first, whatever else the view shows: the
// re-install ends and is not held for a person.
func TestReinstallEndsForAReservedTakeover(t *testing.T) {
	f, p := stuck(t)
	rc := mustBegin(t, f, f.reinstall(2, p.Attempt))
	pred, ph := f.activated()
	reserveByCrashPath(t, f, uid(8), pred, ph)
	f.registry = 1
	if s, err := rc.Run(f.ctx); err != nil || rc.Result() != transition.Superseded {
		t.Fatalf("%v %+v %v", rc.Result(), s, err)
	}
}

// beforeReserve runs once, right before the first Reserve.
type beforeReserve struct {
	Coordination
	run func()
}

func (b *beforeReserve) Reserve(ctx context.Context, req coord.ReserveRequest) (coord.AttemptRecord, error) {
	if run := b.run; run != nil {
		b.run = nil
		run()
	}
	return b.Coordination.Reserve(ctx, req)
}

// A takeover that has activated its authority and not served yet still needs
// its reservation: an attempt that lost it ends, and with it the V1. D2 takes
// it from nobody but the attempt that activated the authority of the plan.
func TestTakeoverKeepsItsReservationUntilItServes(t *testing.T) {
	takes := func(t *testing.T, f *fixture) (reserve, activate func()) {
		pred, ph := f.activated()
		return func() { reserveByCrashPath(t, f, uid(8), pred, ph) }, func() { activateByCrashPath(t, f, uid(8), pred) }
	}
	kept := func(t *testing.T, f *fixture, c *transition.Controller) {
		if s, err := c.Run(f.ctx); err != nil || c.Result() != transition.Superseded {
			t.Fatalf("%v %+v %v", c.Result(), s, err)
		}
		if res, err := f.ctl.GetReservation(f.ctx, vol1); err != nil || res.Reservation.Attempt != uid(8) {
			t.Fatalf("the takeover lost its reservation: %+v %v", res.Reservation, err)
		}
	}
	t.Run("re-install, between D1 and D2", func(t *testing.T) {
		f, p := stuck(t)
		reserve, activate := takes(t, f)
		c := mustBegin(t, f, f.reinstall(2, p.Attempt))
		f.at("D2.before-intent", func() { reserve(); activate() })
		kept(t, f, c)
	})
	t.Run("re-install, in its Reserve and before the next try", func(t *testing.T) {
		f, p := stuck(t)
		reserve, activate := takes(t, f)
		f.coord = &beforeReserve{Coordination: f.ctl, run: reserve}
		c := mustBegin(t, f, f.reinstall(2, p.Attempt))
		for range 3 { // D1 and the move past it, then D2
			if _, err := c.Step(f.ctx); errors.Is(err, coord.ErrRediscover) {
				activate()
				kept(t, f, c)
				return
			}
		}
		t.Fatal("no reservation in between")
	})
	t.Run("move", func(t *testing.T) {
		f := newFixture(t, []record.UUID{nA, nB, nC}, vol1)
		f.serving(mustBegin(t, f, f.admit(1, nD)))
		c := mustBegin(t, f, f.move(2, vol1, nC, nD))
		f.at("D2.before-intent", func() { supersedeByCrashPath(t, f, uid(8)) })
		kept(t, f, c)
	})
}

// Only a re-install counts: what a takeover names may be live elsewhere.
func TestSupersededIsOfReinstallsOnly(t *testing.T) {
	for trigger, want := range map[transition.Trigger]int{transition.TriggerPlacement: 1, transition.TriggerSequencer: 0, transition.TriggerCold: 0} {
		f := newFixture(t, []record.UUID{nA, nB, nC, nD}, vol1)
		log, err := f.store.Create(f.ctx, uid(1), record.Launch{Node: nA, Incarnation: uid(0x70)}, transition.AttemptHeader{Trigger: trigger,
			Members: []record.UUID{vol1}, Predecessors: []record.Hash{f.initial}, Supersedes: []record.UUID{uid(9)}})
		if err != nil {
			t.Fatal(err)
		}
		if got := len(Superseded(log)); got != want || PastQuiesce(log) != (want == 1) {
			t.Fatalf("trigger %d: %d superseded, past %v", trigger, got, PastQuiesce(log))
		}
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
