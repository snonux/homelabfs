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
		"self-is-B":      {Self: newA, Old: oldA, Former: FormerSequencer, Successor: record.NormalAuthority{Sequencer: nodeB, OwnerPartner: newA}},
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

// authority is a codec-valid authority whose one volume has epoch epoch.
func authority(seq, partner record.Launch, epoch uint64) record.NormalAuthority {
	u := func(b byte) record.UUID { var x record.UUID; x[0] = b; return x }
	return record.NormalAuthority{Cluster: u(0xC), Registry: u(0xD), RegistryRevision: 1, RecoveryGeneration: u(0x2), Closure: u(0x3), ManifestVersion: 1,
		Admitted:  []record.UUID{oldA.Node, nodeB.Node, nodeC.Node},
		Volumes:   []record.NormalVolume{{Volume: u(0xF), Generation: u(0x1), Configuration: u(byte(epoch)), Epoch: epoch, Replicas: []record.UUID{oldA.Node, nodeB.Node, nodeC.Node}}},
		Sequencer: seq, OwnerPartner: partner, FenceLineage: []record.Hash{{1}}}
}

func hashOf(t *testing.T, a record.NormalAuthority) record.Hash {
	t.Helper()
	h, err := record.NormalAuthorityHash(a)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

// TestHistoryBindingComesFromTheSuccessor: the predecessor history is caught
// up only under the authority the successor's manifest names as its
// predecessor, which must still name the old launch in its former role, for
// the same volume history at a lower epoch, and only after preservation.
func TestHistoryBindingComesFromTheSuccessor(t *testing.T) {
	ctx := context.Background()
	pred, succ := authority(oldA, nodeB, 1), authority(nodeB, nodeC, 2)
	begin := func() *Rejoin {
		r, err := Begin(Entry{Self: newA, Old: oldA, Former: FormerSequencer, Successor: succ})
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	r := begin()
	if _, err := r.HistoryBinding(pred, []record.Hash{hashOf(t, pred)}); !errors.Is(err, ErrState) {
		t.Fatalf("binding before preservation: %v", err)
	}
	_ = r.Classify()
	_ = r.Preserve(ctx, func(context.Context, Plan) error { return nil })
	got, err := r.HistoryBinding(pred, []record.Hash{hashOf(t, pred)})
	if err != nil || hashOf(t, got) != hashOf(t, pred) {
		t.Fatalf("binding: %v", err)
	}
	other := authority(oldA, nodeC, 1)
	laterEpoch := authority(oldA, nodeB, 3)
	otherVolume := authority(oldA, nodeB, 1)
	otherVolume.Volumes[0].Volume[0] = 0xE
	for name, tc := range map[string]struct {
		pred  record.NormalAuthority
		named []record.Hash
	}{
		"not-named":     {pred, []record.Hash{hashOf(t, other)}},
		"none-named":    {pred, nil},
		"not-the-old-A": {authority(nodeC, nodeB, 1), []record.Hash{hashOf(t, authority(nodeC, nodeB, 1))}},
		"later-epoch":   {laterEpoch, []record.Hash{hashOf(t, laterEpoch)}},
		"other-volume":  {otherVolume, []record.Hash{hashOf(t, otherVolume)}},
	} {
		if _, err := r.HistoryBinding(tc.pred, tc.named); !errors.Is(err, ErrBinding) {
			t.Fatalf("%s: %v", name, err)
		}
	}
}
