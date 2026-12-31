package selection

import (
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// withoutB has the reports of A and of o1, and nothing of o2, which was the owner partner. Slot 1 is o1's and slot 2 is o2's, both
// selected. more adds what comes behind them.
func withoutB(more func(*scenario)) *scenario {
	s := newScenario(o1, o2, nodeA)
	for _, o := range []record.Launch{o1, o2} {
		k := s.grant(o)
		s.selects(k, s.choose(k, o, 10, true))
	}
	s.source(holder(o1, 10), replica(o2, nodeA, 10))
	if more != nil {
		more(s)
	}
	s.closed(o1, 3, s.in.Frontier.Through)
	s.closed(nodeA, 3, s.in.Frontier.Through)
	s.disks(nodeA, o1)
	s.in.Admitted = append(s.in.Admitted, o2.Node)
	s.in.Disks[0].Selected = uint64(len(s.in.Selections))
	s.in.Excluded = []record.Launch{o2}
	s.in.Frontier.Basis, s.in.LostPartner = FrontierLostPartner, &o2.Node
	s.in.Equivalents = []Equivalent{{Missing: o2, IssuedThrough: s.in.Frontier.Through, Proof: FrontierLostPartner}}
	return s
}

// selects is the certificate of A for the slot k.
func (s *scenario) selects(k uint64, choice record.NormalRef) {
	s.in.Selections = append(s.in.Selections, Selection{Ref: ref(nodeA, 100+k, record.NormalSelectionKind), Grant: grantRef(k), Choice: choice, Commit: true})
}

func TestALostPartnerLeavesNoGrantOpen(t *testing.T) {
	d := Select(withoutB(nil).in)
	wantReady(t, d)
	wantSlot(t, d, 2, OutcomeCommit, BasisSelected)
	for name, c := range map[string]struct {
		more    func(*scenario)
		outcome Outcome
		basis   Basis
	}{
		"nobody has a choice":      {func(s *scenario) { s.grant(o2) }, OutcomeNoEffect, BasisClosedAbsence},
		"a COMMIT came to another": {func(s *scenario) { s.choose(s.grant(o2), o2, 12, true); s.source(replica(o2, o1, 12)) }, OutcomeCommit, BasisCommit},
		"a DECLINE came to one":    {func(s *scenario) { s.choose(s.grant(o2), o2, 12, false); s.source(replica(o2, o1, 12)) }, OutcomeNoEffect, BasisDecline},
		"the open one is o1's":     {func(s *scenario) { s.grant(o1) }, OutcomeNoEffect, BasisClosedAbsence},
	} {
		t.Run(name, func(t *testing.T) {
			d := Select(withoutB(c.more).in)
			wantReady(t, d)
			wantSlot(t, d, 3, c.outcome, c.basis)
		})
	}
}

// Whatever the proof stands on is needed.
func TestWhatALostPartnerNeeds(t *testing.T) {
	open := func(s *scenario) { s.grant(o2) }
	drop := func(s *scenario, o record.Launch) {
		for i, r := range s.in.Reports {
			if r.Coverage().Origin == o {
				s.in.Reports = append(s.in.Reports[:i:i], s.in.Reports[i+1:]...)
				return
			}
		}
	}
	for name, c := range map[string]struct {
		change func(*scenario)
		reason Reason
		serial uint64
	}{
		"who it is":                        {func(s *scenario) { s.in.LostPartner = nil }, ReasonUnknownFrontier, 0},
		"its exclusion":                    {func(s *scenario) { s.in.Excluded = nil }, ReasonMissingReport, 0},
		"its equivalent":                   {func(s *scenario) { s.in.Equivalents = nil }, ReasonMissingReport, 0},
		"an equivalent of its own kind":    {func(s *scenario) { s.in.Equivalents[0].Proof = FrontierLostSequencer }, ReasonMissingReport, 0},
		"no disk of it":                    {func(s *scenario) { s.in.Disks = append(s.in.Disks, Disk{Node: o2.Node}) }, ReasonContradiction, 0},
		"the disk of the sequencer":        {func(s *scenario) { s.in.Disks = s.in.Disks[1:] }, ReasonMissingReport, 0},
		"the disk of the third node":       {func(s *scenario) { s.in.Disks = s.in.Disks[:1] }, ReasonMissingReport, 0},
		"the report of the sequencer":      {func(s *scenario) { drop(s, nodeA) }, ReasonUnknownFrontier, 3},
		"a sequencer that is another one":  {func(s *scenario) { s.in.LostPartner = &nodeA.Node }, ReasonContradiction, 3},
		"that nothing says it is selected": {func(s *scenario) { s.in.Disks[0].Selected = 3 }, ReasonUnknownChoice, 3},
		"also not the third node":          {func(s *scenario) { s.in.Disks[1].Selected = 3 }, ReasonUnknownChoice, 3},
		"no result":                        {func(s *scenario) { s.in.Results = []Result{{Ref: ref(o2, 14, 6), Grant: grantRef(3)}} }, ReasonUnknownChoice, 3},
		"the choice of a certificate":      {func(s *scenario) { s.selects(3, ref(o2, 12, record.NormalChoiceKind)) }, ReasonUnknownSource, 3},
		"a disk without a mark":            {func(s *scenario) { s.in.Disks[0].Mark = "mark" }, ReasonDoubtfulDisk, 0},
	} {
		t.Run(name, func(t *testing.T) {
			s := withoutB(open)
			wantReady(t, Select(s.in))
			c.change(s)
			wantBlock(t, Select(s.in), c.reason, c.serial)
		})
	}
}

// The sequencer sealed the launch of the partner before the last one, and named the report of that one. An open grant of the earlier
// launch has no effect like one of the last.
func TestALostPartnerThatCameBackBefore(t *testing.T) {
	next := o2
	next.Incarnation[1]++
	s := withoutB(func(s *scenario) { s.grant(o2) })
	s.in.Origins = append(s.in.Origins, next)
	s.in.Reports = append(s.in.Reports, SealReport{record.LifetimeSeal{Old: o2, Successor: next, State: 2, IssuedThrough: 3, Reports: []record.NormalRef{ref(o2, 11, record.NormalLifetimeReportKind)}}})
	s.in.Excluded = append(s.in.Excluded, next)
	s.in.Equivalents = []Equivalent{{Missing: next, IssuedThrough: 3, Proof: FrontierLostPartner}}
	d := Select(s.in)
	wantReady(t, d)
	wantSlot(t, d, 3, OutcomeNoEffect, BasisClosedAbsence)
	s.in.Origins, s.in.Equivalents = s.in.Origins[:3], nil
	wantBlock(t, Select(s.in), ReasonMissingReport, 0)
}
