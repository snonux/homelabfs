package selection

import (
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery"
)

// resolveSlots resolves every serial in (Base, Through] in predecessor
// order. A blocked slot keeps the cut from being selected; later slots are
// still checked so every reason is reported.
func (s *state) resolveSlots() []Slot {
	var cut []Slot
	for k := s.in.Base + 1; k <= s.in.Frontier.Through; k++ {
		if slot, ok := s.resolve(s.grants[k]); ok {
			cut = append(cut, slot)
		}
	}
	return cut
}

// slotFacts is the exact evidence for one grant.
type slotFacts struct {
	commit, decline *Choice
	selection       *Selection
	protected       bool
}

// resolve applies Takeover.md:99-114 to one grant through recovery.Classify.
func (s *state) resolve(g Grant) (Slot, bool) {
	f, ok := s.gather(g)
	if !ok {
		return Slot{}, false
	}
	if g.Serial <= s.selected && f.commit == nil && f.decline == nil {
		// A slot is selected from its durable choice only.
		reason := ReasonContradiction
		if !s.absent(g) {
			reason = ReasonUnknownChoice // it can be on what was not read
		}
		s.block(reason, g.Serial, g.Origin, "selected up to %d, but no disk has its choice", s.selected)
		return Slot{}, false
	}
	v := recovery.Classify(s.evidence(g, f))
	switch {
	case v.Hold == recovery.Quarantined:
		s.block(ReasonContradiction, g.Serial, g.Origin, "%s", v.Reason)
		return Slot{}, false
	case v.Treatment == recovery.TreatHold:
		s.block(ReasonUnknownChoice, g.Serial, g.Origin, "%s", v.Reason)
		return Slot{}, false
	}
	slot := Slot{Serial: g.Serial, Grant: g.Ref, Origin: g.Origin, Class: v.Class, Protected: f.protected}
	choice := f.commit
	slot.Outcome, slot.Basis = OutcomeCommit, BasisCommit
	switch {
	case v.Class == recovery.ClassStaged:
		slot.Outcome, slot.Basis = OutcomeNoEffect, BasisClosedAbsence
	case f.commit == nil:
		choice = f.decline
		slot.Outcome, slot.Basis = OutcomeNoEffect, BasisDecline
	}
	if f.selection != nil {
		slot.Basis = BasisSelected
	}
	if choice == nil {
		return slot, true
	}
	slot.Choice = &choice.Ref
	return slot, s.cover(&slot, *choice, g)
}

// evidence maps the survey onto Classify's facts. The frontier is verified
// before any slot is resolved, standing in for A's and B's continuity. A
// missing choice is No only under the origin's own sealed report, next to the disk of
// every admitted node (absent).
func (s *state) evidence(g Grant, f slotFacts) recovery.SlotEvidence {
	closed := s.absent(g)
	fact := func(present bool) recovery.Fact {
		switch {
		case present:
			return recovery.Yes
		case closed:
			return recovery.No
		}
		return recovery.Unknown
	}
	yesNo := func(b bool) recovery.Fact {
		if b {
			return recovery.Yes
		}
		return recovery.No
	}
	return recovery.SlotEvidence{
		Sequencer: recovery.Yes, Partner: recovery.Yes, Staged: recovery.Yes,
		Commit: fact(f.commit != nil), Decline: fact(f.decline != nil),
		Selected: yesNo(f.selection != nil), ResultProtected: yesNo(f.protected),
		Published: recovery.No, Replied: recovery.No,
	}
}

// gather collects the exact choices, selection and result for g and checks
// them against the grant's origin and its sealed report.
func (s *state) gather(g Grant) (slotFacts, bool) {
	var f slotFacts
	ok := true
	of := s.index.of[g.Ref]
	for _, c := range of.choices {
		target := &f.decline
		if c.Commit {
			target = &f.commit
		}
		switch {
		case !s.mayChoose(g, c):
			s.block(ReasonContradiction, g.Serial, g.Origin, "choice created by another launch")
			ok = false
		case *target != nil && (*target).Ref != c.Ref:
			s.block(ReasonContradiction, g.Serial, g.Origin, "two choices of one kind")
			ok = false
		default:
			*target = &c
		}
	}
	f.protected = of.result
	return f, s.checkReport(g, f) && s.gatherSelection(g, &f) && ok
}

// mayChoose reports whether c is by the launch that had the say over g: the grant's own, or
// after a restart the next one of its node, which can only DECLINE what the sequencer sealed as
// open. Then a choice of the earlier launch is none: it had none when it was sealed.
func (s *state) mayChoose(g Grant, c Choice) bool {
	own := c.Ref.Creator == g.Origin
	choice := uint8(2)
	if c.Commit {
		choice = 1
	}
	may := own
	for _, a := range s.index.of[g.Ref].adoptions {
		chooses := a.By.Chooses(a.Slot, g.Origin, c.Ref.Creator, choice)
		if own {
			may = may && chooses
		} else {
			may = may || chooses && a.follows(c.Ref)
		}
	}
	return may || s.declinedByNext(g, c)
}

// follows reports whether a listed report comes before the choice in its stream, as R02 wants.
func (a Adoption) follows(choice record.NormalRef) bool {
	return slices.ContainsFunc(a.Reports, func(r record.NormalRef) bool {
		return r.Stream == choice.Stream && r.Creator == choice.Creator && r.Sequence < choice.Sequence
	})
}

// checkReport quarantines a choice the origin's sealed report denies.
func (s *state) checkReport(g Grant, f slotFacts) bool {
	cl := s.closures[g.Origin]
	chosen := f.commit != nil || f.decline != nil
	if !cl.direct || !chosen {
		return true
	}
	if cl.report.State == CloseEmpty || g.Serial > cl.report.IssuedThrough {
		s.block(ReasonContradiction, g.Serial, g.Origin, "choice outside the sealed report")
		return false
	}
	return true
}

// gatherSelection binds an earlier selection certificate to its exact
// choice bytes, which must agree with the selected outcome.
func (s *state) gatherSelection(g Grant, f *slotFacts) bool {
	for _, sel := range s.index.of[g.Ref].selections {
		if f.selection != nil && *f.selection != sel {
			s.block(ReasonContradiction, g.Serial, g.Origin, "two selections")
			return false
		}
		c, ok := s.choices[sel.Choice]
		switch {
		case !ok:
			s.block(ReasonUnknownSource, g.Serial, g.Origin, "selected choice bytes missing")
			return false
		case c.Grant != g.Ref || c.Commit != sel.Commit:
			s.block(ReasonContradiction, g.Serial, g.Origin, "selection against the durable choice")
			return false
		}
		f.selection = &sel
	}
	return true
}

// cover requires a preserved durable prefix for the choice and fragment
// frames and, for a COMMIT, for every grant dependency.
func (s *state) cover(slot *Slot, c Choice, g Grant) bool {
	ok := true
	seen := map[int]bool{}
	need := func(reason Reason, refs ...record.NormalRef) {
		for _, r := range refs {
			i := s.coverage(r)
			switch {
			case i < 0:
				s.block(reason, g.Serial, g.Origin, "no durable prefix holds %x:%d", r.Stream.Origin, r.Sequence)
				ok = false
			case !seen[i]:
				seen[i] = true
				slot.Sources = append(slot.Sources, s.sources[i])
			}
		}
	}
	need(ReasonUnknownSource, c.Ref)
	need(ReasonUnknownSource, c.Fragments...)
	if c.Commit {
		need(ReasonUnknownDependency, g.Dependencies...)
	}
	return ok
}

// coverage is the index of the first preserved prefix holding r, or -1.
func (s *state) coverage(r record.NormalRef) int {
	if s.covers == nil { // the first question comes when all sources are there
		s.covers = map[record.OriginStream][]int{}
		for i, src := range s.sources {
			s.covers[src.Stream] = append(s.covers[src.Stream], i)
		}
	}
	for _, i := range s.covers[r.Stream] {
		if r.Sequence <= s.sources[i].Through {
			return i
		}
	}
	return -1
}
