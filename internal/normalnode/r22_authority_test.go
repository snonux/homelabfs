package normalnode

import (
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery"
	"git.buetow.org/homelabfs/internal/sim"
)

// gateAll attaches a fresh readiness gate to every node of w.
func gateAll(t *testing.T, w *simWorld) [roles]*ReadinessGate {
	t.Helper()
	var gates [roles]*ReadinessGate
	for i, n := range w.nodes {
		gates[i] = NewReadinessGate()
		if err := n.r.AttachReadiness(gates[i]); err != nil {
			t.Fatal(err)
		}
	}
	return gates
}

// newIncarnation replaces role i with a new incarnation of the same node
// (fresh Replication, test coverage, counting reads) and a fresh gate.
func newIncarnation(t *testing.T, w *simWorld, i int, gates *[roles]*ReadinessGate) record.Launch {
	t.Helper()
	old := w.nodes[i]
	_ = old.r.Close()
	launch := record.Launch{Node: old.launch.Node, Incarnation: sim.UUID(w.seed, "incarnation/new")}
	deps := &fakeDeps{missing: map[record.UUID][]record.NormalRef{}}
	r, err := NewReplication(launch, deps)
	if err != nil {
		t.Fatal(err)
	}
	n := &simNode{launch: launch, cluster: old.cluster, r: r, deps: deps, reads: &countingReads{}}
	if n.gated, err = NewGatedReads(r, n.reads); err != nil {
		t.Fatal(err)
	}
	gates[i] = NewReadinessGate()
	if err := r.AttachReadiness(gates[i]); err != nil {
		t.Fatal(err)
	}
	w.nodes[i] = n
	return launch
}

// B1 (8z4 review round 1): a SERVING status reported under one authority
// must not admit serving under another. A restarts as a new incarnation,
// a new authority naming it is installed everywhere and C opens a READY
// session with the new A without any new report: C's closure is unknown
// again and C admits nothing (Takeover.md, R17: all closure gates close
// when the A incarnation change becomes known; resume only through er3).
func TestNewAuthorityForgetsServingStatus(t *testing.T) {
	w := newSimWorld(t, 1)
	gates := gateAll(t, w)
	w.install()
	for _, p := range [][2]int{{roleA, roleB}, {roleA, roleC}} {
		if _, errs := w.connect(p[0], p[1]); errs[0] != nil || errs[1] != nil {
			t.Fatal(errs)
		}
	}
	for i := range roles {
		if err := gates[i].Report(w.hash(), recovery.Status{Closure: w.authority.Closure, Phase: recovery.Serving, RecoveryReady: true}); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.nodes[roleC].r.Ready(); err != nil {
		t.Fatalf("C not ready before A's restart: %v", err)
	}
	w.authority.Sequencer = newIncarnation(t, w, roleA, &gates)
	w.authority.RecoveryGeneration = sim.UUID(w.seed, "recovery/2")
	w.install()
	if _, errs := w.connect(roleA, roleC); errs[0] != nil || errs[1] != nil {
		t.Fatal(errs)
	}
	if s, known := gates[roleC].Status(w.authority.Closure); known || s.Readiness().ServingReady {
		t.Fatalf("C's closure kept %+v under the new authority", s)
	}
	if err := w.nodes[roleC].r.Ready(); !errors.Is(err, ErrNotServingReady) {
		t.Fatalf("C admitted under the new A without a new report: %v", err)
	}
}

// Re-installing the identical authority keeps the status (nothing about
// the restart changed); a change of B's launch alone forgets it.
func TestReinstallKeepsStatusOnlyForIdenticalAuthority(t *testing.T) {
	w := newSimWorld(t, 2)
	gates := gateAll(t, w)
	w.install()
	serving := recovery.Status{Closure: w.authority.Closure, Phase: recovery.Serving, RecoveryReady: true}
	for i := range roles {
		if err := gates[i].Report(w.hash(), serving); err != nil {
			t.Fatal(err)
		}
	}
	w.install() // identical
	for i := range roles {
		if !gates[i].ServingReady(w.authority.Closure, w.hash()) {
			t.Fatalf("role %d forgot its status on an identical re-install", i)
		}
	}
	w.authority.OwnerPartner = newIncarnation(t, w, roleB, &gates)
	_ = gates[roleB].Report(w.hash(), serving)
	w.install()
	for i := range roles {
		if _, known := gates[i].Status(w.authority.Closure); known {
			t.Fatalf("role %d kept its status across a change of B", i)
		}
	}
}

// An install naming a different closure forgets the previously installed
// closure's status too: it is unknown afterwards and neither Statuses nor
// the admin observation still lists it as SERVING (8z4 review round 2).
func TestNewClosureForgetsPreviousClosureStatus(t *testing.T) {
	w := newSimWorld(t, 4)
	gates := gateAll(t, w)
	w.install()
	old := w.authority.Closure
	for i := range roles {
		if err := gates[i].Report(w.hash(), recovery.Status{Closure: old, Phase: recovery.Serving, RecoveryReady: true}); err != nil {
			t.Fatal(err)
		}
	}
	w.authority.Closure = sim.UUID(w.seed, "closure/2")
	w.install()
	for i, n := range w.nodes {
		if s, known := gates[i].Status(old); known || s.Readiness().ServingReady {
			t.Fatalf("role %d kept the previous closure's status %+v", i, s)
		}
		for _, s := range gates[i].Statuses() {
			if s.Readiness().ServingReady {
				t.Fatalf("role %d lists %+v as SERVING", i, s)
			}
		}
		r, err := (&Node{repl: n.r, readiness: gates[i]}).AdminReadiness(t.Context())
		if err != nil || r.State == "SERVING" {
			t.Fatalf("role %d admin readiness: %+v %v", i, r, err)
		}
		for _, row := range r.Closures {
			if row.ServingReady || row.State == "SERVING" || row.Closure == old.String() {
				t.Fatalf("role %d admin row after the closure change: %+v", i, row)
			}
		}
	}
}
