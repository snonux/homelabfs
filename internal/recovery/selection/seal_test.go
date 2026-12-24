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
	end := &s.in.Disks[2].Ends[0]
	end.Through, end.Frames[14] = 16, refHash(o2, 14, record.NormalBarrierKind, "after the loss")
	s.source(replica(o2, o1, 14))
	if d := Select(s.in); d.Ready() || !d.Quarantined() {
		t.Fatalf("the seal has another frame at the number of a copy: %+v", d)
	}
}

// Nobody said anything of the other disks. That is not the same as that they say nothing.
func TestSealWithoutTheOtherDisksIsNoAbsence(t *testing.T) {
	s := k4()
	s.in.Admitted, s.in.Disks = nil, nil
	wantBlock(t, Select(s.in), ReasonUnknownChoice, 4)
}

// An accepted equivalent ends the wait for a report, but what else that disk said of O2 is
// unknown: nothing is absent next to it.
func TestNothingIsAbsentBehindAnEquivalent(t *testing.T) {
	s := k4()
	s.in.Admitted = append(s.in.Admitted, o3.Node)
	s.in.Origins = append(s.in.Origins, o3)
	s.in.Excluded = []record.Launch{o3}
	s.in.Equivalents = []Equivalent{{Missing: o3, IssuedThrough: 4, Proof: FrontierSealedLedger}}
	d := Select(s.in)
	wantBlock(t, d, ReasonUnknownChoice, 4)
	if len(d.Blocks) != 1 {
		t.Fatalf("something else blocks too: %+v", d.Blocks)
	}
}

// Each kind of statement on another disk, against an O2 that sealed up to 12.
func TestStatementsAgainstASeal(t *testing.T) {
	at := func(through uint64, frame *record.NormalRef) func(*scenario) {
		return func(s *scenario) {
			s.in.Disks[1].Statements = []Statement{{Stream: stream(o2), Through: through, Frame: frame}}
		}
	}
	own, other, memory := ref(o2, 12, record.NormalChoiceKind), refHash(o2, 12, record.NormalChoiceKind, "x"), ref(o2, 14, record.NormalGrantKind)
	for name, tc := range map[string]struct {
		change      func(*scenario)
		reason      Reason // none: K4 is NO_EFFECT
		serial      uint64
		quarantined bool
	}{
		"nothing":                 {func(*scenario) {}, "", 0, false},
		"up-to-the-end":           {at(12, &own), "", 0, false},
		"sent-from-memory":        {at(0, &memory), "", 0, false},
		"above-the-end":           {at(13, nil), ReasonContradiction, 0, true},
		"another-frame":           {at(12, &other), ReasonContradiction, 0, true},
		"another-from-memory":     {at(0, &other), ReasonContradiction, 0, true},
		"a-journal-that-is-gone":  {func(s *scenario) { s.in.Disks[2].Ends = nil }, ReasonContradiction, 0, true},
		"the-frame-is-not-shown":  {func(s *scenario) { at(12, &own)(s); delete(s.in.Disks[2].Ends[0].Frames, 12) }, ReasonDoubtfulDisk, 0, false},
		"selected-without-choice": {func(s *scenario) { s.in.Disks[0].Selected = 4 }, ReasonContradiction, 4, true},
		"selected-past-the-front": {func(s *scenario) { s.in.Disks[0].Selected = 5 }, ReasonUnknownFrontier, 5, true},
		"mark-of-loss":            {func(s *scenario) { s.in.Disks[2].Mark = "an end was set aside" }, ReasonDoubtfulDisk, 0, false},
		"mark-elsewhere":          {func(s *scenario) { s.in.Disks[0].Mark = "a book is in doubt" }, ReasonDoubtfulDisk, 0, false},
		"statement-unread":        {func(s *scenario) { s.in.Disks[1].Unread = "I/O error" }, ReasonDoubtfulDisk, 0, false},
		"own-journal-unread":      {func(s *scenario) { at(13, nil)(s); s.in.Disks[2].Unread = "I/O error" }, ReasonDoubtfulDisk, 0, false},
		"selected-and-unread":     {func(s *scenario) { s.in.Disks[0].Selected = 4; s.in.Disks[2].Unread = "I/O error" }, ReasonUnknownChoice, 4, false},
		"no-disk":                 {func(s *scenario) { s.in.Disks = s.in.Disks[1:] }, ReasonMissingReport, 0, false},
		"two-disks-of-one-node":   {func(s *scenario) { s.in.Disks = append(s.in.Disks, s.in.Disks[0]) }, ReasonContradiction, 0, true},
	} {
		t.Run(name, func(t *testing.T) {
			s := k4()
			tc.change(s)
			d := Select(s.in)
			if tc.reason == "" {
				wantReady(t, d)
				wantSlot(t, d, 4, OutcomeNoEffect, BasisClosedAbsence)
				return
			}
			wantBlock(t, d, tc.reason, tc.serial)
			if d.Quarantined() != tc.quarantined {
				t.Fatalf("quarantined %v: %+v", d.Quarantined(), d.Blocks)
			}
		})
	}
}
