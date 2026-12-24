package daemoncli

import (
	"os"
	"path/filepath"
	"testing"

	"git.buetow.org/homelabfs/internal/admin/emergencyadmin"
	"git.buetow.org/homelabfs/internal/emergency/hostreg"
	"git.buetow.org/homelabfs/internal/emergency/hostreg/hostregtest"
)

// Review of ad5-promise-sync, cb1d14ce (REVIEW-ad5-promise-sync.md), finding 1. The place that was missed: the record of a
// consumed approval. A process ends after it wrote the record under its final name and before it synced the
// directory. The next one reads it and admits a resume on it, writing nothing; the effect runs. The power cut
// takes the record away, and the same approval is good for another apply.
func TestReviewPSyncShowsAnApprovalUsedTwice(t *testing.T) {
	r := newApplyRig(t)
	dir := filepath.Join(r.f.Binding.Witness, hostreg.ReplayDir)
	ordinal := filepath.Join(dir, hostreg.ReplayOrdinal)
	before, err := os.ReadFile(ordinal)
	if err != nil {
		t.Fatal(err)
	}
	approval := r.approval(0x21, "7", nil)
	if _, err := r.apply(r.start(), approval); err != nil || r.effects != 1 {
		t.Fatal(r.effects, err)
	}
	r.effects = 0
	// What the first process left if it ended before the sync: the record, and the old ORDINAL.
	if err := os.WriteFile(ordinal, before, 0o600); err != nil {
		t.Fatal(err)
	}

	// The daemon has no way to a resume yet (its request takes no plan, and no effect is wired), so this asks the guard.
	if err := r.start().apply.guard.Admit(emergencyadmin.OpEmergencyResume, r.plan, approval, r.now); err != nil {
		t.Fatalf("the resume: %v", err)
	}
	if now, err := os.ReadFile(ordinal); err != nil || string(now) != string(before) {
		t.Fatalf("the resume wrote something; turn this test round: %q %v", now, err)
	}

	// The power cut takes the name that nobody synced.
	if err := os.Remove(filepath.Join(dir, hostregtest.UUIDString(hostregtest.ID(0x21)))); err != nil {
		t.Fatal(err)
	}
	if _, err := r.apply(r.start(), approval); err != nil || r.effects != 1 {
		t.Fatalf("the consumed approval, applied once more: %d effects, %v", r.effects, err)
	}
}
