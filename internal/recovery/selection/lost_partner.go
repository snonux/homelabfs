package selection

import "git.buetow.org/homelabfs/internal/journal/record"

// The disk of the owner partner never comes back, and the sequencer lives (docs/spec/Takeover/23-a-new-partner.md, "The
// survey"). Every grant and every selection is in the journal of the sequencer, which reports it whole. A client of the partner was
// only answered behind the selection. So a slot of the partner's that is not selected, and of which no disk has the choice, was
// promised to nobody, and the sequencer, which is closed, selects none any more: it has no effect. A selected one without its choice
// waits, as the choice was on the lost disk alone. All of this holds for a node without a role too: it is an origin like the partner, and the
// sequencer is its memory holder as well (25-a-third-node-given-up.md). "Partner" stands for both here.

// checkLostPartner requires what the proof stands on: no disk of the partner, that of everybody else, and each grant from a
// sequencer that reported itself.
func (s *state) checkLostPartner() {
	if s.in.Frontier.Basis != FrontierLostPartner {
		return
	}
	if s.in.LostPartner == nil {
		s.block(ReasonUnknownFrontier, 0, record.Launch{}, "nothing says which partner is lost")
		return
	}
	lost := *s.in.LostPartner
	if _, read := s.disks[lost]; read {
		s.block(ReasonContradiction, 0, record.Launch{Node: lost}, "the disk of the lost partner is in the survey")
	}
	for _, n := range s.in.Admitted {
		if _, read := s.disks[n]; !read && n != lost && !s.ofNoCopy(record.Launch{Node: n}) {
			s.block(ReasonMissingReport, 0, record.Launch{Node: n}, "no sealed disk, and that of the owner partner is lost")
		}
	}
	for _, g := range s.grants {
		switch by := g.Ref.Creator; {
		case by.Node == lost:
			s.block(ReasonContradiction, g.Serial, by, "a grant by the lost partner")
		case !s.closures[by].direct:
			s.block(ReasonUnknownFrontier, g.Serial, by, "the sequencer of the grant did not report")
		}
	}
}

// ofLostPartner reports whether o is a launch of the lost partner's node.
func (s *state) ofLostPartner(o record.Launch) bool {
	return s.in.Frontier.Basis == FrontierLostPartner && s.in.LostPartner != nil && o.Node == *s.in.LostPartner
}

// neverSelected reports whether g is above all that is selected, and no frame says more of it. A slot at or below a selected one
// was selected too, whether or not its certificate is here.
func (s *state) neverSelected(g Grant) bool {
	of := s.index.of[g.Ref]
	return g.Serial > s.selected && len(of.choices)+len(of.selections) == 0 && !of.result
}
