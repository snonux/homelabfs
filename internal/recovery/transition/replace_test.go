package transition

import "testing"

// A new partner beside a sequencer that stays is a trigger of a takeover, and in a manifest it is one that a reader of before knows.
func TestTriggerReplace(t *testing.T) {
	for _, x := range []struct {
		t        Trigger
		takeover bool
		manifest uint8
	}{{TriggerSequencer, true, 1}, {TriggerPartner, false, 2}, {TriggerCold, true, 3}, {TriggerReplace, true, 2}} {
		if x.t.OfTakeover() != x.takeover || x.t.ofManifest() != x.manifest {
			t.Errorf("trigger %d: %v, %d in a manifest", x.t, x.t.OfTakeover(), x.t.ofManifest())
		}
	}
}
