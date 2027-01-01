package selection

import "git.buetow.org/homelabfs/internal/journal/record"

// checkOrigins requires a sealed report or an accepted equivalent for every
// listed origin lifetime and every origin of a grant in range, and collects
// the durable prefixes the accepted evidence names.
func (s *state) checkOrigins() {
	s.sources = append(s.sources, s.in.Sources...)
	for _, r := range s.in.Reports {
		s.addReport(r.Coverage())
	}
	required := map[record.Launch]bool{}
	var order []record.Launch
	need := func(o record.Launch) {
		if !required[o] {
			required[o] = true
			order = append(order, o)
		}
	}
	for _, o := range s.in.Origins {
		need(o)
	}
	for k := s.in.Base + 1; k <= s.in.Frontier.Through; k++ {
		if g, ok := s.grants[k]; ok {
			need(g.Origin)
		}
	}
	for _, o := range order {
		if !s.closures[o].direct {
			s.acceptEquivalent(o)
		}
	}
}

// addReport records one sealed report. A second report for the same
// lifetime with other content, or one above the frontier, contradicts.
func (s *state) addReport(c Coverage) {
	if c.State == CloseUnknown {
		return
	}
	if c.IssuedThrough > s.in.Frontier.Through {
		s.block(ReasonContradiction, 0, c.Origin, "report issued through %d beyond frontier %d", c.IssuedThrough, s.in.Frontier.Through)
	}
	if old := s.closures[c.Origin]; old.direct && (old.report.State != c.State || old.report.IssuedThrough != c.IssuedThrough) {
		s.block(ReasonContradiction, 0, c.Origin, "two different sealed reports")
	}
	s.closures[c.Origin] = closure{direct: true, report: c}
	s.sources = append(s.sources, c.Sources...)
}

// acceptEquivalent applies Takeover.md:88-97: positive exclusion and an
// independently proven frontier covering every grant of the lifetime.
func (s *state) acceptEquivalent(o record.Launch) {
	last := s.lastSerials()[o]
	why := "no report and no equivalent"
	for _, e := range s.in.Equivalents {
		switch {
		case e.Missing != o:
			continue
		case !s.excluded(o):
			why = "equivalent without positive exclusion"
		case e.Proof == FrontierUnproven:
			why = "equivalent without frontier proof"
		case e.Proof == FrontierLostSequencer && !s.ofLost(o):
			why = "only the sequencer can be given up"
		case e.Proof == FrontierLostPartner && !s.ofLostPartner(o):
			why = "only the owner partner can be given up beside the sequencer"
		case e.Proof == FrontierNoCopy && !s.ofNoCopy(o):
			why = "only a node without a copy can be given up so"
		case e.IssuedThrough < last:
			why = "equivalent frontier ends before the lifetime's last grant"
		default:
			s.closures[o] = closure{equivalent: true, noCopy: e.Proof == FrontierNoCopy}
			s.sources = append(s.sources, e.Sources...)
			return
		}
	}
	s.block(ReasonMissingReport, 0, o, "%s", why)
}

func (s *state) excluded(o record.Launch) bool {
	for _, x := range s.in.Excluded {
		if x == o {
			return true
		}
	}
	return false
}

// lastSerials has the highest in-range serial granted to each launch.
func (s *state) lastSerials() map[record.Launch]uint64 {
	if s.last == nil {
		s.last = map[record.Launch]uint64{}
		for k, g := range s.grants { // all of them are in range
			s.last[g.Origin] = max(s.last[g.Origin], k)
		}
	}
	return s.last
}
