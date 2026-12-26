package fsservice

import (
	"errors"
	"reflect"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// Use the original COMPLETE publication. The later RESULT adds an answer
// to the checkpoint but does not publish a second image.
func capturedMove(t *testing.T) TransactionRecovery {
	t.Helper()
	f := openTx(t, nil, nil)
	if got := wait(t, f.Execute(f.move())); got.State != fsapi.Committed {
		t.Fatal(got)
	}
	f.idle()
	cut := f.view.Frontiers().Visible
	if cut == nil {
		t.Fatal("no published transaction")
	}
	state, err := f.view.CheckpointState(t.Context(), *cut)
	if err != nil {
		t.Fatal(err)
	}
	in := firstCheckpoint(t, f)
	if cut.Slot.Serial >= in.Evidence.Checkpoint.Manifest.Cut.Slot.Serial {
		t.Fatal("expected a result after the publication")
	}
	in.Captured = state.Versions[0].Images
	return in
}

func TestCapturedCheckpointImages(t *testing.T) {
	in := capturedMove(t)
	want := in
	want.Captured = nil
	control, err := RecoverTransactions(t.Context(), want)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := RecoverTransactions(t.Context(), in); !errors.Is(err, fsapi.Invalid) {
		t.Errorf("two bases: %v", err)
	}
	in.Offered = nil
	got, err := RecoverTransactions(t.Context(), in)
	if err != nil || !reflect.DeepEqual(got.Images(), control.Images()) {
		t.Fatalf("captured and projected recovery differ: %v", err)
	}
	missing := in
	missing.Evidence.Checkpoint = nil
	if _, err := RecoverTransactions(t.Context(), missing); !errors.Is(err, fsapi.Unsupported) {
		t.Errorf("captured without proof: %v", err)
	}
	in.Captured = slices.Clone(in.Captured)
	for i, s := range in.Captured {
		if len(s.Image.Receipts) == 0 {
			continue
		}
		in.Captured[i].Image.Receipts = slices.Clone(s.Image.Receipts)
		in.Captured[i].Image.Receipts[0].SHA256[0] ^= 1
		if _, err := RecoverTransactions(t.Context(), in); !errors.Is(err, fsapi.Stale) {
			t.Errorf("changed original receipt: %v", err)
		}
		return
	}
	t.Fatal("no published receipt")
}
