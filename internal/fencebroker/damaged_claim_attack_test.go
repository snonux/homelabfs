package fencebroker

import (
	"crypto/sha256"
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// Finding Q2: two COMPLETED operations of two guests name the same damaged proof. No broker writes that, so one state is wrong, and
// nobody knows which. Only the guest of the first operation in the list is refused. When this fails the gap is
// closed: turn it round.
func TestKnownGapTwoOperationsClaimOneDamagedProof(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.exec.exitAfter = 0
	first := encode(t, request(t, 0, 1))
	ref := mustComplete(t, r, first).Ref
	second := encode(t, request(t, 1, 2))
	mustComplete(t, r, second)
	d := record.Hash(sha256.Sum256(second))
	st, err := readState(r.store, d)
	if err != nil {
		t.Fatal(err)
	}
	st.Attestation = ref
	raw, err := encodeState(st)
	if err != nil {
		t.Fatal(err)
	}
	r.setFile(statePath(d), raw)
	r.setFile(attestPath(ref), []byte("x"))
	refused := 0
	for _, vm := range []record.UUID{uid(0x10), uid(0x11)} {
		if err := CheckRecords(r.store, vm); errors.Is(err, ErrDamagedProof) {
			refused++
		}
	}
	if refused != 1 {
		t.Errorf("%d guests refused: the gap is closed", refused)
	}
	if err := CheckRecords(r.store, uid(0x12)); err != nil {
		t.Errorf("the third guest: %v", err)
	}
}
