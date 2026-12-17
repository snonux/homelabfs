package normalnode

import (
	"context"
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery"
	"git.buetow.org/homelabfs/internal/sim"
)

// W1 step 2 (8z4 review round 2): a SERVING report from the old
// authority's driver that lands after a new authority's install must not
// restore SERVING for the same closure.
func TestLateOldAuthorityReportCannotRestoreServing(t *testing.T) {
	w := newSimWorld(t, 7)
	gates := gateAll(t, w)
	w.install()
	if _, errs := w.connect(roleA, roleC); errs[0] != nil || errs[1] != nil {
		t.Fatal(errs)
	}
	serving := recovery.Status{Closure: w.authority.Closure, Phase: recovery.Serving, RecoveryReady: true}
	hash := w.hash()
	if err := w.nodes[roleC].r.ReportReadiness(hash, serving); err != nil {
		t.Fatal(err)
	}
	w.authority.RecoveryGeneration = sim.UUID(w.seed, "recovery/2")
	w.install()
	if _, errs := w.connect(roleA, roleC); errs[0] != nil || errs[1] != nil {
		t.Fatal(errs)
	}
	// The old driver's late report: refused through Replication, and inert
	// even straight into the gate, since it names the old authority.
	if err := w.nodes[roleC].r.ReportReadiness(hash, serving); !errors.Is(err, ErrStaleAuthority) {
		t.Fatalf("late report through Replication: %v", err)
	}
	_ = gates[roleC].Report(hash, serving)
	if err := w.nodes[roleC].r.Ready(); !errors.Is(err, ErrNotServingReady) {
		t.Fatalf("a late report of the old authority restored SERVING: Ready() = %v", err)
	}
}

// testHash is a fixed authority hash for gate-only unit tests.
var testHash = record.Hash{1}

// hash returns the authority hash of w's current authority.
func (w *simWorld) hash() record.Hash {
	h, err := record.NormalAuthorityHash(w.authority)
	if err != nil {
		w.t.Fatal(err)
	}
	return h
}

// installedHash returns n's installed authority hash.
func installedHash(t *testing.T, n *Node) record.Hash {
	t.Helper()
	_, h, ok := n.Replication().InstalledAuthority()
	if !ok {
		t.Fatal("no authority installed")
	}
	return h
}

// ReportReadiness refuses without a gate, without an installed authority,
// for another closure, and every report after an install of another
// authority, which stops the old authority's RunRecovery driver.
func TestReportReadinessRefusesAndStopsOldDriver(t *testing.T) {
	w := newSimWorld(t, 8)
	serving := recovery.Status{Closure: w.authority.Closure, Phase: recovery.Serving, RecoveryReady: true}
	if err := w.nodes[roleC].r.ReportReadiness(w.hash(), serving); !errors.Is(err, errReadinessOff) {
		t.Fatalf("report without a gate: %v", err)
	}
	gates := gateAll(t, w)
	if err := w.nodes[roleC].r.ReportReadiness(w.hash(), serving); !errors.Is(err, ErrStaleAuthority) {
		t.Fatalf("report before any install: %v", err)
	}
	w.install()
	old := w.hash()
	other := serving
	other.Closure = sim.UUID(w.seed, "closure/other")
	if err := w.nodes[roleC].r.ReportReadiness(old, other); !errors.Is(err, ErrStaleAuthority) {
		t.Fatalf("report for another closure: %v", err)
	}
	steps := restartSteps(w.authority.Closure)
	installAt := 2
	m := &installingStepper{scripted: &scripted{steps: steps, errAt: -1}, at: installAt, install: func() {
		w.authority.RecoveryGeneration = sim.UUID(w.seed, "recovery/2")
		w.install()
	}}
	s, err := RunRecovery(t.Context(), w.nodes[roleC].r.ReportReadiness, old, m)
	if !errors.Is(err, ErrStaleAuthority) || s != steps[installAt] || m.n != installAt+1 {
		t.Fatalf("old driver after the install: %+v %v after %d steps", s, err, m.n)
	}
	if _, known := gates[roleC].Status(w.authority.Closure); known {
		t.Fatal("the old driver left a status under the new authority")
	}
}

// installingStepper installs a new authority just before step at.
type installingStepper struct {
	*scripted
	at      int
	install func()
}

func (s *installingStepper) Step(ctx context.Context) (recovery.Status, error) {
	if s.n == s.at {
		s.install()
	}
	return s.scripted.Step(ctx)
}
