package selection

import (
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// withoutA has the disks of o1 and o2, and nothing of A. The last grant is o2's and has no choice.
func withoutA(own OwnWrites) *scenario {
	s := newScenario(o1, o2, nodeA)
	s.choose(s.grant(o1), o1, 10, true)
	s.grant(o2)
	s.closed(o1, 3, 1)
	s.closed(o2, 3, 2)
	s.source(holder(o1, 10))
	s.lose(own)
	return s
}

// lose gives A up, with the disks of o1 and o2 as they are now.
func (s *scenario) lose(own OwnWrites) {
	s.disks(o1, o2)
	s.in.Admitted = append(s.in.Admitted, nodeA.Node)
	s.in.Excluded = []record.Launch{nodeA}
	s.in.Frontier.Basis, s.in.Lost = FrontierLostSequencer, &LostSequencer{Node: nodeA.Node, Own: own}
	s.in.Equivalents = []Equivalent{{Missing: nodeA, IssuedThrough: s.in.Frontier.Through, Proof: FrontierLostSequencer}}
}

// The whole disk of its origin proves that a grant has no choice, though A's disk is gone. Any other equivalent for A
// still does not (TestReviewNoAbsenceBehindAnEquivalent).
func TestALostSequencerLeavesNoGrantOpen(t *testing.T) {
	for _, own := range []OwnWrites{OwnNone, OwnUnaccepted} {
		d := Select(withoutA(own).in)
		wantReady(t, d)
		wantSlot(t, d, 1, OutcomeCommit, BasisCommit)
		wantSlot(t, d, 2, OutcomeNoEffect, BasisClosedAbsence)
	}
	s := withoutA(OwnNone)
	s.in.Frontier.Basis, s.in.Equivalents[0].Proof = FrontierSurvey, FrontierSurvey
	wantBlock(t, Select(s.in), ReasonUnknownChoice, 2)
}

func TestWhatALostSequencerNeeds(t *testing.T) {
	for name, c := range map[string]struct {
		change func(*scenario)
		reason Reason
		serial uint64
	}{
		"a word about its clients": {func(s *scenario) { s.in.Lost.Own = OwnUnknown }, ReasonOwnWrites, 0},
		"who it is":                {func(s *scenario) { s.in.Lost = nil }, ReasonUnknownFrontier, 0},
		"its exclusion":            {func(s *scenario) { s.in.Excluded = nil }, ReasonMissingReport, 0},
		"no disk of it":            {func(s *scenario) { s.in.Disks = append(s.in.Disks, Disk{Node: nodeA.Node}) }, ReasonContradiction, 0},
		"the disk of the others":   {func(s *scenario) { s.in.Disks = s.in.Disks[:1] }, ReasonMissingReport, 0},
		"the disk of its origin": {func(s *scenario) {
			s.in.Disks, s.in.Reports, s.in.Excluded = s.in.Disks[:1], s.in.Reports[:1], append(s.in.Excluded, o2)
			s.in.Equivalents = append(s.in.Equivalents, Equivalent{Missing: o2, IssuedThrough: 2, Proof: FrontierSurvey})
		}, ReasonUnknownChoice, 2},
		"the report of its origin": {func(s *scenario) {
			s.in.Disks, s.in.Reports, s.in.Excluded = s.in.Disks[:1], s.in.Reports[:1], append(s.in.Excluded, o2)
			s.in.Equivalents = append(s.in.Equivalents, Equivalent{Missing: o2, IssuedThrough: 2, Proof: FrontierLostSequencer})
		}, ReasonMissingReport, 0},
		"the disk of a node without a grant": {func(s *scenario) {
			s.in.Admitted, s.in.Excluded = append(s.in.Admitted, o3.Node), append(s.in.Excluded, o3)
			s.in.Origins = append(s.in.Origins, o3)
			s.in.Grants, s.in.Frontier.Through = s.in.Grants[:1], 1
			s.in.Reports[1] = CloseReport{record.OriginCloseReport{Origin: o2, Reporter: o2, State: 2}}
			s.in.Equivalents = []Equivalent{{Missing: nodeA, IssuedThrough: 1, Proof: FrontierLostSequencer}, {Missing: o3, IssuedThrough: 1, Proof: FrontierSurvey}}
		}, ReasonMissingReport, 0},
		"a disk without a mark":                 {func(s *scenario) { s.in.Disks[1].Mark = "mark" }, ReasonUnknownChoice, 2},
		"the choice of a slot that is selected": {func(s *scenario) { s.in.Disks[0].Selected = 2 }, ReasonContradiction, 2},
	} {
		t.Run(name, func(t *testing.T) {
			s := withoutA(OwnNone)
			c.change(s)
			wantBlock(t, Select(s.in), c.reason, c.serial)
		})
	}
}

// An own write of A that a disk shows. The word that A had no clients is wrong then; the word that B accepted none leaves
// room for the last grant alone, as long as nothing says more of it.
func TestAnOwnWriteOfALostSequencer(t *testing.T) {
	world := func(own OwnWrites, more func(*scenario, uint64)) Decision {
		s := newScenario(o1, o2, nodeA)
		s.choose(s.grant(o1), o1, 10, true)
		k := s.grant(nodeA)
		s.source(holder(o1, 10), holder(nodeA, 30))
		if more != nil {
			more(s, k)
		}
		s.closed(o1, 3, s.in.Frontier.Through)
		s.closed(o2, 2, 0)
		s.lose(own)
		return Select(s.in)
	}
	d := world(OwnUnaccepted, nil)
	wantReady(t, d)
	wantSlot(t, d, 2, OutcomeNoEffect, BasisClosedAbsence)
	d = world(OwnUnaccepted, func(s *scenario, k uint64) { s.choose(k, nodeA, 20, false) })
	wantReady(t, d)
	wantSlot(t, d, 2, OutcomeNoEffect, BasisDecline)
	wantBlock(t, world(OwnNone, nil), ReasonContradiction, 2)
	for name, more := range map[string]func(*scenario, uint64){
		"a COMMIT":      func(s *scenario, k uint64) { s.choose(k, nodeA, 20, true) },
		"a later grant": func(s *scenario, k uint64) { s.choose(s.grant(o1), o1, 20, true) },
		"a result":      func(s *scenario, k uint64) { s.in.Results = []Result{{Ref: ref(nodeA, 21, 6), Grant: grantRef(k)}} },
		"a selection": func(s *scenario, k uint64) {
			c := s.choose(k, nodeA, 20, false)
			s.in.Selections = []Selection{{Ref: ref(nodeA, 21, record.NormalSelectionKind), Grant: grantRef(k), Choice: c}}
		},
	} {
		t.Run(name, func(t *testing.T) { wantBlock(t, world(OwnUnaccepted, more), ReasonContradiction, 2) })
	}
}

// The next launch of an origin that came back declined what its earlier one left open. A's seal, which gave it the say, is
// gone with A's disk. The grant has no effect either way; but a COMMIT beside it is still a contradiction.
func TestADeclineOfTheNextLaunchWithoutTheSeal(t *testing.T) {
	next := o2
	next.Incarnation[1]++
	world := func(commit bool, committed bool) Input {
		s := newScenario(o1, o2, next, nodeA)
		s.choose(s.grant(o1), o1, 10, true)
		k := s.grant(o2)
		if committed {
			s.choose(k, o2, 12, true)
		}
		s.choose(k, o2, 14, commit)
		c := &s.in.Choices[len(s.in.Choices)-1]
		c.Ref.Creator = next
		s.closed(o1, 3, 1)
		s.closed(o2, 3, 2)
		s.closed(next, 3, 2)
		last := holder(o2, 14)
		last.Last = c.Ref
		s.source(holder(o1, 10), last)
		s.lose(OwnNone)
		return s.in
	}
	d := Select(world(false, false))
	wantReady(t, d)
	wantSlot(t, d, 2, OutcomeNoEffect, BasisDecline)
	wantBlock(t, Select(world(true, false)), ReasonContradiction, 2)
	wantBlock(t, Select(world(false, true)), ReasonContradiction, 2)
	in := world(false, false)
	in.Frontier.Basis, in.Equivalents[0].Proof = FrontierSurvey, FrontierSurvey
	wantBlock(t, Select(in), ReasonContradiction, 2)
}

// All that the partner accepted is in the evidence. Then a choice decides a slot of the sequencer's own as one of another node
// does, also a DECLINE and also below others, and only the last grant can be without one.
func TestTheKeptMemoryOfThePartnerDecides(t *testing.T) {
	world := func(choose func(*scenario, uint64), later bool) Decision {
		s := newScenario(o1, o2, nodeA)
		s.choose(s.grant(o1), o1, 10, true)
		k := s.grant(nodeA)
		s.source(holder(o1, 10), holder(nodeA, 30))
		if choose != nil {
			choose(s, k)
		}
		if later {
			s.choose(s.grant(o1), o1, 20, true)
			s.source(holder(o1, 20))
		}
		s.closed(o1, 3, s.in.Frontier.Through)
		s.closed(o2, 2, 0)
		s.lose(OwnKept)
		return Select(s.in)
	}
	commit, decline := func(s *scenario, k uint64) { s.choose(k, nodeA, 20, true) }, func(s *scenario, k uint64) { s.choose(k, nodeA, 20, false) }
	for _, later := range []bool{false, true} {
		d := world(commit, later)
		wantReady(t, d)
		wantSlot(t, d, 2, OutcomeCommit, BasisCommit)
		d = world(decline, later)
		wantReady(t, d)
		wantSlot(t, d, 2, OutcomeNoEffect, BasisDecline)
	}
	d := world(nil, false)
	wantReady(t, d)
	wantSlot(t, d, 2, OutcomeNoEffect, BasisClosedAbsence)
	wantBlock(t, world(nil, true), ReasonContradiction, 2)
	wantBlock(t, world(func(s *scenario, k uint64) { commit(s, k); s.choose(k, nodeA, 22, false) }, false), ReasonContradiction, 2)
}
