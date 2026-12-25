package logicalview_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/logicalview"
)

// Review of r15 slice 4d-3, attacks 4 and 6: the view now that ClaimTransactionOrder is
// gone, and what a daemon with everything off does differently.

// lookRecoveryBefore is the hash of the recovery state that this very sequence of ordinary
// writes leaves in the build before the slice (e146ebd7), taken by this reviewer in a
// worktree of its own: a published write, a selected one, and a third as a candidate.
const lookRecoveryBefore = "65ca78c59c5807b6c79bb2d6e9a2e95b8df843a987f73c49a33d77f0d0efe6ab"

func lookOrdinaryState(t *testing.T) (*viewFixture, []byte) {
	t.Helper()
	f := newViewFixture(t)
	if err := f.view.Publish(t.Context(), f.selectStage(t, f.stage(t, 60, []byte("one")))); err != nil {
		t.Fatal(err)
	}
	return f, recoveryBytes(t, f.view)
}

// Attack 6: the ordinary path writes the same recovery state, to the byte, as before the
// slice: no mark, no new field.
func TestLook4d3TheOrdinaryRecoveryStateIsAsBefore(t *testing.T) {
	_, raw := lookOrdinaryState(t)
	sum := sha256.Sum256(raw)
	got := hex.EncodeToString(sum[:])
	t.Logf("%d bytes, %s", len(raw), got)
	if bytes.Contains(raw, []byte("TransactionOrder")) {
		t.Fatal("the state names the old mark")
	}
	if got != lookRecoveryBefore {
		t.Fatalf("the recovery state differs from that of the build before the slice: %s", got)
	}
}

// Attack 4: a saved state with the old mark. No daemon ever wrote one (only the service
// claimed the order, and no program builds it), so to refuse it is the safe answer. It is
// refused whatever else it holds, before anything of it is taken, with the mark written
// as an old build wrote it, and the view of the same disk without the mark still opens.
func TestLook4d3ASavedStateWithTheOldMark(t *testing.T) {
	_, raw := lookOrdinaryState(t)
	config, _, _ := viewConfig(t)
	marked := append(bytes.TrimSuffix(bytes.Clone(raw), []byte("}\n")), `,"TransactionOrder":true}`+"\n"...)
	if _, err := logicalview.Restore(t.Context(), config, bytes.NewReader(marked), []byte("proof")); !errors.Is(err, fsapi.Unsupported) {
		t.Fatalf("a state with the mark and an ordinary slot: %v", err)
	}
	config, _, _ = viewConfig(t)
	restored, err := logicalview.Restore(t.Context(), config, bytes.NewReader(raw), []byte("proof"))
	if err != nil {
		t.Fatalf("the same state without the mark: %v", err)
	}
	// and the restored view, which has an ordinary slot, takes a transaction
	if _, err := restored.ReserveTransaction(t.Context(), uid(71)); err != nil {
		t.Fatalf("a reservation in the restored view: %v", err)
	}
}
