package normalnode

import (
	"context"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/replication/receiver"
)

// Publish two more operations after the checkpoint, then install the
// checkpoint on B. The separate view frontier comes from A under its gate.
func bootstrapFixture(t *testing.T, seed uint64) (*coveredWorld, *receiver.Receiver, receiver.RestoreInput) {
	t.Helper()
	w, b, own, _, _ := review4m5PinWorld(t, seed)
	w.writes(roleC, "after1")
	w.writes(roleC, "after2")
	r, in := bootstrapInput(t, w, b, own, 3)
	return w, r, in
}

// bootstrapInput installs A's checkpoint at slot cut on B and gives the two
// publications after it. ended are journals of earlier lifetimes of C.
func bootstrapInput(t *testing.T, w *coveredWorld, b *Replication, own *gcDisk, cut uint64, ended ...endedJournal) (*receiver.Receiver, receiver.RestoreInput) {
	t.Helper()
	ctx := t.Context()
	w.net.settle()
	top := w.closureOfA().view.Frontiers().Visible
	if top == nil || top.Slot.Serial != cut+2 {
		t.Fatal("need two publications after the checkpoint")
	}
	tail := logicalview.PublishedSuffix{Through: *top, Claims: w.everyClaim()[cut:]}
	if err := writePoliciesOnA(t, w); err != nil {
		t.Fatal(err)
	}
	r := readyB(t, w, b, own).round.receiver
	for _, j := range ended {
		for _, frame := range j.frames {
			if _, err := r.Ingest(ctx, j.launch.Node, frame); err != nil {
				t.Fatal(err)
			}
		}
	}
	copyJournalsTo(t, w, r)
	h, m, err := storeHolder(ctx, w.disk, w.authority)
	if err != nil || h == nil || m.Cut.Slot.Serial != cut {
		t.Fatalf("need a checkpoint at slot %d: %v", cut, err)
	}
	capacity := replicaCapacity{authority: m.Authority, digest: record.Hash{1}}
	raw, d, err := policyForSelf(ctx, r, w.authority, b.local.Node, capacity)
	if err != nil || d != h.Checkpoint() {
		t.Fatal("policy for another checkpoint", err)
	}
	rs := receiver.Resync{Policy: raw, Holders: []receiver.StageSource{h}}
	if _, err := r.AdvanceResync(ctx, rs); err != nil {
		t.Fatal(err)
	}
	in := restoreSettings(t, roomCheckFixture{b: b, rs: rs})
	in.Published = &tail
	in.Frames = w.closureOfA().frames
	return r, in
}

func TestBootstrapPublishedReplica(t *testing.T) {
	w, r, in := bootstrapFixture(t, 6481)
	s, err := BootstrapReplica(t.Context(), r, in)
	if err != nil {
		t.Fatal(err)
	}
	w.sameAsA(s)
	want := in.Published.Through
	if end := s.Frontiers().Visible; end == nil || *end != want || len(s.Claims()) != 2 {
		t.Fatal("lost published claims")
	}
	if err := s.MarkBacking(t.Context(), want, false, []byte("installed")); err != nil {
		t.Fatal(err)
	}
	if err := s.MarkBacking(t.Context(), want, true, []byte("durable")); err != nil {
		t.Fatal(err)
	}
	var ids []record.UUID
	for _, c := range s.Claims() {
		ids = append(ids, c.Stage.Claim)
	}
	if err := s.Retire(t.Context(), want, ids, []byte("retired")); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestBootstrapPublishedReplicaRefusesPartial(t *testing.T) {
	_, r, in := bootstrapFixture(t, 6482)
	for _, name := range []string{"unknown", "gap", "truncated", "last", "stage", "proof", "result", "duplicate"} {
		t.Run(name, func(t *testing.T) {
			tail := *in.Published
			tail.Claims = slices.Clone(tail.Claims)
			bad := in
			bad.Published = &tail
			c := &tail.Claims[1]
			evidence := *c.Evidence
			c.Evidence = &evidence
			switch name {
			case "unknown":
				bad.Published = nil
			case "gap":
				tail.Claims = tail.Claims[1:]
			case "truncated":
				tail.Claims = tail.Claims[:1]
			case "last":
				tail.Through.Certificate.SHA256[0] ^= 1
			case "stage":
				c.Stage.Intent = []byte("changed")
			case "proof":
				evidence.Proof = tail.Claims[0].Evidence.Proof
			case "result":
				evidence.Result = tail.Claims[0].Evidence.Result
			case "duplicate":
				*c = tail.Claims[0]
			}
			rejectBootstrap(t, r, bad)
		})
	}
}

func rejectBootstrap(t *testing.T, r *receiver.Receiver, in receiver.RestoreInput) {
	t.Helper()
	// A leaked reservation in another case must not cause a refusal here.
	in.View.Budget = viewBudget(t)
	before := in.View.Budget.Usage()
	s, err := BootstrapReplica(t.Context(), r, in)
	if err == nil || s != nil || before != in.View.Budget.Usage() {
		t.Fatal("partial output or leaked reservation", err)
	}
}

func TestBootstrapPublishedReplicaAtCut(t *testing.T) {
	f := reviewRoomSetup(t, 6484)
	ctx := t.Context()
	if _, err := f.r.AdvanceResync(ctx, f.rs); err != nil {
		t.Fatal(err)
	}
	_, m, ok, err := receiver.InstalledManifest(ctx, f.own, *f.b.authority)
	if !ok || err != nil {
		t.Fatal(ok, err)
	}
	in := restoreSettings(t, f)
	in.Published = &logicalview.PublishedSuffix{Through: m.Cut}
	before := in.View.Budget.Usage()
	s, err := BootstrapReplica(ctx, f.r, in)
	if err != nil {
		t.Fatal(err)
	}
	if end := s.Frontiers().Visible; end == nil || *end != m.Cut || len(s.Claims()) != 0 {
		t.Fatal("an empty suffix moved the view")
	}
	if err := s.Close(); err != nil || before != in.View.Budget.Usage() {
		t.Fatal("checkpoint view did not close", err)
	}
	in.Published.Through.Certificate.SHA256[0] ^= 1
	rejectBootstrap(t, f.r, in)
}

type rejectLastPublication struct{ called bool }

func (v *rejectLastPublication) Check(ctx context.Context, c logicalview.Check) error {
	if c.Phase == logicalview.Publication && c.Stage.Slot.Serial == 5 {
		v.called = true
		return context.Canceled
	}
	return ctx.Err()
}
func TestBootstrapPublishedReplicaAborted(t *testing.T) {
	_, r, in := bootstrapFixture(t, 6483)
	v := &rejectLastPublication{}
	in.View.Verifier = v
	rejectBootstrap(t, r, in)
	if !v.called {
		t.Fatal("stopped before the last publication")
	}
}
