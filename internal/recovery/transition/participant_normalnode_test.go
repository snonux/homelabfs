package transition_test

import (
	"errors"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/recovery"
	"git.buetow.org/homelabfs/internal/recovery/transition"
)

// realNode is one member of the RC12 fixture with a real gated Replication
// that served the predecessor.
type realNode struct {
	repl *normalnode.Replication
	gate *normalnode.ReadinessGate
	part *normalnode.TransitionParticipant
	seed *seeds
}

type seeds struct{ seeded int }

func (s *seeds) SeedReplacedA([]record.NormalAuthority, []record.SourceCoverage) error {
	s.seeded++
	return nil
}

func (s *seeds) Trust(record.SelectedRef) error { return nil }

func newRealNode(t *testing.T, local record.Launch, pred record.NormalAuthority) *realNode {
	t.Helper()
	r, err := normalnode.NewReplication(local, nil)
	if err != nil {
		t.Fatal(err)
	}
	g := normalnode.NewReadinessGate()
	if err := r.AttachReadiness(g); err != nil {
		t.Fatal(err)
	}
	if err := r.Install(pred); err != nil {
		t.Fatal(err)
	}
	ph, _ := record.NormalAuthorityHash(pred)
	if err := r.ReportReadiness(ph, recovery.Status{Closure: pred.Closure, Phase: recovery.Serving}); err != nil {
		t.Fatal(err)
	}
	s := &seeds{}
	p, err := normalnode.NewTransitionParticipant(r, normalnode.TransitionParticipantConfig{Sequencer: s, Verifier: s})
	if err != nil {
		t.Fatal(err)
	}
	return &realNode{repl: r, gate: g, part: p, seed: s}
}

// runWithRealParticipants runs the RC12 attempt with A, B and W answered by
// real normalnode participants and checks what the controller drove.
func runWithRealParticipants(t *testing.T, crashAt string) {
	t.Helper()
	pred, succ, _ := transition.RC12Authorities(t)
	sh, _ := record.NormalAuthorityHash(succ)
	nodes := map[string]*realNode{}
	parts := map[record.UUID]transition.InstallNodes{}
	for name, l := range map[string]record.Launch{"A": transition.RC12LaunchA, "B": transition.RC12LaunchB, "W": transition.RC12LaunchW} {
		n := newRealNode(t, l, pred)
		nodes[name], parts[l.Node] = n, n.part
	}
	res, s, err := transition.RunRC12Through(t, parts, crashAt)
	if err != nil || res != transition.Finished || s.State != "SERVING" {
		t.Fatalf("controller: %v %v %+v", err, res, s)
	}
	for name, n := range nodes {
		if _, h, ok := n.repl.InstalledAuthority(); !ok || h != sh {
			t.Fatalf("%s: the successor was not installed through Replication", name)
		}
		serving := n.gate.ServingReady(succ.Closure, sh)
		if st, _ := n.gate.Status(succ.Closure); serving != (name != "W") || (name == "W" && st.Phase != recovery.Installing) {
			t.Fatalf("%s: serving %v, status %+v", name, serving, st)
		}
	}
	if nodes["A"].seed.seeded != 1 || nodes["B"].seed.seeded != 0 {
		t.Fatalf("replaced A seeded %d times, B %d", nodes["A"].seed.seeded, nodes["B"].seed.seeded)
	}
	// W is gated by its own status; A and B by READY sessions, which no
	// transport carries here: the gate opened, admission stays closed.
	if err := nodes["W"].repl.Ready(); !errors.Is(err, normalnode.ErrNotServingReady) {
		t.Fatalf("W Ready: %v", err)
	}
}

// The real RC09 controller with the real RC12 Install drives readiness
// through Replication.Install at real participants (task 255): each member
// installs the successor through its Replication, which forgets the
// predecessor's SERVING; A and B report SERVING only at V1, W stays
// INSTALLING. Red first: without the participant routing, the fixture
// answered I3 and V1 itself and no Replication changed.
func TestControllerDrivesReadinessThroughReplicationInstall(t *testing.T) {
	runWithRealParticipants(t, "")
}

// A controller crash at every I3 and V1 failpoint resumes against the same
// real participants: their kept answers verify, nothing is installed twice
// (the fixture fails a repeated completed side effect) and the end state is
// the same.
func TestControllerCrashResumesWithRealParticipants(t *testing.T) {
	for _, p := range transition.RC12Points() {
		if !strings.HasPrefix(p, "I3.") && !strings.HasPrefix(p, "V1.") {
			continue
		}
		t.Run(p, func(t *testing.T) { runWithRealParticipants(t, p) })
	}
}
