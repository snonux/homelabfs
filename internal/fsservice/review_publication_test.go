package fsservice

import (
	"errors"
	"reflect"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/storage"
	"git.buetow.org/homelabfs/internal/txconformance"
)

// The logical view takes the planned operation. Recovery sees the same
// mutation after it has passed through the journal codec.
func TestReviewPublishedCreate(t *testing.T) {
	f := newLogicalFixture(t)
	p := f.plan(logicalCred(), fsapi.Command{Operation: fsapi.Create, Parent: f.local.c.Storage.Root, Name: "review", Mode: 0o640, Flags: fsapi.OpenFlags{Access: fsapi.ReadWrite, Create: true, Exclusive: true}})
	evidence := f.commit(p, uid(11))
	state, err := f.view.CheckpointState(t.Context(), *f.view.Frontiers().Visible)
	if err != nil {
		t.Fatal(err)
	}
	result, err := record.DecodeNormal(evidence.Result)
	if err != nil {
		t.Fatal(err)
	}
	ref := result.Payload.(record.NormalResult).Grant
	decoded, err := record.DecodeNormal(f.verifier.retained[ref])
	if err != nil {
		t.Fatal(err)
	}
	grant := decoded.Payload.(record.NormalGrant)
	w := &origintxn.OwnWrite{Operation: grant.Operation, Volume: grant.Origin.Volume, Commit: true, Mutation: grant.Mutation, Serial: grant.Slot.Serial, Grant: ref, Origin: grant.OriginLaunch}
	h := TransactionHistory{images: slices.Clone(f.config.Baseline)}
	in := TransactionRecovery{MaxBytes: f.config.Limits.MaxSnapshotBytes}
	if err := h.replayEffects(t.Context(), in, []origintxn.Effect{{Other: w}}, publishedReplay); err != nil {
		t.Fatal(err)
	}
	got := h.images[0].Image.Receipts
	want := state.Versions[0].Images[0].Image.Receipts
	if !slices.Equal(got, want) {
		t.Fatalf("published CREATE receipt %x, replay %x", want[len(want)-1].SHA256, got[len(got)-1].SHA256)
	}
}

// Reuse the same source and destination parent, then move a symlink.
func TestReviewPublishedSequence(t *testing.T) {
	f := openTx(t, nil, nil)
	for i, name := range []string{"t/one", "t/two", "t/renamed"} {
		op, from := fsapi.Link, one("d/f")
		if i == 2 {
			op, from = fsapi.Rename, one("d/s")
		}
		req := f.request(uint64(i+1), op, from, two(name), txconformance.User, nil)
		if got := wait(t, f.Execute(req)); got.State != fsapi.Committed {
			t.Fatalf("%s: %+v", name, got)
		}
	}
	f.idle()
	state, err := f.view.CheckpointState(t.Context(), *f.view.Frontiers().Visible)
	if err != nil {
		t.Fatal(err)
	}
	in := firstCheckpoint(t, f)
	control, err := RecoverTransactions(t.Context(), in)
	if err != nil {
		t.Fatal(err)
	}
	in.Captured, in.Offered = in.Offered, nil
	if _, err := RecoverTransactions(t.Context(), in); !errors.Is(err, fsapi.Stale) {
		t.Errorf("successor receipts passed as originals: %v", err)
	}
	in.Captured = slices.Clone(state.Versions[0].Images)
	slices.Reverse(in.Captured)
	got, err := RecoverTransactions(t.Context(), in)
	if err != nil || !reflect.DeepEqual(got.Images(), control.Images()) {
		t.Fatalf("replayed sequence differs: %v", err)
	}
	reviewPublishedDamage(t, in)
}

func reviewPublishedDamage(t *testing.T, in TransactionRecovery) {
	t.Helper()
	bad := in
	bad.Captured = slices.Clone(in.Captured)
	bad.Captured[0] = bad.Captured[1]
	if _, err := RecoverTransactions(t.Context(), bad); !errors.Is(err, fsapi.Stale) {
		t.Errorf("duplicate volume: %v", err)
	}
	for i, s := range in.Captured {
		for j, data := range s.Data {
			if len(data) == 0 {
				continue
			}
			s.Data = slices.Clone(s.Data)
			s.Data[j] = slices.Clone(data)
			s.Data[j][0] ^= 1
			s.Image = storage.CopyImage(s.Image)
			s.Image.Payloads[j].SHA256 = storage.PayloadDigest(s.Data[j])
			if err := storage.ValidateSnapshot(s, in.Limits, in.MaxBytes); err != nil {
				t.Fatal(err)
			}
			in.Captured[i] = s
			if _, err := RecoverTransactions(t.Context(), in); !errors.Is(err, fsapi.Stale) {
				t.Errorf("rewritten self-consistent payload: %v", err)
			}
			return
		}
	}
	t.Fatal("no payload to check")
}
