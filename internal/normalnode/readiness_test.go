package normalnode

import (
	"context"
	"errors"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery"
	"git.buetow.org/homelabfs/internal/replication/allorigin"
	"git.buetow.org/homelabfs/internal/sim"
)

// LocalGate is what the all-origin adapter takes as its Origin and Reads.
var (
	_ allorigin.Origin = (*LocalGate)(nil)
	_ allorigin.Reads  = (*LocalGate)(nil)
)

// The default configuration builds no readiness gate: Start, Ready and the
// admin surface are exactly as before R22 (docs/Direction.md item 3), and
// the readiness hook reports unavailable.
func TestDefaultStartBuildsNoReadiness(t *testing.T) {
	cfg, _ := setup(t)
	if cfg.Replication.Readiness != nil {
		t.Fatal("default configuration enables readiness gating")
	}
	n, err := Start(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = n.Close() })
	if n.Readiness() != nil || n.readiness != nil || n.Replication() != nil || len(n.services) != 0 {
		t.Fatal("default start built a readiness gate")
	}
	if r, err := n.AdminReadiness(context.Background()); err == nil || r.Enabled {
		t.Fatalf("default node reports readiness: %+v %v", r, err)
	}
	cfg2, _ := setup(t)
	cfg2.Replication = ReplicationConfig{Readiness: &ReadinessOptions{}}
	if _, err := Start(context.Background(), cfg2); err == nil {
		t.Fatal("readiness without the all-origin wiring started")
	}
}

// With the wiring on but no readiness option, an enabled node has no gate:
// R11's Ready is unchanged.
func TestEnabledStartWithoutReadinessHasNoGate(t *testing.T) {
	cfg, _ := setup(t)
	n, err := enabledStart(t, writeAuthority(t, cfg, id(1), 0o600))
	if err != nil {
		t.Fatal(err)
	}
	if n.Readiness() != nil || n.Replication().gate != nil {
		t.Fatal("readiness gate built without the option")
	}
}

// With the option, the node starts with an installed authority whose
// closure is unknown to the gate: not ServingReady, and the admin row says
// so (fail closed). A SERVING report makes the closure ServingReady; the R11
// session gate still holds serving back.
func TestReadinessStartIsUnknownUntilReported(t *testing.T) {
	cfg, _ := setup(t)
	cfg.Replication = ReplicationConfig{Enabled: true, AuthorityFile: writeAuthority(t, cfg, id(1), 0o600), Readiness: &ReadinessOptions{}}
	n, err := Start(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = n.Close() })
	if err := n.Replication().Ready(); !errors.Is(err, ErrNotServingReady) {
		t.Fatalf("ready before any status: %v", err)
	}
	r, err := n.AdminReadiness(context.Background())
	if err != nil || !r.Enabled || !r.Alive || r.State != "RECOVERING" || len(r.Closures) != 1 {
		t.Fatalf("admin readiness: %+v %v", r, err)
	}
	row := r.Closures[0]
	if !row.Installed || row.Phase != "UNKNOWN" || row.Hold != "UNKNOWN" || row.RecoveryReady || row.ServingReady || row.ServingAdmitted || row.WaitReason != recovery.ReasonUnknownStatus {
		t.Fatalf("unknown closure row: %+v", row)
	}
	if err := n.Readiness().Report(installedHash(t, n), recovery.Status{Closure: id(12), Phase: recovery.Serving, RecoveryReady: true}); err != nil {
		t.Fatal(err)
	}
	if err := n.Replication().Ready(); err == nil || errors.Is(err, ErrNotServingReady) {
		t.Fatalf("ServingReady without sessions: %v", err)
	}
	r, _ = n.AdminReadiness(context.Background())
	if row := r.Closures[0]; r.State != "SERVING" || !row.ServingReady || row.ServingAdmitted || row.State != "SERVING" {
		t.Fatalf("serving closure without sessions: %+v", r)
	}
}

// A node without any closure never summarizes SERVING.
func TestAdminReadinessWithoutClosureIsRecovering(t *testing.T) {
	cfg, _ := setup(t)
	cfg.Replication = ReplicationConfig{Enabled: true, AuthorityFile: t.TempDir() + "/absent", Readiness: &ReadinessOptions{}}
	n, err := Start(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = n.Close() })
	if r, err := n.AdminReadiness(context.Background()); err != nil || r.State != "RECOVERING" || len(r.Closures) != 0 {
		t.Fatalf("no closure: %+v %v", r, err)
	}
}

// The gate fails closed: an unknown closure, an undefined status (which
// also forgets the earlier one) and a forgotten closure are never
// ServingReady; a status for no closure is refused.
func TestReadinessGateFailsClosed(t *testing.T) {
	g := NewReadinessGate()
	c := sim.UUID(1, "closure")
	if g.ServingReady(c, testHash) {
		t.Fatal("unknown closure ServingReady")
	}
	if err := g.Report(testHash, recovery.Status{Phase: recovery.Serving}); err == nil {
		t.Fatal("status without closure recorded")
	}
	serving := recovery.Status{Closure: c, Phase: recovery.Serving, RecoveryReady: true}
	if err := g.Report(testHash, serving); err != nil || !g.ServingReady(c, testHash) || g.ServingReady(c, record.Hash{2}) {
		t.Fatalf("serving report: %v", err)
	}
	for _, bad := range []recovery.Status{{Closure: c}, {Closure: c, Phase: recovery.Serving + 1}, {Closure: c, Phase: recovery.Serving, Hold: recovery.Quarantined + 1}} {
		_ = g.Report(testHash, serving)
		if err := g.Report(testHash, bad); err == nil || g.ServingReady(c, testHash) {
			t.Fatalf("undefined status %+v kept ServingReady: %v", bad, err)
		}
		if _, known := g.Status(c); known {
			t.Fatalf("undefined status %+v left a stale status", bad)
		}
	}
	_ = g.Report(testHash, serving)
	g.Forget(c)
	if g.ServingReady(c, testHash) || len(g.Statuses()) != 0 {
		t.Fatal("forgotten closure still ServingReady")
	}
	for _, held := range []recovery.Hold{recovery.Waiting, recovery.NeedsOperator, recovery.Quarantined} {
		if err := g.Report(testHash, recovery.Status{Closure: c, Phase: recovery.Serving, Hold: held, RecoveryReady: true}); err != nil || g.ServingReady(c, testHash) {
			t.Fatalf("held %d ServingReady: %v", held, err)
		}
	}
}

// scripted is a Stepper that walks a fixed list of statuses.
type scripted struct {
	steps []recovery.Status
	errAt int // index whose Step fails, or -1
	n     int
}

func (s *scripted) Step(context.Context) (recovery.Status, error) {
	i := min(s.n, len(s.steps)-1)
	s.n++
	if i == s.errAt {
		return s.steps[i], errors.New("local failure")
	}
	return s.steps[i], nil
}

// restartSteps are the statuses an origin-only restart reports, in the R17
// phase order, ending at SERVING.
func restartSteps(closure record.UUID) []recovery.Status {
	var out []recovery.Status
	for p := recovery.Excluding; p <= recovery.Serving; p++ {
		out = append(out, recovery.Status{Closure: closure, Phase: p, RecoveryReady: p >= recovery.Discovering})
	}
	return out
}

// recordingGate checks, at every Step, that the gate shows the previous
// step's status: the gate never runs ahead of the machine.
type recordingGate struct {
	*scripted
	g    *ReadinessGate
	seen []recovery.Status
}

func (r *recordingGate) Step(ctx context.Context) (recovery.Status, error) {
	s, _ := r.g.Status(r.steps[0].Closure)
	r.seen = append(r.seen, s)
	return r.scripted.Step(ctx)
}

// RunRecovery reports every status before the next step, stops at SERVING,
// at a hold and at a local error (still reporting that step's status), and
// a refused report stops it with the closure unknown.
func TestRunRecoveryReportsEveryStep(t *testing.T) {
	c := sim.UUID(1, "closure")
	g := NewReadinessGate()
	steps := restartSteps(c)
	m := &recordingGate{scripted: &scripted{steps: steps, errAt: -1}, g: g}
	s, err := RunRecovery(t.Context(), g.Report, testHash, m)
	if err != nil || s.Phase != recovery.Serving || !g.ServingReady(c, testHash) || m.n != len(steps) {
		t.Fatalf("run: %+v %v after %d steps", s, err, m.n)
	}
	for i, seen := range m.seen[1:] {
		if seen != steps[i] {
			t.Fatalf("step %d saw %+v, want %+v", i+1, seen, steps[i])
		}
	}
	waiting := recovery.Status{Closure: c, Phase: recovery.Discovering, Hold: recovery.Waiting, Reason: recovery.ReasonPartner, RecoveryReady: true}
	held := &scripted{steps: append(slices.Clone(steps[:2]), waiting, steps[5]), errAt: -1}
	if s, err := RunRecovery(t.Context(), g.Report, testHash, held); err != nil || s != waiting || g.ServingReady(c, testHash) || held.n != 3 {
		t.Fatalf("held run: %+v %v", s, err)
	}
	failing := &scripted{steps: steps, errAt: 2}
	if s, err := RunRecovery(t.Context(), g.Report, testHash, failing); err == nil || s != steps[2] || g.ServingReady(c, testHash) {
		t.Fatalf("failing run: %+v %v", s, err)
	}
	if got, _ := g.Status(c); got != steps[2] {
		t.Fatalf("failing step not reported: %+v", got)
	}
	bad := &scripted{steps: []recovery.Status{steps[0], {Closure: c, Phase: 0xff}}, errAt: -1}
	if _, err := RunRecovery(t.Context(), g.Report, testHash, bad); err == nil {
		t.Fatal("undefined status accepted")
	}
	if _, known := g.Status(c); known {
		t.Fatal("undefined status left the closure known")
	}
	stuck := &scripted{steps: steps[:1], errAt: -1}
	if s, err := RunRecovery(t.Context(), g.Report, testHash, stuck); err != nil || s != steps[0] || stuck.n != 2 {
		t.Fatalf("no-progress run: %+v %v after %d", s, err, stuck.n)
	}
}
