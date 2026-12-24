package hostreg_test

import (
	"errors"
	"os"
	"testing"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/emergency/hostreg"
	"git.buetow.org/homelabfs/internal/emergency/hostreg/hostregtest"
	"git.buetow.org/homelabfs/internal/fsapi"
)

// Finding 2 of the review of ad5-promise-sync, cb1d14ce (REVIEW-ad5-promise-sync.md): the boot witness. A boot whose witness
// is on disk already writes and syncs nothing, so it acts on one that an ended process renamed and did not sync.
// The hook refuses every step of a write: the second boot does not reach one. (The missing sync itself is read
// from the code: Boot calls WriteWitness only for a changed witness, and ReadWitness syncs nothing.)
func TestReviewPSyncShowsAnEqualWitnessIsNotSettled(t *testing.T) {
	f := hostregtest.New(t)
	f.Enroll()
	self := cluster.Identity{Cluster: fsapi.UUID(hostregtest.ID(1)), Node: fsapi.UUID(f.Designated()), Incarnation: fsapi.UUID(hostregtest.ID(0x71))}
	boot := func() error {
		in, err := hostreg.Open(t.Context(), f.Binding, f.Policy)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = in.Close() }()
		_, err = in.Boot(t.Context(), self, hostregtest.UUIDString(hostregtest.ID(0x72)),
			fixedGuard{Revision: 1, SHA256: hostregtest.Hash(0x9a)}, uint32(os.Geteuid()))
		return err
	}
	if err := boot(); err != nil {
		t.Fatal(err)
	}
	steps := 0
	defer hostreg.SetWitnessHook(func(string) error { steps++; return errors.New("no write works") })()
	if err := boot(); err != nil || steps != 0 {
		t.Fatalf("cured; turn this test round: %d steps, %v", steps, err)
	}
}
