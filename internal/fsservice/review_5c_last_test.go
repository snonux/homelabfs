package fsservice

import (
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// A frame of the right kind on the right sealed stream is not necessarily
// the certificate for the last slot. Update every copy of K together.
func TestConfirm5cEarlierSelectionDoesNotProveTheLastSlot(t *testing.T) {
	_, in, _ := look5cRecovered(t)
	cp := in.Evidence.Checkpoint
	m := &cp.Manifest
	old := m.Cut
	var earlier record.NormalRef
	for _, s := range m.Slots {
		if s.Selection.Stream == old.Certificate.Stream && s.Selection.Sequence < old.Certificate.Sequence {
			earlier = s.Selection
		}
	}
	if earlier.Sequence == 0 {
		t.Fatal("need two selections on the final stream")
	}
	m.Slots[len(m.Slots)-1].Selection = earlier
	m.Cut.Certificate = earlier
	cp.Mixed.Place = m.Cut
	for i := range m.Volumes {
		if m.Volumes[i].Cut == old {
			m.Volumes[i].Cut = m.Cut
		}
	}
	if _, err := record.EncodeMixedClosureCheckpoint(*cp); err != nil {
		t.Fatal(err)
	}
	if _, err := RecoverTransactions(t.Context(), in); err == nil {
		t.Fatalf("slot %d took earlier certificate %d instead of %d", old.Slot.Serial, earlier.Sequence, old.Certificate.Sequence)
	}
}

func TestConfirm5cKeepsExactAnswerAndResult(t *testing.T) {
	_, in, _ := look5cRecovered(t)
	raw, err := record.EncodeMixedClosureCheckpoint(*in.Evidence.Checkpoint)
	if err != nil {
		t.Fatal(err)
	}
	for name, edit := range map[string]func(*testing.T, *record.MixedClosureCheckpoint){
		"changed reply": func(_ *testing.T, c *record.MixedClosureCheckpoint) {
			c.Mixed.Answers[0].Outcome.Generation++
		},
		"another result": func(t *testing.T, c *record.MixedClosureCheckpoint) {
			s := c.Manifest.Slots
			if s[0].Result == nil || s[len(s)-1].Result == nil {
				t.Fatal("need two completed slots")
			}
			s[len(s)-1].Result = s[0].Result
		},
	} {
		t.Run(name, func(t *testing.T) {
			cp, err := record.DecodeMixedClosureCheckpoint(raw)
			if err != nil {
				t.Fatal(err)
			}
			edit(t, &cp)
			if _, err := record.EncodeMixedClosureCheckpoint(cp); err != nil {
				t.Fatal(err)
			}
			in.Evidence.Checkpoint = &cp
			if _, err := RecoverTransactions(t.Context(), in); err == nil {
				t.Fatal("changed checkpoint accepted")
			}
		})
	}
}
