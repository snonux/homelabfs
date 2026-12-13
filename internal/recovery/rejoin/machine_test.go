package rejoin

import (
	"context"
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/selection"
)

func successor() record.NormalAuthority {
	return record.NormalAuthority{Sequencer: nodeB, OwnerPartner: nodeC}
}

func entry() Entry {
	return Entry{Self: newA, Old: oldA, Former: FormerSequencer, Successor: successor()}
}

func divergentPlan() Plan {
	var l ledger
	g := l.grant(1)
	l.accept(g, 1)
	return Classify(streamOf(oldA), l.frames, nil, Manifest{Cut: []selection.Slot{slot(1, g, false, nil)}})
}

func TestBeginRequiresANewLaunchAndASuccessor(t *testing.T) {
	ctx := context.Background()
	_ = ctx
	for name, e := range map[string]Entry{
		"same-launch":    {Self: oldA, Old: oldA, Former: FormerSequencer, Successor: successor()},
		"other-node":     {Self: nodeC, Old: oldA, Former: FormerSequencer, Successor: successor()},
		"no-role":        {Self: newA, Old: oldA, Successor: successor()},
		"old-is-A-still": {Self: newA, Old: oldA, Former: FormerSequencer, Successor: record.NormalAuthority{Sequencer: oldA, OwnerPartner: nodeC}},
		"old-is-B-still": {Self: newA, Old: oldA, Former: FormerPartner, Successor: record.NormalAuthority{Sequencer: nodeB, OwnerPartner: oldA}},
		"self-is-A":      {Self: newA, Old: oldA, Former: FormerSequencer, Successor: record.NormalAuthority{Sequencer: newA, OwnerPartner: nodeC}},
	} {
		if _, err := Begin(e); !errors.Is(err, ErrNotReturning) {
			t.Fatalf("%s: %v", name, err)
		}
	}
	r, err := Begin(entry())
	if err != nil || r.State() != Recovering || r.Serving() {
		t.Fatalf("begin: %v state %v serving %v", err, r.State(), r.Serving())
	}
}

func TestRejoinRunsToReplicaAndPreservesBeforeCatchUp(t *testing.T) {
	ctx := context.Background()
	r, _ := Begin(entry())
	var order []string
	if err := r.CatchUp(ctx, func(context.Context) (bool, error) { return true, nil }); !errors.Is(err, ErrState) {
		t.Fatalf("catch-up before classification: %v", err)
	}
	if err := r.Classify(divergentPlan()); err != nil || r.State() != Recovering {
		t.Fatalf("classify: %v %v", err, r.State())
	}
	if err := r.Preserve(ctx, func(_ context.Context, p Plan) error { order = append(order, "preserve"); return nil }); err != nil || r.State() != CatchingUp {
		t.Fatalf("preserve: %v %v", err, r.State())
	}
	calls := 0
	step := func(context.Context) (bool, error) {
		calls++
		order = append(order, "catch-up")
		return calls == 2, nil
	}
	if err := r.CatchUp(ctx, step); err != nil || r.State() != CatchingUp {
		t.Fatalf("first pass: %v %v", err, r.State())
	}
	if err := r.CatchUp(ctx, step); err != nil || r.State() != Replica || r.Serving() {
		t.Fatalf("second pass: %v %v", err, r.State())
	}
	if len(order) != 3 || order[0] != "preserve" {
		t.Fatalf("order %v", order)
	}
	if err := r.Eligible(RoleReplica); err != nil {
		t.Fatal(err)
	}
	if err := r.Eligible(RolePartner); err != nil {
		t.Fatal(err)
	}
}

func TestRejoinPreserveSkipsPlansWithoutSuffixAndStopsOnError(t *testing.T) {
	ctx := context.Background()
	r, _ := Begin(entry())
	var l ledger
	g := l.grant(1)
	clean := Classify(streamOf(oldA), l.frames, nil, Manifest{Cut: []selection.Slot{slot(1, g, true, nil)}})
	if err := r.Classify(clean, divergentPlan()); err != nil {
		t.Fatal(err)
	}
	boom := errors.New("disk")
	calls := 0
	if err := r.Preserve(ctx, func(context.Context, Plan) error { calls++; return boom }); !errors.Is(err, boom) || r.State() != Recovering || calls != 1 {
		t.Fatalf("preserve error: %v %v calls %d", err, r.State(), calls)
	}
	if err := r.Preserve(ctx, func(context.Context, Plan) error { calls++; return nil }); err != nil || calls != 2 {
		t.Fatalf("retry: %v calls %d", err, calls)
	}
}

func TestRejoinQuarantinesOnConflict(t *testing.T) {
	ctx := context.Background()
	r, _ := Begin(entry())
	var l ledger
	g := l.grant(1)
	l.choice(g, 1, true)
	conflict := Classify(streamOf(oldA), l.frames, nil, Manifest{Cut: []selection.Slot{slot(1, g, false, nil)}})
	if err := r.Classify(conflict); !errors.Is(err, ErrQuarantined) || r.State() != Quarantined {
		t.Fatalf("classify: %v %v", err, r.State())
	}
	called := false
	if err := r.Preserve(ctx, func(context.Context, Plan) error { called = true; return nil }); !errors.Is(err, ErrState) || called {
		t.Fatalf("preserve after quarantine: %v called %v", err, called)
	}
	if err := r.Eligible(RolePartner); !errors.Is(err, ErrState) {
		t.Fatalf("eligible after quarantine: %v", err)
	}
}

// TestNoAutomaticFailback is the R07 negative: a returning former A never
// reclaims A, before or after catch-up, and an attempt naming it A' is
// refused.
func TestNoAutomaticFailback(t *testing.T) {
	ctx := context.Background()
	r, _ := Begin(entry())
	if err := r.Eligible(RoleSequencer); !errors.Is(err, ErrNoFailback) {
		t.Fatalf("recovering: %v", err)
	}
	if err := r.Eligible(RolePartner); !errors.Is(err, ErrState) {
		t.Fatalf("partner while recovering: %v", err)
	}
	_ = r.Classify(divergentPlan())
	_ = r.Preserve(ctx, func(context.Context, Plan) error { return nil })
	_ = r.CatchUp(ctx, func(context.Context) (bool, error) { return true, nil })
	if r.State() != Replica {
		t.Fatalf("state %v", r.State())
	}
	if err := r.Eligible(RoleSequencer); !errors.Is(err, ErrNoFailback) {
		t.Fatalf("replica: %v", err)
	}
	if err := r.AdmitPair(newA, nodeC); !errors.Is(err, ErrNoFailback) {
		t.Fatalf("pair with the former A as A': %v", err)
	}
	if err := r.AdmitPair(nodeC, newA); err != nil {
		t.Fatalf("former A as B' after catch-up: %v", err)
	}
	if err := CheckPair(oldA.Node, []record.UUID{oldA.Node}); !errors.Is(err, ErrNoFailback) {
		t.Fatalf("CheckPair: %v", err)
	}
	if err := CheckPair(nodeC.Node, []record.UUID{oldA.Node}); err != nil {
		t.Fatalf("CheckPair other: %v", err)
	}
}

func TestFormerPartnerReturns(t *testing.T) {
	ctx := context.Background()
	e := Entry{Self: launch(2, 2), Old: nodeB, Former: FormerPartner, Successor: record.NormalAuthority{Sequencer: nodeC, OwnerPartner: other}}
	r, err := Begin(e)
	if err != nil {
		t.Fatal(err)
	}
	_ = r.Classify()
	_ = r.Preserve(ctx, func(context.Context, Plan) error { return nil })
	_ = r.CatchUp(ctx, func(context.Context) (bool, error) { return true, nil })
	if r.State() != Replica || !errors.Is(r.Eligible(RoleSequencer), ErrNoFailback) {
		t.Fatalf("state %v", r.State())
	}
}
