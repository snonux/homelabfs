package exit

import (
	"errors"
	"reflect"
	"slices"
	"testing"

	em "git.buetow.org/homelabfs/internal/journal/emergency"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// Sim E03, exit half (Emergency.md "Planned validation", E03 row;
// Emergency-format.md "One final receipt, receipt for wrong B/incarnation,
// partial MODE_INSTALL/EXIT_COMMITTED: keep gates closed; no fallback to E
// protection after NORMAL_REQUIRED"). The world is one 2.1 registry at
// EMERGENCY_ACTIVE with the recovery-only peer B admitted; the exit pair is
// the designated launch A and B.

func TestE03ExitCompletesAndOpensGatesLast(t *testing.T) {
	w := newWorld(t)
	c := w.controller()
	_, before := w.current()
	w.start(c)
	if err := c.Run(t.Context()); err != nil {
		t.Fatalf("run: %v", err)
	}
	cur, _ := w.current()
	if cur.Phase != em.PhaseExitCommitted || cur.Exit == nil || cur.Transition != id(0x05) {
		t.Fatalf("exit ended at phase %d transition %x", cur.Phase, cur.Transition[:1])
	}
	if got := cur.Revision; got != w.revisionOf(before)+4 {
		t.Fatalf("exit took %d records, want 4 (EXIT_INTENT, PAIR_DURABLE, NORMAL_REQUIRED, EXIT_COMMITTED)", got-w.revisionOf(before))
	}
	if !w.intent.reserved[id(0x05)] || !w.intent.frozen[id(0x05)] {
		t.Fatal("exit committed without reservation and freeze")
	}
	if !w.participant(nodeA).Serving() || !w.participant(nodeB).Serving() || w.oracle.readyCount() != 2 {
		t.Fatal("gates not released at both pair nodes")
	}
	w.oracle.check(t)
	w.checkCommitted(cur)
	for _, node := range []byte{nodeA, nodeB} {
		wantErr(t, w.participant(node).Protect(t.Context()), ErrNormalRequired)
	}
	// A finished attempt is finished: Run again only re-confirms release.
	if err := c.Run(t.Context()); err != nil {
		t.Fatalf("rerun: %v", err)
	}
	if again, _ := w.current(); again.Revision != cur.Revision {
		t.Fatal("rerun published a record")
	}
}

func (w *world) revisionOf(ref em.ObjectRef) uint64 {
	w.t.Helper()
	b, err := w.host.ReadObject(w.t.Context(), ref)
	if err != nil {
		w.t.Fatal(err)
	}
	c, err := em.DecodeControlObject(b, em.Minor21)
	if err != nil {
		w.t.Fatal(err)
	}
	return c.Revision
}

// checkCommitted verifies the published exit graph: ExitCommitted with the
// MODE_INSTALL vector and both receipts, ExitPrepare with the D7 successor
// and exclusion set, and the rebuilt lineage's activation.
func (w *world) checkCommitted(cur em.Control) {
	t := w.t
	t.Helper()
	ecb, err := w.host.ReadObject(t.Context(), *cur.Exit)
	if err != nil {
		t.Fatal(err)
	}
	ec, err := em.DecodeExitCommittedObject(ecb, em.Minor21)
	if err != nil {
		t.Fatal(err)
	}
	if len(ec.Receipts) != 2 || ec.Receipts[0].Node != launchA || ec.Receipts[1].Node != launchB ||
		!reflect.DeepEqual(ec.NormalRequired, cur.NormalRequired) || ec.PredecessorControl != w.activeRef {
		t.Fatalf("exit committed object: %+v", ec)
	}
	prep := w.checkPrepare(cur)
	a := w.successor()
	if a.Sequencer != rlaunch(launchA) || a.OwnerPartner != rlaunch(launchB) || a.RecoveryGeneration != rid(0x23) ||
		a.Registry != rid(0x0d) || !slices.Equal(a.Admitted, uuids(origins())) || !slices.Equal(a.Volumes[0].Replicas, uuids(members())) ||
		a.Volumes[0].Generation != rid(0x23) || a.Volumes[0].Epoch != 9 || a.Volumes[0].Configuration == rid(0x34) ||
		a.ManifestSHA256 != record.Hash(hash(0xcc)) {
		t.Fatalf("successor authority violates D7: %+v", a)
	}
	h, _ := record.NormalAuthorityHash(a)
	if prep.Successors[0].Normal3.SHA256 != h {
		t.Fatal("ExitPrepare does not name the installed successor")
	}
	act, err := w.lineage.Controller().GetActivation(t.Context(), fid(0x11))
	if err != nil || act.Activation.Sequencer.Node != fid(nodeA) || act.Activation.Partner.Node != fid(nodeB) {
		t.Fatalf("rebuilt lineage activation: %+v %v", act, err)
	}
	for _, node := range []byte{nodeA, nodeB} {
		if role := w.authz[id(node)].Permitted(rlaunch(map[byte]em.NodeLaunch{nodeA: launchA, nodeB: launchB}[node])); role == 0 {
			t.Fatalf("successor authority not installed at %x", node)
		}
	}
}

// checkPrepare returns the cited ExitPrepare after checking its exclusion
// set (S minus the pair) and rebuilt coordination lineage.
func (w *world) checkPrepare(cur em.Control) em.ExitPrepare {
	t := w.t
	t.Helper()
	var prep em.ExitPrepare
	for _, r := range cur.Evidence {
		if r.Kind == em.KindExitPrepare {
			b, err := w.host.ReadObject(t.Context(), r)
			if err != nil {
				t.Fatal(err)
			}
			if prep, err = em.DecodeExitPrepareObject(b, em.Minor21); err != nil {
				t.Fatal(err)
			}
		}
	}
	if !reflect.DeepEqual(prep.Barred, []em.UUID{id(nodeC), id(nodeW)}) || prep.Coordination.Lineage != id(0x0d) ||
		!reflect.DeepEqual(prep.Coordination.Predecessors, []em.UUID{id(0x0c)}) {
		t.Fatalf("exit prepare: barred %x lineage %x", prep.Barred, prep.Coordination.Lineage[:1])
	}
	return prep
}

// successor returns the stored successor authority of closure 99.
func (w *world) successor() record.NormalAuthority {
	w.t.Helper()
	auths, err := stored[[][]byte](w.t.Context(), w.steps, id(0x05), "authorities")
	if err != nil || len(auths) != 1 {
		w.t.Fatalf("authorities: %d %v", len(auths), err)
	}
	a, err := record.DecodeNormalAuthority(auths[0])
	if err != nil {
		w.t.Fatal(err)
	}
	return a
}

// TestE03ExitCrashAtEveryStep crashes the controller host at every crash
// point of the exit (before every external call, after it as a lost reply,
// and before every registry CAS), restarts the controller (and, every other
// time, the registry host) and resumes. Every run resumes the same attempt
// to the same four records, and no ServingReady precedes both nodes'
// durable EXIT_COMMITTED.
func TestE03ExitCrashAtEveryStep(t *testing.T) {
	base := newWorld(t)
	base.start(base.controller())
	if err := base.controller().Run(t.Context()); err != nil {
		t.Fatal(err)
	}
	points := base.crash.count()
	final, _ := base.current()
	if points < 20 {
		t.Fatalf("only %d crash points", points)
	}
	lostCAS := 0
	for _, lose := range []bool{false, true} {
		for k := 1; k <= points; k++ {
			if crashAndResume(t, k, lose, final.Revision) && lose {
				lostCAS++
			}
		}
	}
	// Start and the four phase CASes each lose one publish.
	if lostCAS != 4 {
		t.Fatalf("%d lost CAS publishes exercised, want 4", lostCAS)
	}
}

// crashAndResume crashes the k-th point of a fresh world, restarts and
// resumes, and checks the outcome. It reports whether the point was hit in
// its mode (lose: only CAS points count).
func crashAndResume(t *testing.T, k int, lose bool, revision uint64) bool {
	t.Helper()
	w := newWorld(t)
	w.crash.target, w.crash.loseCAS = k, lose
	c := w.controller()
	req := w.exitRequest()
	err := c.Start(t.Context(), req)
	if err == nil {
		err = c.Run(t.Context())
	}
	if lose && !w.crash.hitCAS {
		return false
	}
	if err == nil || (!lose && !errors.Is(err, errCrash)) {
		t.Fatalf("crash point %d (lose %v): %v", k, lose, err)
	}
	w.host.FailPointerAfter("", 0)
	// Read without reconciling: the resumed controller completes an
	// interrupted publish itself.
	if cur, _, err := w.reg.Current(); err != nil || cur.Phase != em.PhaseExitCommitted {
		w.gatesClosed()
	}
	if k%2 == 0 {
		w.reopenRegistry()
	}
	c = w.controller()
	// The operator retries the identical request: it starts the attempt if
	// the crash came first, and is a no-op otherwise.
	if err := c.Start(t.Context(), req); err != nil {
		t.Fatalf("crash point %d: restart: %v", k, err)
	}
	if err := c.Run(t.Context()); err != nil {
		t.Fatalf("crash point %d (lose %v): resume: %v", k, lose, err)
	}
	cur, _ := w.current()
	if cur.Phase != em.PhaseExitCommitted || cur.Revision != revision || cur.Transition != id(0x05) {
		t.Fatalf("crash point %d (lose %v): ended at phase %d revision %d", k, lose, cur.Phase, cur.Revision)
	}
	w.oracle.check(t)
	if !w.participant(nodeA).Serving() || !w.participant(nodeB).Serving() {
		t.Fatalf("crash point %d: gates not released after resume", k)
	}
	return true
}

// TestE03OneReceiptOnly: with B unreachable only A's receipt exists; the
// exit stays at EXIT_INTENT with gates closed, then resumes the same
// attempt when B answers.
func TestE03OneReceiptOnly(t *testing.T) {
	w := newWorld(t)
	c := w.controller()
	w.start(c)
	w.net.down[id(nodeB)] = true
	for range 3 {
		if err := c.Run(t.Context()); err == nil {
			t.Fatal("exit passed with one receipt")
		}
		if w.phase() != em.PhaseExitIntent {
			t.Fatalf("phase %d with one receipt", w.phase())
		}
		w.gatesClosed()
	}
	if _, err := w.steps.Get(t.Context(), id(0x05), closureName("hold/"+hexNode(nodeA), closureKey())); err != nil {
		t.Fatal("A's receipt not kept for the resumed attempt")
	}
	w.net.down[id(nodeB)] = false
	if err := c.Run(t.Context()); err != nil {
		t.Fatalf("resume: %v", err)
	}
	w.oracle.check(t)
}

func hexNode(b byte) string {
	n := id(b)
	const digits = "0123456789abcdef"
	out := make([]byte, 0, 32)
	for _, x := range n {
		out = append(out, digits[x>>4], digits[x&15])
	}
	return string(out)
}

// TestE03WrongBIncarnation: a receipt naming another incarnation of B, and
// B restarted in a new launch, both keep the exit gated at EXIT_INTENT.
func TestE03WrongBIncarnation(t *testing.T) {
	t.Run("receipt of another incarnation", func(t *testing.T) {
		w := newWorld(t)
		c := w.controller()
		w.start(c)
		w.net.mutate[id(nodeB)] = func(rc *em.PairReceipt) { rc.Node.Incarnation = id(0x5a) }
		wantErr(t, c.Run(t.Context()), ErrReceipt)
		if w.phase() != em.PhaseExitIntent {
			t.Fatalf("phase %d", w.phase())
		}
		if _, err := w.steps.Get(t.Context(), id(0x05), closureName("hold/"+hexNode(nodeB), closureKey())); !errors.Is(err, ErrNoRecord) {
			t.Fatal("refused receipt was stored")
		}
		w.gatesClosed()
	})
	t.Run("B restarted in a new launch", func(t *testing.T) {
		w := newWorld(t)
		c := w.controller()
		w.start(c)
		w.startNode(launch(nodeB, 0x5a, 0x5b))
		wantErr(t, c.Run(t.Context()), ErrIncarnation)
		if w.phase() != em.PhaseExitIntent {
			t.Fatalf("phase %d", w.phase())
		}
		w.gatesClosed()
	})
}

// TestE03PartialModeInstall: A installed MODE_INSTALL (NORMAL_REQUIRED) but
// B did not. The exit stays at PAIR_DURABLE, A refuses local-only
// completion and gate release, and nothing falls back to emergency.
func TestE03PartialModeInstall(t *testing.T) {
	w := newWorld(t)
	c := w.controller()
	w.start(c)
	var a *InstallAnswer
	w.net.instMu[id(nodeA)] = func(ans *InstallAnswer) {
		a = ans
		w.net.down[id(nodeB)] = true
	}
	if err := c.Run(t.Context()); err == nil {
		t.Fatal("exit passed with a partial MODE_INSTALL")
	}
	if a == nil || w.phase() != em.PhasePairDurable {
		t.Fatalf("phase %d, A answered %v", w.phase(), a != nil)
	}
	wantErr(t, w.participant(nodeA).Protect(t.Context()), ErrNormalRequired)
	if err := w.participant(nodeB).Protect(t.Context()); err != nil {
		t.Fatalf("B persisted NORMAL_REQUIRED without installing: %v", err)
	}
	wantErr(t, w.participant(nodeA).Release(t.Context(), launchA, id(0x05)), ErrGated)
	// A restart of A keeps NORMAL_REQUIRED and the closed gates.
	w.startNode(launchA)
	wantErr(t, w.participant(nodeA).Protect(t.Context()), ErrNormalRequired)
	w.gatesClosed()
	if err := c.Run(t.Context()); err == nil || w.phase() != em.PhasePairDurable {
		t.Fatalf("exit moved with B down: %v phase %d", err, w.phase())
	}
	w.net.instMu[id(nodeA)] = nil
	w.net.down[id(nodeB)] = false
	if err := c.Run(t.Context()); err != nil {
		t.Fatalf("resume: %v", err)
	}
	w.oracle.check(t)
}

// TestE03BModeInstallMustBeACopy: B answering another MODE_INSTALL vector,
// or one install receipt short, keeps the exit at PAIR_DURABLE.
func TestE03BModeInstallMustBeACopy(t *testing.T) {
	for name, tc := range map[string]struct {
		mut  func(*InstallAnswer)
		want error
	}{
		"other vector":    {func(a *InstallAnswer) { a.ModeInstall[0].Frame.SHA256 = hash(0x01) }, ErrInstall},
		"no receipt":      {func(a *InstallAnswer) { a.Receipts = nil }, ErrReceipt},
		"receipt omits":   {func(a *InstallAnswer) { a.Receipts[0].Records = nil }, ErrReceipt},
		"wrong incarnate": {func(a *InstallAnswer) { a.Receipts[0].Node.Incarnation = id(0x5a) }, ErrReceipt},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			c := w.controller()
			w.start(c)
			w.net.instMu[id(nodeB)] = tc.mut
			wantErr(t, c.Run(t.Context()), tc.want)
			if w.phase() != em.PhasePairDurable {
				t.Fatalf("phase %d", w.phase())
			}
			w.gatesClosed()
		})
	}
}

// TestE03GatesWaitForActivationRevalidation: after EXIT_COMMITTED the
// rebuilt lineage must still show the activation; without quorum no gate
// opens, and the release resumes once quorum returns.
func TestE03GatesWaitForActivationRevalidation(t *testing.T) {
	w := newWorld(t)
	c := w.controller()
	w.start(c)
	w.net.failCommit = true // stop before the first Commit
	if err := c.Run(t.Context()); err == nil || w.phase() != em.PhaseExitCommitted {
		t.Fatalf("phase %d err %v", w.phase(), err)
	}
	w.gatesClosed()
	w.net.failCommit = false
	w.lineage.Memory().SetQuorum(false)
	wantErr(t, c.Run(t.Context()), ErrGated)
	w.gatesClosed()
	w.lineage.Memory().SetQuorum(true)
	if err := c.Run(t.Context()); err != nil {
		t.Fatalf("resume: %v", err)
	}
	w.oracle.check(t)
}

// TestE03StartRefusals: refused exit requests write nothing.
// startRefusals are exit requests Start must refuse with ErrPlan.
func startRefusals() map[string]func(*world) Request {
	return map[string]func(*world) Request{
		"activate action": func(w *world) Request {
			pb, ab := w.plan(planSpec{transition: 0x05, action: em.ActionActivate, generation: 0x24, proposed: []em.NodeLaunch{launchA},
				mut: func(p *em.Plan) { p.Observed.Mode = em.PolicyModeNormal }})
			return Request{Plan: pb, Approval: ab}
		},
		"peer without grant": func(w *world) Request {
			peer := launch(nodeC, 0x68, 0x69)
			pb, ab := w.plan(planSpec{transition: 0x05, action: em.ActionExit, peer: &peer, proposed: []em.NodeLaunch{launchA, peer}})
			return Request{Plan: pb, Approval: ab}
		},
		"stale peer incarnation": func(w *world) Request {
			peer := launch(nodeB, 0x5a, 0x5b)
			pb, ab := w.plan(planSpec{transition: 0x05, action: em.ActionExit, peer: &peer, proposed: []em.NodeLaunch{launchA, peer}})
			return Request{Plan: pb, Approval: ab}
		},
		"successor descriptors": func(w *world) Request {
			return w.exitRequest(func(p *em.Plan) {
				p.Successors = []em.SuccessorDescriptor{{Tag: em.AuthorityNormal3, VolumeID: volume,
					Normal3: em.NormalObjectRef{Kind: em.NormalObjectAuthority, Length: 404, SHA256: hash(0xa8)}}}
			})
		},
		"other generation": func(w *world) Request {
			return w.exitRequest(func(p *em.Plan) { p.Generation = id(0x24) })
		},
		"expired approval": func(w *world) Request {
			w.now = em.Time{Seconds: 1700000600}
			return w.exitRequest()
		},
		"approval of another plan": func(w *world) Request {
			r := w.exitRequest()
			other := w.exitRequest(func(p *em.Plan) { p.PolicySHA256 = hash(0xb4) })
			r.Approval = other.Approval
			return r
		},
	}
}

func TestE03StartRefusals(t *testing.T) {
	cases := startRefusals()
	for name, req := range cases {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			_, before := w.current()
			hostLen := w.host.Len()
			wantErr(t, w.controller().Start(t.Context(), req(w)), ErrPlan)
			if _, after := w.current(); after != before || w.host.Len() != hostLen {
				t.Fatal("refused start changed the registry")
			}
		})
	}
	t.Run("conflict and identical retry", func(t *testing.T) {
		w := newWorld(t)
		c := w.controller()
		r := w.exitRequest()
		if err := c.Start(t.Context(), r); err != nil {
			t.Fatal(err)
		}
		if err := c.Start(t.Context(), r); err != nil {
			t.Fatalf("identical retry: %v", err)
		}
		other := w.exitRequest(func(p *em.Plan) { p.Transition = id(0x06) })
		wantErr(t, c.Start(t.Context(), other), ErrConflict)
	})
}

// TestE03ParticipantRefusals: a node never opens its gate, or records an
// EXIT_COMMITTED, that does not carry its own NORMAL_REQUIRED.
func TestE03ParticipantRefusals(t *testing.T) {
	w := newWorld(t)
	c := w.controller()
	w.start(c)
	w.net.down[id(nodeA)] = true
	_ = c.Run(t.Context()) // stops at A's first Hold
	w.net.down[id(nodeA)] = false
	p := w.participant(nodeA)
	wantErr(t, p.Release(t.Context(), launchA, id(0x05)), ErrGated)
	wantErr(t, p.Release(t.Context(), launchB, id(0x05)), ErrIncarnation)
	_, ref := w.current()
	ctl, err := w.host.ReadObject(t.Context(), ref)
	if err != nil {
		t.Fatal(err)
	}
	wantErr(t, p.Commit(t.Context(), CommitRequest{Exit: id(0x05), To: launchA, Control: ctl, Committed: ctl}), ErrGated)
	if err := c.Run(t.Context()); err != nil {
		t.Fatal(err)
	}
	// After exit, a forged EXIT_COMMITTED for another vector is refused.
	cur, ref := w.current()
	ctl, _ = w.host.ReadObject(t.Context(), ref)
	ecb, _ := w.host.ReadObject(t.Context(), *cur.Exit)
	ec, _ := em.DecodeExitCommittedObject(ecb, em.Minor21)
	ec.NormalRequired[0].Frame.SHA256 = hash(0x02)
	forged, err := em.EncodeExitCommittedObject(ec, em.Minor21)
	if err != nil {
		t.Fatal(err)
	}
	wantErr(t, p.Commit(t.Context(), CommitRequest{Exit: id(0x05), To: launchA, Control: ctl, Committed: forged}), ErrGated)
}

// TestE03LineageNeverReusesOldLineage: a "rebuilt" lineage that is the old
// etcd lineage is refused; the exit stays at PAIR_DURABLE with gates closed.
func TestE03LineageNeverReusesOldLineage(t *testing.T) {
	w := newWorld(t)
	old, err := NewMemLineage(MemLineageConfig{Lineage: id(0x0c), Registry: clusterConfig()})
	if err != nil {
		t.Fatal(err)
	}
	w.lineage = old
	c := w.controller()
	w.start(c)
	wantErr(t, c.Run(t.Context()), ErrSuccessor)
	if w.phase() != em.PhasePairDurable {
		t.Fatalf("phase %d", w.phase())
	}
	if err := w.participant(nodeA).Protect(t.Context()); err != nil {
		t.Fatal("NORMAL_REQUIRED persisted before coordination was rebuilt")
	}
	w.gatesClosed()
}
