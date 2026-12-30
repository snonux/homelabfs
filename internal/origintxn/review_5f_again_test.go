package origintxn

import (
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// Second look at r15 slice 5f. What the text lists as proven by no recovery (part 10, item 7, 5f)
// is not all: Evidence, the Pins of a listed stream, and the journal of a listed stream that is
// empty are taken as they come, too. A trim must not trust them either.
func TestReview5fAgainWhatElseNoRecoveryProves(t *testing.T) {
	_, in := mixedRecover(t, review5fWorld(t, 2))
	good, _ := review5fAt(t, 1)
	in.CheckpointInside = true
	for name, edit := range map[string]func(*record.ClosureCheckpoint) bool{
		"evidence": func(m *record.ClosureCheckpoint) bool { m.Evidence = []byte("anything"); return true },
		"pins": func(m *record.ClosureCheckpoint) bool {
			m.Pins = []record.RetentionPin{{Stream: m.Sources[0].Stream, From: 3, Category: 1}}
			return true
		},
		"the journal of an empty stream": func(m *record.ClosureCheckpoint) bool {
			for i := range m.Sources {
				if m.Sources[i].Through == 0 {
					m.Sources[i].Stream.Journal[15] ^= 1
					return true
				}
			}
			return false
		},
	} {
		c := good
		c.Manifest.Sources = slices.Clone(good.Manifest.Sources)
		if !edit(&c.Manifest) {
			t.Errorf("%s: nothing to change", name)
			continue
		}
		in.Checkpoint = &c
		_, err := Recover(in)
		t.Logf("%s: %v", name, err)
	}
}
