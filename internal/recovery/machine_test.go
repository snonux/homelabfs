package recovery_test

import (
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/recovery"
)

func index(log []string, s string) int { return slices.Index(log, s) }

// Each phase persists its intent before its first side effect, and the old
// journal is read only after exclusion.
func TestIntentBeforeSideEffectsAndExclusionBeforeRead(t *testing.T) {
	w := newWorld(t)
	c := w.newClaim(0x31, false)
	if err := w.runTo(c, phaseStage); err != nil {
		t.Fatal(err)
	}
	w.crash()
	_, s := w.recover()
	if s.Phase != recovery.Serving {
		t.Fatalf("status %+v", s)
	}
	order := [][2]string{{"intent:EXCLUDING", "revoke"}, {"revoke", "scan"}, {"scan", "discover"}, {"intent:RECONCILING", "reconcile"},
		{"reconcile", "intent:INSTALLING"}, {"intent:INSTALLING", "append"}, {"append", "register"}}
	for _, o := range order {
		a, b := index(w.log, o[0]), index(w.log, o[1])
		if a < 0 || b < 0 || a > b {
			t.Fatalf("%s must precede %s: %v", o[0], o[1], w.log)
		}
	}
}

// EXCLUDING waits only for the nodes the hints name as A. An unreachable B
// does not block a remote origin's restart: B is never M for O's grants.
func TestHintsNarrowWaitSet(t *testing.T) {
	w := newWorld(t)
	w.crash()
	h := w.harness(recovery.Hints{Pointer: w.pointer()})
	delete(h.excl.reach, nodeB)
	delete(h.excl.reach, nodeC)
	s, err := h.machine.Run(w.ctx)
	if err != nil || s.Phase != recovery.Serving {
		t.Fatalf("status %+v, %v", s, err)
	}
	if len(h.excl.asked) == 0 || !slices.Equal(h.excl.asked[0], []record.UUID{nodeA}) {
		t.Fatalf("asked %v, want only A", h.excl.asked)
	}
}

// Without hints the wait set is all of S, so an unreachable B gives
// WAITING(exclusion) and no disk read.
func TestNoHintsWaitsForAllOfS(t *testing.T) {
	w := newWorld(t)
	w.crash()
	h := w.harness(recovery.Hints{})
	delete(h.excl.reach, nodeB)
	s, err := h.machine.Run(w.ctx)
	if err != nil {
		t.Fatal(err)
	}
	if s.Phase != recovery.Excluding || s.Hold != recovery.Waiting || s.Reason != recovery.ReasonExclusion {
		t.Fatalf("status %+v, want WAITING(exclusion)", s)
	}
	if contains(w.log, "scan") {
		t.Fatal("old journal read before exclusion")
	}
	if r := s.Readiness(); r.RecoveryReady || r.ServingReady || !r.Alive {
		t.Fatalf("readiness %+v", r)
	}
	h.excl.reach[nodeB] = w.authority.OwnerPartner
	if s, err = h.machine.Run(w.ctx); err != nil || s.Phase != recovery.Serving {
		t.Fatalf("after B confirmed: %+v, %v", s, err)
	}
}

// The hints named a stale A. DISCOVERING finds the real A has not confirmed
// revocation, waits for it, then discards the earlier LOCAL_VERIFY and
// repeats it before any report.
func TestUnhintedSequencerRepeatsLocalVerify(t *testing.T) {
	w := newWorld(t)
	c := w.newClaim(0x31, false)
	if err := w.runTo(c, phaseStage); err != nil {
		t.Fatal(err)
	}
	w.crash()
	h := w.harness(recovery.Hints{Pointer: &recovery.Pointer{Authority: w.hash, Sequencer: nodeC, Partner: nodeB}})
	delete(h.excl.reach, nodeA)
	s, err := h.machine.Run(w.ctx)
	if err != nil {
		t.Fatal(err)
	}
	if s.Phase != recovery.Discovering || s.Hold != recovery.Waiting || s.Reason != recovery.ReasonExclusion || !s.RecoveryReady {
		t.Fatalf("status %+v, want WAITING(exclusion) in DISCOVERING", s)
	}
	if contains(w.log, "reconcile") {
		t.Fatal("reconciled without exclusion at the verified A")
	}
	// Re-exclusion's Revoke opens sessions: DISCOVERING's intent comes first.
	if i := lastIndex(w.log, "revoke"); i < 0 || !slices.Contains(w.log[:i], "intent:DISCOVERING") || countOf(w.log, "revoke") != 2 {
		t.Fatalf("re-exclusion without a DISCOVERING intent: %v", w.log)
	}
	scans := countOf(w.log, "scan")
	h.excl.reach[nodeA] = w.authority.Sequencer
	if s, err = h.machine.Run(w.ctx); err != nil || s.Phase != recovery.Serving {
		t.Fatalf("after A confirmed: %+v, %v", s, err)
	}
	if countOf(w.log, "scan") != scans+1 {
		t.Fatalf("LOCAL_VERIFY not repeated: %v", w.log)
	}
	revokeA := lastIndex(w.log, "revoke")
	if slices.Index(w.log[revokeA:], "scan") < 0 || slices.Index(w.log[revokeA:], "reconcile") < 0 {
		t.Fatalf("report built from a scan before A's revocation: %v", w.log)
	}
}

func lastIndex(log []string, s string) int {
	for i := len(log) - 1; i >= 0; i-- {
		if log[i] == s {
			return i
		}
	}
	return -1
}

func countOf(log []string, s string) int {
	n := 0
	for _, l := range log {
		if l == s {
			n++
		}
	}
	return n
}

func TestDiscoveryHolds(t *testing.T) {
	cases := []struct {
		name   string
		edit   func(*world, *harness)
		hold   recovery.Hold
		reason string
	}{
		{"A not continuous", func(_ *world, h *harness) { h.disc.continuous = false }, recovery.Waiting, recovery.ReasonSequencer},
		{"etcd or A unreachable", func(_ *world, h *harness) { h.disc.reachable = false }, recovery.Waiting, recovery.ReasonCoordination},
		{"etcd pointer names another authority", func(w *world, h *harness) {
			a := w.authority
			a.ManifestVersion++
			h.disc.authority = a
		}, recovery.Waiting, recovery.ReasonCoordination},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			w := newWorld(t)
			w.crash()
			h := w.harness(recovery.Hints{Pointer: w.pointer()})
			c.edit(w, h)
			s, err := h.machine.Run(w.ctx)
			if err != nil {
				t.Fatal(err)
			}
			if s.Phase != recovery.Discovering || s.Hold != c.hold || s.Reason != c.reason {
				t.Fatalf("status %+v, want %v(%s)", s, c.hold, c.reason)
			}
			if contains(w.log, "reconcile") {
				t.Fatal("reconciled under unverified authority")
			}
		})
	}
}

// A local candidate the verified authority does not descend from would
// revive an old authority: QUARANTINED.
func TestCandidateLineageQuarantines(t *testing.T) {
	w := newWorld(t)
	w.crash()
	stale := w.authority
	stale.FenceLineage = []record.Hash{sha("another lineage")}
	h := w.harness(recovery.Hints{Candidate: &stale, Pointer: w.pointer()})
	s, err := h.machine.Run(w.ctx)
	if err != nil {
		t.Fatal(err)
	}
	if s.Hold != recovery.Quarantined || s.Reason != "authority-lineage" {
		t.Fatalf("status %+v", s)
	}
}

// Facts 2 and 3 that cannot be proven yet (a busy mount) wait; they are
// never assumed.
func TestUnprovenLocalFactsWait(t *testing.T) {
	w := newWorld(t)
	w.crash()
	h := w.harness(recovery.Hints{Pointer: w.pointer()})
	h.excl.local = false
	s, err := h.machine.Run(w.ctx)
	if err != nil || s.Phase != recovery.Excluding || s.Hold != recovery.Waiting || s.Reason != recovery.ReasonExclusion {
		t.Fatalf("status %+v, %v", s, err)
	}
}

// A restart of B's node is not a 7r3 restart: after exclusion at A and
// discovery, the closure waits for the partner transition. A restart of A's
// own node has an empty wait set, so it cannot write an attestation and
// stays WAITING(exclusion) (R18 decision); er3 takes over.
func TestSequencerAndPartnerRestartsWait(t *testing.T) {
	for _, tc := range []struct {
		node   record.UUID
		phase  recovery.Phase
		reason string
	}{{nodeA, recovery.Excluding, recovery.ReasonExclusion}, {nodeB, recovery.Discovering, recovery.ReasonPartner}} {
		w := newWorld(t)
		w.stream.Origin = tc.node
		w.launches = []record.Launch{{Node: tc.node, Incarnation: uid(0xc0)}, {Node: tc.node, Incarnation: uid(0xc1)}}
		mkdirAll(t, w.disk, segment.OriginDirectory(w.stream))
		h := w.harness(recovery.Hints{Pointer: w.pointer()})
		s, err := h.machine.Run(w.ctx)
		if err != nil {
			t.Fatal(err)
		}
		if s.Phase != tc.phase || s.Hold != recovery.Waiting || s.Reason != tc.reason {
			t.Fatalf("restart of %v: %+v, want WAITING(%s) in %v", tc.node, s, tc.reason, tc.phase)
		}
		if contains(w.log, "reconcile") {
			t.Fatal("A or B restart reconciled as 7r3")
		}
	}
}

// The successor's first appends are its reports; after SERVING its coverage
// names it as holder through its last frame, ready to seed A's barrier
// coverage.
func TestCoverageNamesSuccessor(t *testing.T) {
	w := newWorld(t)
	c := w.newClaim(0x31, false)
	if err := w.runTo(c, phasePrepared); err != nil {
		t.Fatal(err)
	}
	w.crash()
	h, s := w.recover()
	if s.Phase != recovery.Serving {
		t.Fatalf("status %+v", s)
	}
	frames := w.oFrames()
	last := frames[len(frames)-1]
	cov := h.machine.Coverage()
	if len(cov) != 1 || cov[0].Holder != w.current() || cov[0].Last != last.Ref || cov[0].Through != last.Ref.Sequence {
		t.Fatalf("coverage %+v, want successor through %v", cov, last.Ref)
	}
	if _, ok := frames[1].Record.Payload.(record.LifetimeReport); !ok {
		t.Fatalf("first successor frame is %T, want its report", frames[1].Record.Payload)
	}
	if ch, ok := last.Record.Payload.(record.OriginChoice); !ok || ch.Choice != 2 || last.Ref.Creator != w.current() {
		t.Fatalf("last frame %+v, want the successor's DECLINE", last.Record.Payload)
	}
}
