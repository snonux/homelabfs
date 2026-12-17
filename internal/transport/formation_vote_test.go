package transport

import (
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// z45 review item 7: FORMATION_VOTE (control kind 11) is Control class: it
// encodes and decodes there and the encoder refuses it on Live and Bulk.
func TestFormationVoteControlClass(t *testing.T) {
	v := record.FormationVote{Formation: uid(50), Manifest: record.Hash{7}, Phase: record.FormationPrepared}
	f, _ := controlFrame(t, NormalControl, Control, v)
	wire, err := EncodeNormalFrame(f, 4096, runtimeCapability)
	if err != nil {
		t.Fatalf("vote on the control class: %v", err)
	}
	if _, err := DecodeNormalFrame(wire, 4096, runtimeCapability); err != nil {
		t.Fatalf("decode: %v", err)
	}
	for _, class := range []Class{Live, Bulk} {
		bad := f
		bad.Class = class
		if _, err := EncodeNormalFrame(bad, 4096, runtimeCapability); err == nil {
			t.Fatalf("vote encoded on class %d", class)
		}
	}
}
