package simtest

import (
	"errors"
	"fmt"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/checkpoint/closure"
	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/placement"
	"git.buetow.org/homelabfs/internal/recovery/transition"
	"git.buetow.org/homelabfs/internal/replication/authz"
)

// M01 and F05 (docs/spec/Simulation.md "Placement scenarios M01 and F05",
// EM21). The harness and its glue are described in
// placement_helpers_test.go and placement_catchup_test.go. Every run checks
// the common oracle at every controller failpoint (placementWorld.oracle)
// and the concurrent history at the end (clean).

// workload is one remote write from each origin and an owner read at A.
func (pw *placementWorld) workload(tag string) {
	for _, n := range []Node{NodeC, NodeD, NodeE} {
		pw.write(n)
	}
	pw.read(tag)
}

// during keeps all three origins writing while the attempt runs: after the
// reservation and after D's first receipt, so a suffix is owed above c0.
func (pw *placementWorld) during() {
	pw.hook = func(point string) {
		if point == "D2.after-complete" || point == "P1.after-complete" {
			pw.workload(point)
		}
	}
}

func reasonOf(err error) string {
	var r *placement.Refusal
	if errors.As(err, &r) {
		return r.Reason
	}
	return fmt.Sprint(err)
}

func (pw *placementWorld) ids(nodes ...Node) []record.UUID {
	var out []record.UUID
	for _, n := range nodes {
		out = append(out, pw.id(n))
	}
	return sortedIDs(out)
}

// requireR fails unless the activated authority has R(v) = nodes.
func (pw *placementWorld) requireR(v record.UUID, nodes ...Node) record.NormalAuthority {
	pw.t.Helper()
	a, _ := pw.activated()
	if got := placement.RecoverySources(a, v); !slices.Equal(got, pw.ids(nodes...)) {
		pw.t.Fatalf("R(%s) = %v, want %v", v, got, nodes)
	}
	return a
}

// requireNothing fails if a refused plan left a reservation or an install.
func (pw *placementWorld) requireNothing() {
	pw.t.Helper()
	if _, err := pw.ctl.GetReservation(pw.Ctx, pw.volume); !errors.Is(err, coord.ErrNotFound) {
		pw.t.Fatalf("refused plan reserved: %v", err)
	}
	for n := range nodeCount {
		if len(pw.locals[n].installed) != 0 {
			pw.t.Fatalf("refused plan installed at %s", n)
		}
	}
	if len(pw.logs) != 0 {
		pw.t.Fatal("refused plan created an attempt")
	}
}

// runTo runs the attempt until the controller crashes at point.
func (pw *placementWorld) runTo(c *transition.Controller, point string) {
	pw.t.Helper()
	pw.crashAt = point
	if s, err := c.Run(pw.Ctx); !errors.Is(err, errPlacementCrash) {
		pw.t.Fatalf("run to %s: %+v %v", point, s, err)
	}
}

// waitsFor runs the attempt and requires it to hold in WAITING(reason).
func (pw *placementWorld) waitsFor(c *transition.Controller, reason string) {
	pw.t.Helper()
	s, err := c.Run(pw.Ctx)
	if err != nil || s.WaitReason != reason {
		pw.t.Fatalf("want WAITING(%s): %+v %+v %v", reason, s, s.Transition, err)
	}
	pw.oracle("waiting")
}

// superseded resumes an attempt and requires it to end SUPERSEDED without
// changing the activation.
func (pw *placementWorld) superseded(c *transition.Controller) {
	pw.t.Helper()
	_, before := pw.activated()
	if s, err := c.Run(pw.Ctx); err != nil || c.Result() != transition.Superseded {
		pw.t.Fatalf("attempt did not end superseded: %v %+v %+v %v", c.Result(), s, s.Transition, err)
	}
	if _, after := pw.activated(); after != before {
		pw.t.Fatal("a superseded attempt changed the activation")
	}
}

// requirePendingRefused: a registry-pending D outside S is refused as an
// origin, as a catch-up target and as a pair member, and no plan names it.
func (pw *placementWorld) requirePendingRefused() {
	t := pw.t
	t.Helper()
	pred, _ := pw.activated()
	d := pw.id(NodeD)
	for _, p := range []placement.Plan{pw.move("pending-move", pw.volume, NodeC, NodeD), pw.admit("pending-admit", NodeD)} {
		if _, err := pw.begin(p); reasonOf(err) != placement.ReasonTargetPending {
			t.Fatalf("plan for pending D: %v", err)
		}
	}
	a, err := authz.New(pw.Launch(NodeA))
	if err != nil || a.Install(pred) != nil || a.Permitted(pw.Launch(NodeD)) != 0 {
		t.Fatalf("pending D holds rights %v under the predecessor (%v)", a.Permitted(pw.Launch(NodeD)), err)
	}
	if _, err := placement.StagingView(pred, pw.volume, d); err == nil {
		t.Fatal("catch-up view for a node outside S")
	}
	if placement.CheckPair(pred, pw.id(NodeA), d) == nil {
		t.Fatal("pair proposal with pending D")
	}
	pw.requireNothing()
}

// M01.1: D pending is refused everywhere; the admit profile installs
// S' = S + D; D then writes as an origin and stays outside R, the pair and
// the recovery sources.
func TestM01Admission(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, w *World) {
		pw := newPlacement(t, w, placementMode{pendingD: true})
		pw.write(NodeC)
		pw.write(NodeE)
		d := pw.id(NodeD)
		pw.requirePendingRefused()

		pw.setAdmission(NodeD, cluster.Admitted)
		if _, err := pw.begin(pw.move("early-move", pw.volume, NodeC, NodeD)); reasonOf(err) != placement.ReasonTargetNotInS {
			t.Fatalf("move before the admit profile: %v", err)
		}
		p := pw.admit("admit", NodeD)
		pw.serve(p, pw.mustBegin(p))
		succ := pw.requireR(pw.volume, NodeA, NodeB, NodeC)
		if !slices.Contains(succ.Admitted, d) || pw.locals[NodeA].auth.Permitted(pw.Launch(NodeD))&authz.Origin == 0 {
			t.Fatal("D is no origin after the admit profile")
		}
		if !pw.write(NodeD) || !pw.write(NodeC) {
			t.Fatal("remote write after admission did not commit")
		}
		if got := content(pw.read("after-admit"), pw.File()); got[1:3] != string([]byte{'a' + byte(pw.writes%26), 'A' + byte(NodeC)}) {
			t.Fatalf("read at A after admission: %q", got)
		}
		if placement.InR(succ, d) || placement.CheckPair(succ, pw.id(NodeA), d) == nil || placement.CheckHandoff(succ, d, nil) == nil {
			t.Fatal("admitted D is eligible as replica, pair member or handoff target")
		}
		if _, err := pw.begin(pw.admit("again", NodeD)); reasonOf(err) != placement.ReasonAdmitted {
			t.Fatalf("second admission: %v", err)
		}
		v, _ := pw.view(pw.Ctx)
		if err := placement.Check(pw.move("next", pw.volume, NodeC, NodeD), v); err != nil {
			t.Fatalf("move after admission refused: %v", err)
		}
		pw.clean()
	})
}

// M01.2: move C->D for V; catch-up from the pinned checkpoint plus the
// suffix while all three origins keep writing.
func TestM01Move(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, w *World) {
		pw := newPlacement(t, w, placementMode{})
		pw.workload("before")
		p := pw.move("m01", pw.volume, NodeC, NodeD)
		pw.during()
		pw.serve(p, pw.mustBegin(p))
		pw.hook = nil
		succ := pw.requireR(pw.volume, NodeA, NodeB, NodeD)
		cu := pw.catch
		if cu.delivered == 0 || pw.held != 0 {
			t.Fatalf("no suffix delivered above c0 (%d) or writes held (%d)", cu.delivered, pw.held)
		}
		// D's durable copy, reopened from disk alone, equals every holder's
		// stream through the boundary.
		cu.crash()
		if err := cu.open(pw.Ctx, placement.Catchup{Volume: pw.volume, Predecessor: p.Authority}); err != nil {
			t.Fatal(err)
		}
		if err := errors.Join(cu.copyEquals(pw.Ctx), cu.requireHeadCompared(pw.Ctx, p.Authority)); err != nil {
			t.Fatal(err)
		}
		// C left R: no replica role, no recovery source; its stream stays
		// bound in the pinned checkpoint; it still writes as an origin.
		c := pw.id(NodeC)
		if placement.InR(succ, c) || placement.CheckPair(succ, pw.id(NodeA), c) == nil {
			t.Fatal("C keeps a replica role after the move")
		}
		if !slices.ContainsFunc(cu.pin.m.Sources, func(sc record.SourceCut) bool { return sc.Stream == pw.Stream(NodeC) }) {
			t.Fatal("c0 does not bind C's origin stream")
		}
		if err := placement.CheckPair(succ, pw.id(NodeB), pw.id(NodeD)); err != nil {
			t.Fatalf("D is no pair candidate after the move: %v", err)
		}
		for _, n := range []Node{NodeC, NodeD, NodeE} {
			if !pw.write(n) {
				t.Fatalf("remote write from %s after the move did not commit", n)
			}
		}
		pw.read("after-move")
		if _, err := pw.begin(p); reasonOf(err) != placement.ReasonAuthority {
			t.Fatalf("old plan after the move: %v", err)
		}
		if err := cu.requireXFenced(pw.Ctx, pw.auths[p.Authority], succ, NodeC); err != nil {
			t.Fatal(err)
		}
		pw.clean()
	})
}

// M01.3: D crashes at every durable step of staging and install and
// restarts in a new incarnation; the sender crashes and resumes from the
// pin. No final chunk is fetched twice.
func TestM01CrashDuringCatchup(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, w *World) {
		pw := newPlacement(t, w, placementMode{})
		pw.workload("before")
		p := pw.move("m01", pw.volume, NodeC, NodeD)
		pw.during()
		cu := pw.catch
		cu.crashEvery = true
		c := pw.mustBegin(p)
		first := pw.Launch(NodeD)
		for range 64 {
			s, err := c.Run(pw.Ctx)
			if err != nil {
				t.Fatalf("run: %+v %v", s, err)
			}
			if s.State == "SERVING" {
				break
			}
			if s.WaitReason != placement.ReasonCatchup {
				t.Fatalf("holding in %+v %+v", s, s.Transition)
			}
			if cu.pin != nil {
				cu.holder.forbidden = pw.stagedChunks()
			}
			if cu.crashes == 3 { // the sender crashes too: its next launch resumes from the pin
				cu.senders = nil
			}
		}
		if cu.crashes < 4 || pw.Launch(NodeD) == first {
			t.Fatalf("D crashed %d times", cu.crashes)
		}
		a := pw.requireR(pw.volume, NodeA, NodeB, NodeD)
		if h := pw.hashOf(a); !slices.Contains(pw.locals[NodeD].installed, h) {
			t.Fatal("D's last incarnation did not install the successor")
		}
		if err := cu.copyEquals(pw.Ctx); err != nil {
			t.Fatal(err)
		}
		pw.clean()
	})
}

// stagedChunks lists the final baseline chunks in D's stage.
func (pw *placementWorld) stagedChunks() map[string]bool {
	cu := pw.catch
	out := map[string]bool{}
	dir := receiverStageDir(cu)
	for i := range 2 {
		if _, err := cu.disk.Stat(pw.Ctx, fmt.Sprintf("%s/baseline/%020d.chunk", dir, i)); err == nil {
			out[fmt.Sprintf("baseline/%d", i)] = true
		}
	}
	return out
}

// M01.3: A crashes during catch-up. The attempt ends before I6; the crash
// path selects A'/B' from {B, C} with R(V) unchanged; D is never named.
func TestM01SequencerCrashDuringCatchup(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, w *World) {
		pw := newPlacement(t, w, placementMode{})
		pw.workload("before")
		p := pw.move("m01", pw.volume, NodeC, NodeD)
		c := pw.mustBegin(p)
		pw.runTo(c, "P1.after-intent")
		pw.crashNode(NodeA)
		c = pw.restart(p)
		pw.superseded(c)
		pred, _ := pw.activated()
		if placement.CheckPair(pred, pw.id(NodeB), pw.id(NodeD)) == nil || placement.CheckPair(pred, pw.id(NodeC), pw.id(NodeD)) == nil {
			t.Fatal("the crash path may name D")
		}
		pw.crashPath("promotion", coord.TriggerSequencer, [2]Node{NodeB, NodeC}, NodeB, NodeC)
		pw.requireR(pw.volume, NodeA, NodeB, NodeC)
		if len(pw.locals[NodeD].installed) != 0 || pw.serving != nil {
			t.Fatal("the ended attempt installed or served")
		}
		pw.clean()
	})
}

// M01.3: D restarts between its receipt and readiness (re-verified from
// disk by the new incarnation), then after readiness: the readiness is void,
// the attempt holds, and a re-install supersedes it.
func TestM01TargetRestartVoidsReadiness(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, w *World) {
		pw := newPlacement(t, w, placementMode{})
		pw.workload("before")
		p := pw.move("m01", pw.volume, NodeC, NodeD)
		c := pw.mustBegin(p)
		pw.runTo(c, "P2.before-intent")
		pw.crashNode(NodeD)
		pw.restartNode(NodeD)
		c = pw.restart(p)
		pw.runTo(c, "P2.after-complete")
		ready := pw.Launch(NodeD)
		pw.crashNode(NodeD)
		pw.restartNode(NodeD)
		c = pw.restart(p)
		pw.waitsFor(c, placement.ReasonVoided)
		if !pw.gate.Closed() || pw.write(NodeC) || pw.Launch(NodeD) == ready {
			t.Fatal("grants reopened while the readiness is void")
		}
		pw.requireR(pw.volume, NodeA, NodeB, NodeC)
		rp := pw.reinstall("reinstall", p.Attempt)
		pw.serve(rp, pw.mustBegin(rp))
		pw.requireR(pw.volume, NodeA, NodeB, NodeC)
		pw.superseded(c)
		if !pw.write(NodeC) || !pw.write(NodeD) {
			t.Fatal("grants did not reopen at the re-install's V1")
		}
		pw.clean()
	})
}

// M01.3: D is lost for good after I6. A stays quiesced; a re-install with R
// and S unchanged supersedes the stuck attempt, addresses A and B only and
// reopens grants only at its own V1.
func TestM01TargetLostAfterQuiesce(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, w *World) {
		pw := newPlacement(t, w, placementMode{})
		pw.workload("before")
		p := pw.move("m01", pw.volume, NodeC, NodeD)
		c := pw.mustBegin(p)
		pw.runTo(c, "P2.before-intent")
		pw.crashNode(NodeD)
		c = pw.restart(p)
		pw.waitsFor(c, placement.ReasonReadiness)
		if !pw.gate.Closed() || pw.write(NodeC) {
			t.Fatal("A reopened grants with D lost")
		}
		pw.read("quiesced")
		if _, err := pw.begin(pw.move("second", pw.volume, NodeC, NodeE)); reasonOf(err) != placement.ReasonLive {
			t.Fatalf("second move during the stuck attempt: %v", err)
		}
		rp := pw.reinstall("reinstall", p.Attempt)
		rc := pw.mustBegin(rp)
		first := true
		pw.hook = func(point string) {
			if point == "V1.before-intent" && first {
				if first = false; !pw.gate.Closed() {
					pw.problem("grants reopened before the re-install's V1")
				}
			}
		}
		pw.serve(rp, rc)
		pw.hook = nil
		a := pw.requireR(pw.volume, NodeA, NodeB, NodeC)
		h := pw.hashOf(a)
		if slices.Contains(pw.locals[NodeD].installed, h) {
			t.Fatal("the re-install addressed D")
		}
		if !slices.Contains(pw.locals[NodeA].installed, h) || !slices.Contains(pw.locals[NodeB].installed, h) {
			t.Fatal("the re-install did not install at A and B")
		}
		pw.superseded(c)
		if !pw.write(NodeC) || !pw.write(NodeE) {
			t.Fatal("grants did not reopen at the re-install's V1")
		}
		pw.clean()
	})
}

// M01.3 and F05.2: A crashes after I8, or after I3 at some nodes, before I4.
// The activation is still the old one; the crash path supersedes the
// placement attempt with a higher promise and activates from the old R; the
// installed, never activated authority grants nothing.
func TestM01F05SequencerCrashBeforeActivation(t *testing.T) {
	t.Parallel()
	for _, point := range []string{"I8.after-complete", "I3.after-intent", "I3.after-complete", "I4.before-intent"} {
		t.Run(point, func(t *testing.T) {
			each(t, func(t *testing.T, w *World) {
				pw := newPlacement(t, w, placementMode{})
				pw.workload("before")
				p := pw.move("m01", pw.volume, NodeC, NodeD)
				c := pw.mustBegin(p)
				pw.runTo(c, point)
				pw.crashNode(NodeA)
				if _, h := pw.activated(); h != pw.initial {
					t.Fatal("activation changed before I4")
				}
				rec, err := pw.ctl.GetAttempt(pw.Ctx, p.Attempt)
				if err != nil {
					t.Fatal(err)
				}
				_, epoch := pw.crashPath("promotion", coord.TriggerSequencer, [2]Node{NodeB, NodeC}, NodeB, NodeC)
				if epoch <= rec.Attempt.Reserved[0].History.Epoch {
					t.Fatalf("crash path epoch %d not above the placement reservation", epoch)
				}
				a := pw.requireR(pw.volume, NodeA, NodeB, NodeC)
				if a.Sequencer != pw.Launch(NodeB) || a.OwnerPartner != pw.Launch(NodeC) || pw.serving != nil {
					t.Fatal("the crash path did not select from the old R")
				}
				for n := range nodeCount {
					for _, h := range pw.locals[n].installed {
						if h == pw.hashOf(a) {
							t.Fatalf("%s holds the crash path's authority through the placement install", n)
						}
					}
				}
				c = pw.restart(p)
				pw.superseded(c)
				// The placement promise can no longer be given: the floor is higher.
				pr := pw.promise(p.Authority, rec.Attempt.Reserved[0].History.Epoch, rec.Attempt.Reserved[0].History.CoordinatorTerm)
				if err := pw.locals[NodeB].Promise(pw.Ctx, pw.auths[p.Authority], pr); !errors.Is(err, placement.ErrSuperseded) {
					t.Fatalf("placement promise below the crash path's floor: %v", err)
				}
				pw.clean()
			})
		})
	}
}

// M01.3: a node of S' does not answer I3: WAITING(install), no activation.
func TestM01InstallWaits(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, w *World) {
		pw := newPlacement(t, w, placementMode{})
		pw.workload("before")
		p := pw.move("m01", pw.volume, NodeC, NodeD)
		c := pw.mustBegin(p)
		pw.runTo(c, "I3.before-intent")
		pw.cut[NodeB] = true
		c = pw.restart(p)
		pw.waitsFor(c, placement.ReasonInstall)
		if _, h := pw.activated(); h != pw.initial || pw.serving != nil || !pw.gate.Closed() {
			t.Fatal("activated or served without B's install")
		}
		pw.cut[NodeB] = false
		pw.serve(p, c)
		pw.requireR(pw.volume, NodeA, NodeB, NodeD)
		pw.clean()
	})
}

// M01.3: the I4 outcome is lost; a linearizable read decides and the
// activation is applied exactly once.
func TestM01ActivationOutcomeLost(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, w *World) {
		pw := newPlacement(t, w, placementMode{})
		pw.workload("before")
		p := pw.move("m01", pw.volume, NodeC, NodeD)
		pw.hook = func(point string) {
			if point == "I4.after-intent" {
				pw.ctl.LoseNextCommitReply()
			}
		}
		pw.serve(p, pw.mustBegin(p))
		pw.hook = nil
		pw.requireR(pw.volume, NodeA, NodeB, NodeD)
		if act, err := pw.ctl.GetActivation(pw.Ctx, pw.volume); err != nil || act.Activation.Attempt != p.Attempt {
			t.Fatalf("activation: %v", err)
		}
		pw.clean()
	})
}

// M01.3: A crashes after I4 and before V1. Crash recovery takes the new
// activation: A'/B' come from {B, D}; C is no candidate.
func TestM01SequencerCrashAfterActivation(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, w *World) {
		pw := newPlacement(t, w, placementMode{})
		pw.workload("before")
		p := pw.move("m01", pw.volume, NodeC, NodeD)
		c := pw.mustBegin(p)
		pw.runTo(c, "I4.after-complete")
		pw.crashNode(NodeA)
		succ := pw.requireR(pw.volume, NodeA, NodeB, NodeD)
		if placement.CheckPair(succ, pw.id(NodeB), pw.id(NodeC)) == nil || pw.serving != nil {
			t.Fatal("C is a pair candidate under the new activation")
		}
		pw.crashPath("promotion", coord.TriggerSequencer, [2]Node{NodeB, NodeD}, NodeB, NodeD)
		a := pw.requireR(pw.volume, NodeA, NodeB, NodeD)
		if a.Sequencer != pw.Launch(NodeB) || a.OwnerPartner != pw.Launch(NodeD) {
			t.Fatal("the crash path did not take the new activation")
		}
		c = pw.restart(p)
		pw.superseded(c)
		pw.clean()
	})
}

// shape is what every run of the same move must agree on.
func (pw *placementWorld) shape() string {
	a, _ := pw.activated()
	var epochs []uint64
	for _, v := range a.Volumes {
		epochs = append(epochs, v.Epoch)
	}
	n := 0
	for i := range nodeCount {
		if slices.Contains(pw.locals[i].installed, pw.hashOf(a)) {
			n |= 1 << i
		}
	}
	return fmt.Sprintf("S=%v R=%v pair=%s/%s epochs=%v installed=%b copy=%v", a.Admitted, a.Volumes[0].Replicas, a.Sequencer.Node, a.OwnerPartner.Node, epochs, n, pw.catch.copyEquals(pw.Ctx))
}

// M01.3: every controller failpoint of every step in the profile resumes to
// the same activated authority and installed bytes as an uncrashed run, and
// no participant applies a step twice.
func TestM01ControllerFailpoints(t *testing.T) {
	t.Parallel()
	run := func(seed uint64, point string) string {
		pw := newPlacement(t, New(t, seed), placementMode{})
		pw.workload("before")
		p := pw.move("m01", pw.volume, NodeC, NodeD)
		pw.crashAt = point
		pw.serve(p, pw.mustBegin(p))
		if pw.crashAt != "" {
			t.Fatalf("failpoint %s never reached", point)
		}
		for n := range nodeCount {
			for k, count := range pw.locals[n].effects {
				if count != 1 {
					t.Fatalf("%s: step %d applied %d times at %s", point, k.Code, count, n)
				}
			}
		}
		pw.clean()
		return pw.shape()
	}
	for _, seed := range seeds {
		want := run(seed, "")
		for i, point := range transition.ControllerPointsFor(transition.TriggerPlacement) {
			// Every point runs on one seed; the seeds rotate over the points.
			if seeds[i%len(seeds)] != seed {
				continue
			}
			if got := run(seed, point); got != want {
				t.Fatalf("seed %d, crash at %s:\n got %s\nwant %s", seed, point, got, want)
			}
		}
	}
}

// M01.4: a two-volume closure. Moving C->D for V only leaves D outside
// R(V2): D is refused as A', B' and handoff target. A second move for V2
// makes D eligible.
func TestM01TwoVolumeClosure(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, w *World) {
		pw := newPlacement(t, w, placementMode{twoVolumes: true})
		pw.workload("before")
		p := pw.move("v1", pw.volume, NodeC, NodeD)
		pw.during()
		pw.serve(p, pw.mustBegin(p))
		pw.hook = nil
		a := pw.requireR(pw.volume, NodeA, NodeB, NodeD)
		pw.requireR(pw.v2, NodeA, NodeB, NodeC)
		d := pw.id(NodeD)
		if placement.InR(a, d) || placement.CheckPair(a, pw.id(NodeA), d) == nil || placement.CheckPair(a, pw.id(NodeB), d) == nil {
			t.Fatal("D outside R(V2) is a pair candidate")
		}
		// F05.5: a handoff to D after the one-volume move is refused.
		if err := placement.CheckHandoff(a, d, nil); reasonOf(err) != placement.ReasonNotInR {
			t.Fatalf("handoff to D after the one-volume move: %v", err)
		}
		// The second member has no simulated streams: its catch-up is a
		// paper receipt (harness limit).
		pw.catch.paper = true
		p2 := pw.move("v2", pw.v2, NodeC, NodeD)
		pw.serve(p2, pw.mustBegin(p2))
		a = pw.requireR(pw.v2, NodeA, NodeB, NodeD)
		if !placement.InR(a, d) || placement.CheckPair(a, pw.id(NodeA), d) != nil || placement.CheckHandoff(a, d, nil) != nil {
			t.Fatal("D in R of every member is still refused")
		}
		pw.clean()
	})
}

// requirePlansRefused: every malformed or stale plan is refused with its
// reason and leaves no reservation, attempt or install.
func (pw *placementWorld) requirePlansRefused() {
	t := pw.t
	t.Helper()
	stale := pw.move("stale", pw.volume, NodeC, NodeD)
	stale.Authority[0] ^= 1
	registry := pw.move("registry", pw.volume, NodeC, NodeD)
	registry.RegistryRevision++
	grow := pw.move("grow", pw.volume, NodeC, NodeD)
	grow.Leaving = record.UUID{}
	for _, c := range []struct {
		p    placement.Plan
		want string
	}{
		{pw.move("x-a", pw.volume, NodeA, NodeD), placement.ReasonLeavingPair},
		{pw.move("x-b", pw.volume, NodeB, NodeD), placement.ReasonLeavingPair},
		{pw.move("x-b-to-c", pw.volume, NodeB, NodeC), placement.ReasonLeavingPair},
		{pw.move("x-not-in-r", pw.volume, NodeD, NodeC), placement.ReasonLeavingNotInR},
		{pw.move("d-in-r", pw.volume, NodeC, NodeB), placement.ReasonTargetInR},
		{grow, placement.ReasonShape},
		{stale, placement.ReasonAuthority},
		{registry, placement.ReasonRegistry},
	} {
		if _, err := pw.begin(c.p); reasonOf(err) != c.want {
			t.Fatalf("plan %s: %v, want %s", c.p.Attempt, err, c.want)
		}
	}
	swap := pw.move("target-in-r", pw.volume, NodeC, NodeD)
	swap.Target = pw.id(NodeC)
	swap.Leaving = pw.id(NodeC)
	if _, err := pw.begin(swap); reasonOf(err) != placement.ReasonTargetInR {
		t.Fatalf("D already in R(V): %v", err)
	}
	pw.setAdmission(NodeD, cluster.Pending)
	if _, err := pw.begin(pw.move("pending", pw.volume, NodeC, NodeD)); reasonOf(err) != placement.ReasonTargetPending {
		t.Fatalf("pending D: %v", err)
	}
	pw.setAdmission(NodeD, cluster.Admitted)
	pw.requireNothing()
}

// requireEmptyRefused: an empty D is no recovered replica, and a checkpoint
// that drops C's origin stream is refused.
func (pw *placementWorld) requireEmptyRefused() {
	t := pw.t
	t.Helper()
	// An empty D is no recovered replica: no receipt, no recovery source.
	cu := pw.catch
	cat := placement.Catchup{Volume: pw.volume, Predecessor: pw.initial}
	if err := cu.open(pw.Ctx, cat); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := placement.Collect(pw.Ctx, placement.ReceiverCopy{Receiver: cu.r}, cu.self, cat, record.Hash{1}, cu.streams()); ok || err != nil {
		t.Fatalf("receipt from an empty D: %v %v", ok, err)
	}
	if slices.Contains(placement.RecoverySources(pw.auths[pw.initial], pw.volume), pw.id(NodeD)) {
		t.Fatal("an empty D is a recovery source")
	}
	// A checkpoint that drops C's origin stream is refused: its slots'
	// choices are in no durable source (capture), or the required
	// stream is missing (verify, rule E6). C leaves R, so its stream is
	// required like any outside origin's.
	dropped, err := cu.capture(pw.Ctx, pw.id(NodeC))
	if err == nil {
		err = closure.Verify(dropped.m, closure.Inputs{Authority: cu.view, Required: []record.OriginStream{pw.Stream(NodeC), pw.Stream(NodeE)}})
	}
	if err == nil {
		t.Fatal("checkpoint without C's stream accepted")
	}
}

// requireLostCopyHolds: D's copy store is lost before readiness; P2 and I4
// are never reached and A stays quiesced under the old activation.
func (pw *placementWorld) requireLostCopyHolds() {
	t := pw.t
	t.Helper()
	cu := pw.catch
	// D's copy store is lost before readiness: P2 and I4 are never
	// reached, A stays quiesced under the old activation.
	p := pw.move("unsynced", pw.volume, NodeC, NodeD)
	c := pw.mustBegin(p)
	pw.runTo(c, "P2.before-intent")
	cu.lose()
	c = pw.restart(p)
	pw.waitsFor(c, placement.ReasonReadiness)
	pw.waitsFor(c, placement.ReasonReadiness)
	if _, h := pw.activated(); h != pw.initial || pw.serving != nil || len(pw.locals[NodeA].installed) != 0 {
		t.Fatal("activated or installed with D's copy lost")
	}
}

// M01.5: negatives, each with no reservation, allocation or install.
func TestM01Negatives(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, w *World) {
		pw := newPlacement(t, w, placementMode{})
		pw.workload("before")
		pw.requirePlansRefused()
		pw.requireEmptyRefused()
		pw.requireLostCopyHolds()
		pw.clean()
	})
}

// F05.1: placement versus partner replacement. B is lost during D's
// catch-up: the placement attempt ends before I6, the PARTNER attempt picks
// B' = C from the old R and never names D. Variant: B is lost after I6; the
// PARTNER attempt reserves above the placement reservation, adopts A's
// quiesce gate and reopens grants at its own V1. The old plan is then
// refused; a fresh plan is accepted.
func TestF05PartnerReplacement(t *testing.T) {
	t.Parallel()
	for _, after := range []bool{false, true} {
		t.Run(fmt.Sprintf("afterI6=%v", after), func(t *testing.T) {
			each(t, func(t *testing.T, w *World) { partnerReplacement(t, w, after) })
		})
	}
}

func partnerReplacement(t *testing.T, w *World, after bool) {
	pw := newPlacement(t, w, placementMode{})
	pw.workload("before")
	p := pw.move("m01", pw.volume, NodeC, NodeD)
	c := pw.mustBegin(p)
	point := "P1.after-intent"
	if after {
		point = "I6.after-complete"
	}
	pw.runTo(c, point)
	pw.crashNode(NodeB)
	c = pw.restart(p)
	if !after {
		pw.superseded(c)
		if pw.gate.Closed() {
			t.Fatal("A quiesced for an attempt that ended before I6")
		}
	} else if !pw.gate.Closed() {
		t.Fatal("A is not quiesced after I6")
	}
	partner, epoch := pw.crashPath("partner", coord.TriggerPartner, [2]Node{NodeA, NodeC}, NodeA, NodeC)
	if after {
		if err := pw.gate.Quiesce(partner, epoch); err != nil {
			t.Fatalf("PARTNER did not adopt the quiesce gate: %v", err)
		}
		pw.superseded(c)
		if err := pw.gate.Open(p.Attempt); err == nil || !pw.gate.Closed() {
			t.Fatal("the superseded placement attempt reopened grants")
		}
		if err := pw.gate.Open(partner); err != nil || pw.gate.Closed() {
			t.Fatalf("PARTNER's V1 did not reopen grants: %v", err)
		}
	}
	a := pw.requireR(pw.volume, NodeA, NodeB, NodeC)
	if a.OwnerPartner != pw.Launch(NodeC) || len(pw.locals[NodeD].installed) != 0 {
		t.Fatal("B' is not C, or D was named")
	}
	if _, err := pw.begin(p); reasonOf(err) != placement.ReasonAuthority {
		t.Fatalf("old plan after the partner replacement: %v", err)
	}
	pw.requireFreshPlan(pw.move("fresh", pw.volume, NodeB, NodeD))
	pw.clean()
}

// requireFreshPlan: a plan against the current activation is accepted and
// reserves the closure. No successor serves in this harness, so a catch-up
// under a later authority is a paper receipt and the run stops before I6.
func (pw *placementWorld) requireFreshPlan(p placement.Plan) {
	pw.t.Helper()
	pw.catch.paper = true
	pw.runTo(pw.mustBegin(p), "I6.before-intent")
	if rec, err := pw.ctl.GetReservation(pw.Ctx, pw.volume); err != nil || rec.Reservation.Attempt != p.Attempt {
		pw.t.Fatalf("fresh plan did not reserve: %v", err)
	}
}

// F05.3: two placement plans for the same closure (C->D for V and for V2):
// exactly one reserves; the other is refused, never merged.
func TestF05TwoPlans(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, w *World) {
		pw := newPlacement(t, w, placementMode{twoVolumes: true})
		pw.workload("before")
		p1, p2 := pw.move("v1", pw.volume, NodeC, NodeD), pw.move("v2", pw.v2, NodeC, NodeD)
		c1 := pw.mustBegin(p1)
		if _, err := pw.begin(p2); reasonOf(err) != placement.ReasonLive {
			t.Fatalf("second plan while the first is live: %v", err)
		}
		// Two operators on two controllers race on the reservation itself.
		pw.runTo(c1, "D2.before-intent")
		other := pw.config(p2)
		other.Controller.Incarnation = pw.uuid("other-controller")
		store2, err := transition.NewStore(pw.disk("other-controller"), pw.Authority.Cluster)
		if err != nil {
			t.Fatal(err)
		}
		log2, err := store2.Create(pw.Ctx, p2.Attempt, other.Controller, transition.AttemptHeader{Trigger: p2.Trigger(), Members: []record.UUID{pw.auths[pw.initial].Volumes[0].Volume, pw.auths[pw.initial].Volumes[1].Volume}, Predecessors: []record.Hash{p2.Authority}})
		if err != nil {
			t.Fatal(err)
		}
		c2 := pw.controller(other, log2)
		pw.runTo(c2, "D5.before-intent") // the second operator reserves first
		c1 = pw.restart(p1)
		pw.superseded(c1)
		for _, v := range []record.UUID{pw.volume, pw.v2} {
			if rec, err := pw.ctl.GetReservation(pw.Ctx, v); err != nil || rec.Reservation.Attempt != p2.Attempt {
				t.Fatalf("member %s not reserved by the winner: %v", v, err)
			}
		}
		pw.catch.paper = true
		if s, err := c2.Run(pw.Ctx); err != nil || s.State != "SERVING" {
			t.Fatalf("winner: %+v %v", s, err)
		}
		pw.requireR(pw.volume, NodeA, NodeB, NodeC)
		pw.requireR(pw.v2, NodeA, NodeB, NodeD)
		pw.clean()
	})
}

// F05.4: a plan naming D while D's admission attempt is live is refused;
// after admission it is accepted.
func TestF05AdmissionVersusPlacement(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, w *World) {
		pw := newPlacement(t, w, placementMode{pendingD: true})
		pw.write(NodeC)
		pw.write(NodeE)
		pw.read("before")
		pw.setAdmission(NodeD, cluster.Admitted)
		ap := pw.admit("admit", NodeD)
		ac := pw.mustBegin(ap)
		pw.runTo(ac, "I6.before-intent")
		if _, err := pw.begin(pw.move("early", pw.volume, NodeC, NodeD)); reasonOf(err) != placement.ReasonLive {
			t.Fatalf("move while the admission is live: %v", err)
		}
		ac = pw.restart(ap)
		pw.serve(ap, ac)
		pw.requireFreshPlan(pw.move("after", pw.volume, NodeC, NodeD))
		pw.clean()
	})
}

// F05.5: a kz3 handoff request during the move is refused while the
// placement attempt is live. (The handoff to D after a one-volume move is
// in TestM01TwoVolumeClosure.)
func TestF05WorkloadRelocation(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, w *World) {
		pw := newPlacement(t, w, placementMode{})
		pw.workload("before")
		a, _ := pw.activated()
		v, _ := pw.view(pw.Ctx)
		if err := placement.CheckHandoff(a, pw.id(NodeB), v.Live); err != nil {
			t.Fatalf("handoff to B without a live attempt: %v", err)
		}
		p := pw.move("m01", pw.volume, NodeC, NodeD)
		c := pw.mustBegin(p)
		for _, point := range []string{"P1.before-intent", "I6.after-complete", "I4.before-intent"} {
			pw.runTo(c, point)
			v, _ = pw.view(pw.Ctx)
			if err := placement.CheckHandoff(a, pw.id(NodeB), v.Live); reasonOf(err) != placement.ReasonLive {
				t.Fatalf("handoff at %s: %v", point, err)
			}
			c = pw.restart(p)
		}
		pw.serve(p, c)
		a, _ = pw.activated()
		v, _ = pw.view(pw.Ctx)
		if err := placement.CheckHandoff(a, pw.id(NodeD), v.Live); err != nil {
			t.Fatalf("handoff to D in R after SERVING: %v", err)
		}
		if err := placement.CheckHandoff(a, pw.id(NodeC), v.Live); reasonOf(err) != placement.ReasonNotInR {
			t.Fatalf("handoff to C outside R: %v", err)
		}
		pw.clean()
	})
}

// F05.6: A and B unreachable, C and D reachable: no pair forms from {C, D}
// and the closure waits, before and after D is in R(V).
func TestF05NoArbitraryPair(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, w *World) {
		pw := newPlacement(t, w, placementMode{})
		pw.workload("before")
		// An otherwise valid plan (X in R, D outside R, admitted, alive) is
		// refused for the pair alone when A and B are unreachable.
		isolated := func(at string, leaving, target Node) {
			a, _ := pw.activated()
			valid := pw.move("valid-"+at, pw.volume, leaving, target)
			if v, err := pw.view(pw.Ctx); err != nil || placement.Check(valid, v) != nil {
				t.Fatalf("%s: the plan is not valid with the pair reachable: %v %v", at, err, placement.Check(valid, v))
			}
			pw.cut[NodeA], pw.cut[NodeB] = true, true
			if err := placement.CheckPair(a, pw.id(leaving), pw.id(target)); reasonOf(err) != placement.ReasonNotInR {
				t.Fatalf("%s: pair {%s, %s}: %v", at, leaving, target, err)
			}
			if _, err := pw.begin(pw.move("isolated-"+at, pw.volume, leaving, target)); reasonOf(err) != placement.ReasonPair {
				t.Fatalf("%s: valid plan without a reachable pair: %v", at, err)
			}
			pw.cut[NodeA], pw.cut[NodeB] = false, false
		}
		isolated("before", NodeC, NodeD)
		p := pw.move("m01", pw.volume, NodeC, NodeD)
		c := pw.mustBegin(p)
		// Mid-move: the attempt waits, nothing is activated by C and D.
		pw.runTo(c, "I8.before-intent")
		pw.cut[NodeA], pw.cut[NodeB] = true, true
		c = pw.restart(p)
		pw.waitsFor(c, placement.ReasonPromise)
		if _, h := pw.activated(); h != pw.initial {
			t.Fatal("activated without A and B")
		}
		pw.cut[NodeA], pw.cut[NodeB] = false, false
		pw.serve(p, c)
		pw.requireR(pw.volume, NodeA, NodeB, NodeD)
		isolated("after", NodeD, NodeC)
		pw.clean()
	})
}
