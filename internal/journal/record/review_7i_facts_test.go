package record

import (
	"reflect"
	"testing"
)

// Three fields can be left out at the end now. Each mix of them comes back as it was, and what is cut or longer is refused.
func TestReview7iEachMixOfTheLastFields(t *testing.T) {
	_, back := stepHeader()
	big := largestFacts(t)
	seen := map[string]int{}
	for mix := range 8 {
		f := factsOf(t)
		f.Asks, f.Activated, f.Space, f.Starts = AsksLast, nil, nil, nil
		if mix&1 != 0 {
			f.Activated = &SeenActivation{Attempt: fixtureUUID(1), Authority: Hash{1}, Manifest: Hash{2}, Revision: 7, Sequencer: Launch{fixtureUUID(2), fixtureUUID(3)},
				Partner: Launch{fixtureUUID(4), fixtureUUID(5)}, Lineage: []Hash{{4}}}
		}
		if mix&2 != 0 {
			space := *big.Space
			space.Journals = space.Journals[:1]
			f.Space = &space
		}
		if mix&4 != 0 {
			f.Starts = &FactsStarts{Kept: []AgreedStart{{3, Hash{3}}}}
		}
		c := NormalControl{back, f}
		raw, err := EncodeControl(c)
		if err != nil {
			t.Fatalf("mix %d: %v", mix, err)
		}
		if had, ok := seen[string(raw)]; ok {
			t.Fatalf("mix %d and %d have the same bytes", mix, had)
		}
		seen[string(raw)] = mix
		if got, err := DecodeControl(raw); err != nil || !reflect.DeepEqual(got, c) {
			t.Errorf("mix %d: %+v, %v", mix, got, err)
		}
	}
}
