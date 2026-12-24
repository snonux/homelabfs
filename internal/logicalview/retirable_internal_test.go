package logicalview

import (
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// A claim without evidence below the cut is not finished, and then nothing goes. The planner
// never makes that state; a caller that got the claim would look at evidence that is not there.
func TestRetirableNotWithAnOpenClaim(t *testing.T) {
	cut := record.SelectedRef{Slot: record.OrderedSlot{Serial: 2}}
	s := &Store{versions: []*version{{cut: &cut}}, claims: map[fsapi.UUID]Claim{
		{1}: {Stage: Stage{Slot: record.OrderedSlot{Serial: 1}}},
	}}
	if claims, _, ok := s.Retirable(cut); ok {
		t.Fatal(claims)
	}
}
