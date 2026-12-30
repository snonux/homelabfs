package keepstore

import (
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Second review of the cures (ad5), beside docs/spec/Takeover/19-the-successor.md: a takeover can end at each step before I4, and
// the next one makes another authority of the same predecessor. If the first one had kept its evidence already, this store
// refuses that of the second for good. So nobody may call Keep before the activation is in etcd.
func TestReviewRC2TheEvidenceOfAnAttemptThatWasNeverActivated(t *testing.T) {
	disk, err := vfs.NewSimulator(vfs.Config{Seed: 5, DataLoss: vfs.Lose, NamespaceLoss: vfs.Lose})
	if err != nil {
		t.Fatal(err)
	}
	s := openTakeovers(t, disk, Limits{})
	after := func(epoch uint64) origintxn.Takeover {
		return origintxn.Takeover{Predecessors: []record.NormalAuthority{authority(1)}, Successor: authority(epoch), Baseline: record.Hash{3}}
	}
	if err := s.Keep(t.Context(), after(2)); err != nil {
		t.Fatal(err)
	}
	if err := s.Keep(t.Context(), after(3)); !errors.Is(err, ErrDiffer) {
		t.Fatalf("the condition in the review is not needed any more: %v", err)
	}
}
