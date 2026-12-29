package placement

import (
	"errors"
	"fmt"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/transition"
)

func reason(err error) string {
	var r *Refusal
	if errors.As(err, &r) {
		return r.Reason
	}
	return ""
}

// The plan refusals of Takeover.md "Step 2" and the F05 paragraph. Check is
// pure: a refusal writes nothing.
// refusalCase is one refused plan; view changes the observed state first.
type refusalCase struct {
	plan Plan
	view func(*View)
}

// refusalCases maps each refusal reason (with a "/x" or digit suffix for a
// second case of the same reason) to a plan that must be refused with it.
func refusalCases(f *fixture) map[string]refusalCase {
	stale := f.move(1, vol1, nC, nD)
	stale.Authority[0] ^= 1
	oldRegistry := f.move(1, vol1, nC, nD)
	oldRegistry.RegistryRevision = 9
	grows := f.move(1, vol1, record.UUID{}, nD)
	return map[string]refusalCase{
		ReasonLeavingPair + "/A": {plan: f.move(1, vol1, nA, nD)},
		ReasonLeavingPair + "/B": {plan: f.move(1, vol1, nB, nD)},
		ReasonTargetInR:          {plan: f.move(1, vol1, nC, nB)},
		ReasonLeavingNotInR:      {plan: f.move(1, vol1, nD, nD)},
		ReasonShape:              {plan: grows},
		ReasonAuthority:          {plan: stale},
		ReasonRegistry:           {plan: oldRegistry},
		ReasonVolume:             {plan: f.move(1, vol2, nC, nD)},
		ReasonTargetPending:      {plan: f.move(1, vol1, nC, nD), view: func(v *View) { v.Admitted = sorted(nA, nB, nC) }},
		ReasonTargetNotInS:       {plan: f.move(1, vol1, nC, nD), view: func(v *View) { v.Authority.Admitted = sorted(nA, nB, nC) }},
		ReasonPair: {plan: f.move(1, vol1, nC, nD), view: func(v *View) {
			v.Alive = slices.DeleteFunc(v.Alive, func(l record.Launch) bool { return l.Node == nB })
		}},
		ReasonTargetDown:          {plan: f.move(1, vol1, nC, nD), view: func(v *View) { v.Alive = v.Alive[:0] }},
		ReasonEmergency:           {plan: f.move(1, vol1, nC, nD), view: func(v *View) { v.Emergency = true }},
		ReasonLive:                {plan: f.move(1, vol1, nC, nD), view: func(v *View) { v.Live = []Live{{Attempt: uid(9), Trigger: transition.TriggerAdmit}} }},
		ReasonAdmitted:            {plan: f.admit(1, nD)},
		ReasonTargetPending + "2": {plan: f.admit(1, uid(0x99)), view: func(v *View) { v.Authority.Admitted = sorted(nA, nB, nC) }},
		ReasonReinstall:           {plan: f.reinstall(1, uid(9))},
		ReasonReinstall + "/live": {plan: f.reinstall(1, uid(9)), view: func(v *View) { v.Live = []Live{{Attempt: uid(9), Trigger: transition.TriggerPlacement}} }},
		ReasonReinstall + "/kind": {plan: f.reinstall(1, uid(9)), view: func(v *View) {
			v.Live = []Live{{Attempt: uid(9), Trigger: transition.TriggerPlacement - 1, Quiesced: true}}
		}},
		ReasonClosure: {plan: func() Plan { p := f.move(1, vol1, nC, nD); p.Closure = uid(5); return p }()},
	}
}

func TestCheckRefusals(t *testing.T) {
	f := newFixture(t, []record.UUID{nA, nB, nC, nD}, vol1)
	v, _ := f.view(f.ctx)
	if err := Check(f.move(1, vol1, nC, nD), v); err != nil {
		t.Fatalf("valid move refused: %v", err)
	}
	cases := refusalCases(f)
	for name, c := range cases {
		vv := v
		vv.Authority.Admitted = slices.Clone(v.Authority.Admitted)
		vv.Alive = slices.Clone(v.Alive)
		if c.view != nil {
			c.view(&vv)
		}
		// A case that changes S is checked against that S's own hash.
		if h, herr := record.NormalAuthorityHash(vv.Authority); herr == nil && !slices.Equal(vv.Authority.Admitted, v.Authority.Admitted) {
			c.plan.Authority = h
		}
		err := Check(c.plan, vv)
		want := name
		if i := len(reason(err)); i > 0 && len(name) > i {
			want = name[:i]
		}
		if !errors.Is(err, ErrRefused) || reason(err) != want {
			t.Errorf("%s: got %v", name, err)
		}
	}
	// A re-install is admitted only against the stuck placement attempt.
	vv := v
	vv.Live = []Live{{Attempt: uid(9), Trigger: transition.TriggerPlacement, Quiesced: true}}
	if err := Check(f.reinstall(1, uid(9)), vv); err != nil {
		t.Fatalf("re-install of a stuck attempt refused: %v", err)
	}
}

func replicasOf(a record.NormalAuthority, v record.UUID) []record.UUID {
	for _, x := range a.Volumes {
		if x.Volume == v {
			return x.Replicas
		}
	}
	return nil
}

// A move runs the 14 PLACEMENT steps to SERVING: one activation naming the
// attempt, R'(V) = R(V) - X + D, S and the pair unchanged, the gate closed at
// I6 and reopened only at V1.
func TestMoveRunsToServing(t *testing.T) {
	f := newFixture(t, []record.UUID{nA, nB, nC, nD}, vol1)
	p := f.move(1, vol1, nC, nD)
	c, err := f.begin(p)
	if err != nil {
		t.Fatal(err)
	}
	f.crashAt = "P2.before-intent"
	if _, err := c.Run(f.ctx); !errors.Is(err, errCrash) {
		t.Fatalf("no crash at P2: %v", err)
	}
	if !f.nodes[nA].gate.Closed() {
		t.Fatal("A's grant gate open after I6")
	}
	if _, h := f.activated(); h != f.initial {
		t.Fatal("activation changed before I4")
	}
	f.serving(f.restart(p))
	succ, h := f.activated()
	if h == f.initial || !slices.Equal(replicasOf(succ, vol1), sorted(nA, nB, nD)) || !slices.Equal(succ.Admitted, sorted(nA, nB, nC, nD)) {
		t.Fatalf("successor R %v S %v", replicasOf(succ, vol1), succ.Admitted)
	}
	pred := f.auths[f.initial]
	if succ.Sequencer != pred.Sequencer || succ.OwnerPartner != pred.OwnerPartner || succ.Volumes[0].Epoch <= pred.Volumes[0].Epoch {
		t.Fatalf("pair or epoch: %+v", succ)
	}
	requireMoveInstalled(t, f, p, h)
}

// requireMoveInstalled checks the activation, A's gate, the installs and the
// completed step order of a finished move.
func requireMoveInstalled(t *testing.T, f *fixture, p Plan, h record.Hash) {
	t.Helper()
	act, err := f.ctl.GetActivation(f.ctx, vol1)
	if err != nil || act.Activation.Attempt != p.Attempt {
		t.Fatalf("activation: %v %+v", err, act.Activation)
	}
	if f.nodes[nA].gate.Closed() {
		t.Fatal("gate still closed after V1")
	}
	for _, n := range []record.UUID{nA, nB, nD} {
		if !slices.Contains(f.nodes[n].installed, h) {
			t.Fatalf("required node %x did not install the successor", n[:1])
		}
	}
	if !slices.Contains(f.nodes[nC].installed, h) {
		t.Fatal("reachable C of S' was not offered the installation")
	}
	var got []string
	for _, r := range f.logs[p.Attempt].Records() {
		if s, ok := transition.StepByCode(r.Step); ok && r.Type == transition.TypeComplete && (len(got) == 0 || got[len(got)-1] != s.ID) {
			got = append(got, s.ID)
		}
	}
	want := []string{"D1", "D2", "D5", "P1", "I6", "I7", "P2", "I8", "I1", "I2", "I3", "I4", "I5", "V1"}
	if !slices.Equal(got, want) {
		t.Fatalf("completed steps %v, want %v", got, want)
	}
}

// ADMIT extends S by D with every R unchanged and no catch-up step.
func TestAdmitRunsToServing(t *testing.T) {
	f := newFixture(t, []record.UUID{nA, nB, nC}, vol1)
	if _, err := f.begin(f.move(1, vol1, nC, nD)); reason(err) != ReasonTargetNotInS {
		t.Fatalf("move to a node outside S: %v", err)
	}
	c, err := f.begin(f.admit(2, nD))
	if err != nil {
		t.Fatal(err)
	}
	// A plan naming D while D's admission attempt is live is refused.
	if _, err := f.begin(f.move(3, vol1, nC, nD)); reason(err) != ReasonLive {
		t.Fatalf("move during the live admit attempt: %v", err)
	}
	f.serving(c)
	succ, _ := f.activated()
	if !slices.Equal(succ.Admitted, sorted(nA, nB, nC, nD)) || !slices.Equal(replicasOf(succ, vol1), sorted(nA, nB, nC)) {
		t.Fatalf("admit successor S %v R %v", succ.Admitted, replicasOf(succ, vol1))
	}
	if InR(succ, nD) || CheckPair(succ, nC, nD) == nil || CheckPair(succ, nB, nC) != nil {
		t.Fatal("D eligible after admission, or a pair of R refused")
	}
	// After admission the move is accepted and D becomes a replica.
	f.serving(mustBegin(t, f, f.move(4, vol1, nC, nD)))
	succ, _ = f.activated()
	if !InR(succ, nD) || InR(succ, nC) || CheckPair(succ, nC, nD) == nil {
		t.Fatalf("after the move: R %v", replicasOf(succ, vol1))
	}
}

// shape is an activated authority without the reservation's random
// configuration identities.
func shape(a record.NormalAuthority, _ record.Hash) string {
	out := fmt.Sprintf("S=%x A=%x B=%x", a.Admitted, a.Sequencer, a.OwnerPartner)
	for _, v := range a.Volumes {
		out += fmt.Sprintf(" %x@%d R=%x", v.Volume[:2], v.Epoch, v.Replicas)
	}
	return out
}

func mustBegin(t *testing.T, f *fixture, p Plan) *transition.Controller {
	t.Helper()
	c, err := f.begin(p)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// Every controller failpoint of every PLACEMENT step resumes to the same
// activated authority as the uncrashed run, with no repeated side effect.
func TestMoveCrashAtEveryFailpoint(t *testing.T) {
	ref := newFixture(t, []record.UUID{nA, nB, nC, nD}, vol1)
	ref.serving(mustBegin(t, ref, ref.move(1, vol1, nC, nD)))
	want := shape(ref.activated())
	for _, point := range transition.ControllerPointsFor(transition.TriggerPlacement) {
		t.Run(point, func(t *testing.T) {
			f := newFixture(t, []record.UUID{nA, nB, nC, nD}, vol1)
			p := f.move(1, vol1, nC, nD)
			c := mustBegin(t, f, p)
			f.crashAt = point
			if _, err := c.Run(f.ctx); !errors.Is(err, errCrash) {
				t.Fatalf("no crash: %v", err)
			}
			f.serving(f.restart(p))
			if got := shape(f.activated()); got != want {
				t.Fatalf("activated %s, want %s", got, want)
			}
		})
	}
}

// Before I6 a lost pair ends the attempt (the crash path has priority):
// nothing is activated and the gate was never closed.
func TestEndsBeforeI6WhenPairLost(t *testing.T) {
	f := newFixture(t, []record.UUID{nA, nB, nC, nD}, vol1)
	c := mustBegin(t, f, f.move(1, vol1, nC, nD))
	f.nodes[nD].notReady = true
	if s, err := c.Run(f.ctx); err != nil || s.Transition.Step != "P1" || s.WaitReason != ReasonCatchup {
		t.Fatalf("catch-up wait: %+v %v", s, err)
	}
	f.down[nB] = true
	if s, err := c.Run(f.ctx); err != nil || c.Result() != transition.Superseded {
		t.Fatalf("attempt not ended: %+v %v", s, err)
	}
	if _, h := f.activated(); h != f.initial || f.nodes[nA].gate.Closed() {
		t.Fatal("ended attempt left an activation or a closed gate")
	}
	// The ended attempt's reservation stays; a later attempt supersedes it.
	f.down[nB] = false
	f.nodes[nD].notReady = false
	f.serving(mustBegin(t, f, f.move(2, vol1, nC, nD)))
}

// After I6 the attempt is stuck when D is lost: a plain plan is refused, the
// re-install supersedes it, keeps R and S and reopens grants at its own V1.
func TestReinstallSupersedesStuckAttempt(t *testing.T) {
	f := newFixture(t, []record.UUID{nA, nB, nC, nD}, vol1)
	p := f.move(1, vol1, nC, nD)
	c := mustBegin(t, f, p)
	f.crashAt = "P2.before-intent"
	if _, err := c.Run(f.ctx); !errors.Is(err, errCrash) {
		t.Fatal(err)
	}
	f.down[nD] = true
	c = f.restart(p)
	if s, err := c.Run(f.ctx); err != nil || s.WaitReason != ReasonReadiness || !f.nodes[nA].gate.Closed() {
		t.Fatalf("stuck attempt: %+v %v", s, err)
	}
	if _, err := f.begin(f.move(2, vol1, nC, nD)); reason(err) != ReasonLive {
		t.Fatalf("second move during the stuck attempt: %v", err)
	}
	rc := mustBegin(t, f, f.reinstall(3, p.Attempt))
	f.serving(rc)
	succ, h := f.activated()
	if h == f.initial || !slices.Equal(replicasOf(succ, vol1), sorted(nA, nB, nC)) || f.nodes[nA].gate.Closed() {
		t.Fatalf("re-install: R %v gate closed %v", replicasOf(succ, vol1), f.nodes[nA].gate.Closed())
	}
	if slices.Contains(f.nodes[nD].installed, h) {
		t.Fatal("re-install addressed D")
	}
	// The superseded attempt never resumes.
	f.down[nD] = false
	if _, err := c.Run(f.ctx); err != nil || c.Result() != transition.Superseded {
		t.Fatalf("stuck attempt after the re-install: %v %v", c.Result(), err)
	}
	if _, got := f.activated(); got != h {
		t.Fatal("superseded attempt changed the activation")
	}
}

// Two plans for one closure from two controllers: exactly one reserves.
func TestTwoPlansOneReserves(t *testing.T) {
	f := newFixture(t, []record.UUID{nA, nB, nC, nD}, vol1, vol2)
	p1, p2 := f.move(1, vol1, nC, nD), f.move(2, vol2, nC, nD)
	c1 := mustBegin(t, f, p1)
	f.crashAt = "D5.before-intent"
	if _, err := c1.Run(f.ctx); !errors.Is(err, errCrash) {
		t.Fatal(err)
	}
	// A second controller node (its own record store) does not see c1.
	other := *f
	other.logs = map[record.UUID]*transition.Log{}
	var err error
	if other.disk, err = newDisk(); err != nil {
		t.Fatal(err)
	}
	if other.store, err = transition.NewStore(other.disk, uid(1)); err != nil {
		t.Fatal(err)
	}
	c2, err := other.begin(p2)
	if err != nil {
		t.Fatalf("second controller's local check: %v", err)
	}
	if _, err := c2.Run(f.ctx); err != nil || c2.Result() != transition.Superseded {
		t.Fatalf("second plan was not refused at D2: %v %v", c2.Result(), err)
	}
	if _, err := f.ctl.GetAttempt(f.ctx, p2.Attempt); !errors.Is(err, coord.ErrNotFound) {
		t.Fatalf("refused plan left a reservation: %v", err)
	}
	f.serving(f.restart(p1))
	succ, _ := f.activated()
	if !slices.Equal(replicasOf(succ, vol1), sorted(nA, nB, nD)) || !slices.Equal(replicasOf(succ, vol2), sorted(nA, nB, nC)) {
		t.Fatalf("R(V1) %v R(V2) %v", replicasOf(succ, vol1), replicasOf(succ, vol2))
	}
	// D is in R(V1) only: no pair, no handoff target, until the second move.
	if InR(succ, nD) || CheckPair(succ, nA, nD) == nil || CheckHandoff(succ, nD, nil) == nil {
		t.Fatal("D eligible while outside R(V2)")
	}
	if err := CheckHandoff(succ, nB, []Live{{Attempt: uid(9), Trigger: transition.TriggerPlacement}}); reason(err) != ReasonLive {
		t.Fatalf("handoff during a live placement attempt: %v", err)
	}
	f.serving(mustBegin(t, f, f.move(3, vol2, nC, nD)))
	succ, _ = f.activated()
	if !InR(succ, nD) || CheckPair(succ, nA, nD) != nil || CheckHandoff(succ, nD, nil) != nil || CheckPair(succ, nC, nD) == nil {
		t.Fatal("D not eligible after the second move, or C still is")
	}
	if got := RecoverySources(succ, vol1); !slices.Equal(got, sorted(nA, nB, nD)) {
		t.Fatalf("recovery sources %v", got)
	}
}

// A required node that does not answer I3 holds WAITING(install): no
// activation. Once it answers the attempt finishes.
func TestInstallWaitsForRequiredNode(t *testing.T) {
	f := newFixture(t, []record.UUID{nA, nB, nC, nD}, vol1)
	p := f.move(1, vol1, nC, nD)
	c := mustBegin(t, f, p)
	f.crashAt = "I3.before-intent"
	if _, err := c.Run(f.ctx); !errors.Is(err, errCrash) {
		t.Fatal(err)
	}
	f.down[nB] = true
	c = f.restart(p)
	if s, err := c.Run(f.ctx); err != nil || s.WaitReason != ReasonInstall || s.Transition.Step != "I3" {
		t.Fatalf("I3: %+v %v", s, err)
	}
	if _, h := f.activated(); h != f.initial {
		t.Fatal("activated without B's installation")
	}
	f.down[nB] = false
	f.serving(c)
}

// A lost I4 reply is reconciled by a linearizable read: one activation.
func TestActivationUnknownOutcome(t *testing.T) {
	f := newFixture(t, []record.UUID{nA, nB, nC, nD}, vol1)
	p := f.move(1, vol1, nC, nD)
	c := mustBegin(t, f, p)
	f.crashAt = "I4.before-intent"
	if _, err := c.Run(f.ctx); !errors.Is(err, errCrash) {
		t.Fatal(err)
	}
	c = f.restart(p)
	f.ctl.LoseNextCommitReply()
	f.serving(c)
	if act, err := f.ctl.GetActivation(f.ctx, vol1); err != nil || act.Activation.Attempt != p.Attempt {
		t.Fatalf("activation: %v", err)
	}
}

// A new D incarnation after P2 voids readiness: the attempt holds and never
// activates on the stale record.
func TestNewTargetIncarnationVoidsReadiness(t *testing.T) {
	f := newFixture(t, []record.UUID{nA, nB, nC, nD}, vol1)
	p := f.move(1, vol1, nC, nD)
	c := mustBegin(t, f, p)
	f.crashAt = "I8.before-intent"
	if _, err := c.Run(f.ctx); !errors.Is(err, errCrash) {
		t.Fatal(err)
	}
	f.nodes[nD].launch.Incarnation = uid(0x5f)
	c = f.restart(p)
	if s, err := c.Run(f.ctx); err != nil || s.WaitReason != ReasonVoided {
		t.Fatalf("voided readiness: %+v %v", s, err)
	}
	if _, h := f.activated(); h != f.initial {
		t.Fatal("activated on a voided readiness record")
	}
}

// The I3 participant side refuses a manifest whose graph does not verify.
func TestInstallRefusesBrokenGraph(t *testing.T) {
	f := newFixture(t, []record.UUID{nA, nB, nC, nD}, vol1)
	c := mustBegin(t, f, f.move(1, vol1, nC, nD))
	f.nodes[nD].badGraph = true
	if _, err := c.Run(f.ctx); err == nil {
		t.Fatal("I3 completed over a graph with a missing promise")
	}
	if _, h := f.activated(); h != f.initial || len(f.nodes[nD].installed) != 0 {
		t.Fatal("broken graph was installed or activated")
	}
}

func TestSuccessorMembership(t *testing.T) {
	f := newFixture(t, []record.UUID{nA, nB, nC, nD}, vol1, vol2)
	pred := f.auths[f.initial]
	res := []Reserved{{Volume: vol1, Epoch: 2, Configuration: uid(0x81)}, {Volume: vol2, Epoch: 2, Configuration: uid(0x82)}}
	s, err := Successor(pred, f.move(1, vol2, nC, nD), res)
	if err != nil || !slices.Equal(replicasOf(s, vol2), sorted(nA, nB, nD)) || !slices.Equal(replicasOf(s, vol1), sorted(nA, nB, nC)) || s.Volumes[0].Epoch != 2 {
		t.Fatalf("move successor: %v %+v", err, s.Volumes)
	}
	if _, err := Successor(pred, f.move(1, vol2, nC, nD), res[:1]); err == nil {
		t.Fatal("successor without every member's reserved history")
	}
	if _, err := Successor(pred, f.move(1, vol2, nC, nB), res); reason(err) != ReasonTargetInR {
		t.Fatalf("successor for a target already in R(V): %v", err)
	}
	if _, err := Successor(pred, f.move(1, vol2, nD, uid(0x99)), res); reason(err) != ReasonLeavingNotInR {
		t.Fatalf("successor for a leaving node outside R(V): %v", err)
	}
	r, err := Successor(pred, f.reinstall(1, uid(9)), res)
	if err != nil || !slices.Equal(r.Admitted, pred.Admitted) || !slices.Equal(replicasOf(r, vol1), replicasOf(pred, vol1)) || r.Volumes[1].Configuration != uid(0x82) {
		t.Fatalf("re-install successor: %v %+v", err, r)
	}
}

func TestGate(t *testing.T) {
	var g Gate
	if err := g.Open(uid(1)); err == nil {
		t.Fatal("open gate reopened")
	}
	if err := g.Quiesce(uid(1), 2); err != nil || !g.Closed() {
		t.Fatal(err)
	}
	if err := g.Quiesce(uid(1), 2); err != nil {
		t.Fatalf("resend refused: %v", err)
	}
	if err := g.Quiesce(uid(2), 2); !errors.Is(err, ErrSuperseded) {
		t.Fatalf("equal epoch adopted the gate: %v", err)
	}
	if err := g.Quiesce(uid(2), 3); err != nil {
		t.Fatalf("higher attempt did not adopt the gate: %v", err)
	}
	if err := g.Open(uid(1)); !errors.Is(err, ErrSuperseded) || !g.Closed() {
		t.Fatalf("superseded attempt reopened the gate: %v", err)
	}
	if err := g.Open(uid(2)); err != nil || g.Closed() {
		t.Fatalf("adopter's V1: %v", err)
	}
}

// supersedeByCrashPath reserves the activated closure for a SEQUENCER attempt
// that supersedes whatever reserves it and activates the same S and R at the
// new epochs: what a crash path does to a placement attempt.
func supersedeByCrashPath(t *testing.T, f *fixture, attempt record.UUID) {
	t.Helper()
	pred, ph := f.activated()
	reserveByCrashPath(t, f, attempt, pred, ph)
	activateByCrashPath(t, f, attempt, pred)
}

func reserveByCrashPath(t *testing.T, f *fixture, attempt record.UUID, pred record.NormalAuthority, ph record.Hash) {
	t.Helper()
	req := coord.ReserveRequest{Attempt: attempt, Controller: coord.Launch{Node: nB, Incarnation: uid(0x7f)}, Trigger: coord.TriggerSequencer,
		Predecessors: []string{hexHash(ph)}, PolicyRevision: f.policy}
	for _, v := range members(pred) {
		res, err := f.ctl.GetReservation(f.ctx, v)
		if err != nil {
			t.Fatal(err)
		}
		g, err := f.ctl.GetGrant(f.ctx, v)
		if err != nil && !errors.Is(err, coord.ErrNotFound) {
			t.Fatal(err)
		}
		req.Members = append(req.Members, coord.MemberRevision{Volume: v, Revision: g.Revision})
		req.Supersedes = sortedSet(append(req.Supersedes, res.Reservation.Attempt))
	}
	if _, err := f.ctl.Reserve(f.ctx, req); err != nil {
		t.Fatal(err)
	}
}

func activateByCrashPath(t *testing.T, f *fixture, attempt record.UUID, pred record.NormalAuthority) {
	t.Helper()
	rec, err := f.ctl.GetAttempt(f.ctx, attempt)
	if err != nil {
		t.Fatal(err)
	}
	var reserved []Reserved
	for _, m := range rec.Attempt.Reserved {
		reserved = append(reserved, Reserved{Volume: m.Volume, Epoch: m.History.Epoch, Configuration: m.History.Configuration})
	}
	succ, err := Successor(pred, Plan{Profile: record.PlacementReinstall}, reserved)
	if err != nil {
		t.Fatal(err)
	}
	h, err := record.NormalAuthorityHash(succ)
	if err != nil {
		t.Fatal(err)
	}
	f.auths[h] = succ
	act := coord.ActivateRequest{Attempt: attempt, Authority: hexHash(h), Manifest: hexHash(h),
		Sequencer: coord.Launch{Node: succ.Sequencer.Node, Incarnation: succ.Sequencer.Incarnation},
		Partner:   coord.Launch{Node: succ.OwnerPartner.Node, Incarnation: succ.OwnerPartner.Incarnation}}
	for _, v := range members(pred) {
		cur, err := f.ctl.GetActivation(f.ctx, v)
		if err != nil && !errors.Is(err, coord.ErrNotFound) {
			t.Fatal(err)
		}
		act.Activations = append(act.Activations, coord.MemberRevision{Volume: v, Revision: cur.Revision})
	}
	if _, err := f.ctl.Activate(f.ctx, act); err != nil {
		t.Fatal(err)
	}
}

// A crash path that supersedes the attempt after its I4 replaces the
// activation the completed I4 recorded. The resumed controller must end as
// superseded, not quarantine on the replaced evidence; without a superseding
// reservation a missing activation still fails the re-verification.
func TestSupersededAfterActivation(t *testing.T) {
	f := newFixture(t, []record.UUID{nA, nB, nC, nD}, vol1)
	p := f.move(1, vol1, nC, nD)
	c := mustBegin(t, f, p)
	f.crashAt = "I4.after-complete"
	if _, err := c.Run(f.ctx); !errors.Is(err, errCrash) {
		t.Fatal(err)
	}
	supersedeByCrashPath(t, f, uid(8))
	_, want := f.activated()
	c = f.restart(p)
	if s, err := c.Run(f.ctx); err != nil || c.Result() != transition.Superseded {
		t.Fatalf("resumed attempt: %v %+v %v", c.Result(), s, err)
	}
	if _, got := f.activated(); got != want || f.nodes[nA].served != nil {
		t.Fatal("the superseded attempt changed the activation or served")
	}
}
