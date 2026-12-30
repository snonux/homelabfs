package normalnode

import (
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// Behind a takeover a missing copy says nothing if the node that has no role in the authority is its origin, or is the one that lacks it.
// Under a first authority every node serves, so every copy counts.
func TestAMissingCopyOfANodeWithoutARole(t *testing.T) {
	a := newPartnerWorld(t).authority
	seq, partner := a.Sequencer.Node, a.OwnerPartner.Node
	third := a.Admitted[slices.IndexFunc(a.Admitted, func(n record.UUID) bool { return n != seq && n != partner })]
	lacks := func(a record.NormalAuthority, self record.UUID) (out []record.UUID) {
		for _, s := range withoutCopy(a, self, map[record.UUID]bool{self: true}) {
			out = append(out, s.stream.Origin)
		}
		return out
	}
	for _, self := range a.Admitted {
		if got := lacks(a, self); len(got) != 2 || slices.Contains(got, self) {
			t.Errorf("under the first authority %v lacks %v", self, got)
		}
	}
	a.ManifestVersion = 2
	if got := lacks(a, partner); !slices.Equal(got, []record.UUID{seq}) {
		t.Errorf("the partner lacks %v", got)
	}
	if got := lacks(a, seq); !slices.Equal(got, []record.UUID{partner}) {
		t.Errorf("the sequencer lacks %v", got)
	}
	if got := lacks(a, third); len(got) != 0 {
		t.Errorf("the node that only keeps copies lacks %v", got)
	}
}
