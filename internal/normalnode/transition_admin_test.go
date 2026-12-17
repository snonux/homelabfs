package normalnode

import (
	"context"
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/recovery/transition"
)

type fixedTransition struct{ s transition.Status }

func (f fixedTransition) Status() transition.Status { return f.s }

// Attached attempts are projected row by row; the observation opens no
// gate. Without readiness gating attaching and the hook refuse.
func TestAdminTransitionsProjectsAttempts(t *testing.T) {
	cfg, _ := setup(t)
	cfg.Replication = ReplicationConfig{Enabled: true, AuthorityFile: writeAuthority(t, cfg, id(1), 0o600), Readiness: &ReadinessOptions{}}
	n, err := Start(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = n.Close() })
	if r, err := n.AdminTransitions(context.Background()); err != nil || !r.Enabled || len(r.Attempts) != 0 {
		t.Fatalf("no attempt: %+v %v", r, err)
	}
	n7 := uint64(7)
	finished := transition.Status{State: "SERVING", Transition: &transition.TransitionStatus{Attempt: "a1", Phase: "SERVING", Step: "V1"}}
	copying := transition.Status{State: "RECOVERING", WaitReason: "MATERIALIZING", BytesRemaining: &n7,
		Transition:    &transition.TransitionStatus{Attempt: "a2", Phase: "MATERIALIZING", Step: "M2"},
		SourceReplica: &transition.Replica{Node: "n", Incarnation: "i"}}
	for _, s := range []transition.Status{finished, copying} {
		if err := n.AttachTransition(id(12), fixedTransition{s}); err != nil {
			t.Fatal(err)
		}
	}
	r, err := n.AdminTransitions(context.Background())
	if err != nil || len(r.Attempts) != 2 {
		t.Fatalf("attempts: %+v %v", r, err)
	}
	if a := r.Attempts[1]; a.Closure != id(12).String() || a.Transition.Step != "M2" || *a.BytesRemaining != 7 || a.SourceReplica.Node != "n" {
		t.Fatalf("row: %+v", a)
	}
	if err := n.Replication().Ready(); !errors.Is(err, ErrNotServingReady) {
		t.Fatalf("a SERVING attempt opened the gate: %v", err)
	}
	off, err := enabledStart(t, writeAuthority(t, cfg, id(1), 0o600))
	if err != nil {
		t.Fatal(err)
	}
	if err := off.AttachTransition(id(12), fixedTransition{finished}); !errors.Is(err, errReadinessOff) {
		t.Fatalf("attach without gating: %v", err)
	}
	if _, err := off.AdminTransitions(context.Background()); !errors.Is(err, errReadinessOff) {
		t.Fatalf("hook without gating: %v", err)
	}
}
