package closure

import (
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// Takeover part 2, fragment rule: who builds a selection on a fragment by another launch
// needs the seal that permits it. A checkpoint has none, and before the codec was widened
// no such frame decoded, so its frame check never asked.
func TestReviewVerifyFramesForeignFragment(t *testing.T) {
	_, m, frames := capturedTwoSlots(t)
	other := record.Launch{Node: m.Slots[1].Fragment.Creator.Node, Incarnation: simID(0x77)}
	s := &m.Slots[1]
	raw := frames[s.Fragment]
	r, err := record.DecodeNormal(raw)
	if err != nil {
		t.Fatal(err)
	}
	r.Creator, r.Sequence = other, r.Sequence+1000
	if _, err := record.EncodeNormal(r); err != nil {
		t.Skipf("the codec refuses it, as before: %v", err)
	}
	fragment := fork(t, frames, s.Fragment, func(r *record.NormalRecord) { r.Creator = other })
	choice := fork(t, frames, s.Choice, func(r *record.NormalRecord) {
		p := r.Payload.(record.OriginChoice)
		p.Fragment = []record.NormalRef{fragment}
		r.Creator, r.Payload = other, p
	})
	selection := fork(t, frames, s.Selection, func(r *record.NormalRecord) {
		p := r.Payload.(record.SlotSelection)
		p.Choice = choice
		r.Payload = p
	})
	s.Fragment, s.Choice, s.Selection, s.Result = fragment, choice, selection, nil
	if err := VerifyFrames(m, frames, nil); err == nil {
		t.Fatal("a slot on a COMMIT and a fragment by a launch that was never granted it")
	}
}

func simID(b byte) record.UUID { return id(b) }
