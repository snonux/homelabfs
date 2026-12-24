package selection

import (
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// F1 of the review of the takeover design: O2 synced COMMIT for K4 at 14 and its client
// has the answer. Then O2's disk lost its end or was set back, and O2 seals what is left.
// Another node still holds O2's stream up to 14. An acknowledged write never becomes
// NO_EFFECT.
func TestSealBelowACopyIsNoAbsence(t *testing.T) {
	s := k4()
	s.source(replica(o2, o1, 14))
	if d := Select(s.in); d.Ready() || !d.Quarantined() {
		t.Fatalf("the seal ends below a copy: %+v", d)
	}
}

// The second half of it: after the loss O2 went on and wrote other frames, up to 16.
// The number is high enough, the frame at 14 is another one.
func TestSealWithAnotherFrameIsNoAbsence(t *testing.T) {
	s := k4()
	other := holder(o2, 16)
	other.Last = refHash(o2, 14, record.NormalBarrierKind, "after the loss")
	s.source(other, replica(o2, o1, 14))
	if d := Select(s.in); d.Ready() || !d.Quarantined() {
		t.Fatalf("the seal has another frame at the number of a copy: %+v", d)
	}
}

// Nobody said anything of the other disks. That is not the same as that they say nothing.
func TestSealWithoutTheOtherDisksIsNoAbsence(t *testing.T) {
	if d := Select(k4().in); d.Ready() {
		t.Fatalf("NO_EFFECT by the word of the origin alone: %+v", d.Cut)
	}
}
