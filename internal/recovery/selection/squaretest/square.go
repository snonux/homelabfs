// Package squaretest has selection.Select as it was until 2026-12-30: for each slot it goes through all choices, results
// and selections, so it is a square and far too slow for a large volume, and short enough to be compared with the rules
// line by line. Only tests import it. They hold the fast one against it.
package squaretest

import (
	"bytes"
	"cmp"
	"fmt"
	"slices"
	"sort"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery"
	"git.buetow.org/homelabfs/internal/recovery/selection"
)

// position is one immutable frame position; two refs at one position must
// name the same bytes.
type position struct {
	stream   record.OriginStream
	sequence uint64
}

// closure is what the survey proves about one old origin lifetime.
type closure struct {
	direct     bool // its own sealed report (or A's seal naming the successor's reports)
	report     selection.Coverage
	equivalent bool // an accepted equivalent; it never proves absence
	noCopy     bool // that of a node without a copy
}

type state struct {
	in       selection.Input
	blocks   map[selection.Block]bool
	grants   map[uint64]selection.Grant
	choices  map[record.NormalRef]selection.Choice
	closures map[record.Launch]closure
	sources  []record.SourceCoverage
	disks    map[record.UUID]selection.Disk
	absence  bool   // every admitted disk was there to contradict a seal, or only that of a lost sequencer was not
	selected uint64 // the highest slot that a disk names as selected
}

// Select resolves the verified survey into one ordered cut or block reasons.
// It is pure: the same selection.Input always gives the same selection.Decision.
func Select(in selection.Input) selection.Decision {
	s := &state{in: in, blocks: map[selection.Block]bool{}, grants: map[uint64]selection.Grant{},
		choices: map[record.NormalRef]selection.Choice{}, closures: map[record.Launch]closure{}, disks: map[record.UUID]selection.Disk{}}
	for _, c := range in.Choices {
		s.choices[c.Ref] = c
	}
	frontier := s.checkFrontier()
	s.checkOrigins()
	s.checkDisks()
	s.checkLost()
	s.checkLostPartner()
	s.checkPositions()
	var cut []selection.Slot
	if frontier {
		cut = s.resolveSlots()
	}
	if len(s.blocks) == 0 {
		return selection.Decision{Cut: cut}
	}
	return selection.Decision{Blocks: s.sortedBlocks()}
}

func (s *state) block(reason selection.Reason, serial uint64, origin record.Launch, format string, args ...any) {
	s.blocks[selection.Block{Reason: reason, Serial: serial, Origin: origin, Detail: fmt.Sprintf(format, args...)}] = true
}

func (s *state) sortedBlocks() []selection.Block {
	out := make([]selection.Block, 0, len(s.blocks))
	for b := range s.blocks {
		out = append(out, b)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Serial != b.Serial {
			return a.Serial < b.Serial
		}
		if a.Reason != b.Reason {
			return a.Reason < b.Reason
		}
		if a.Detail != b.Detail {
			return a.Detail < b.Detail
		}
		return cmp.Or(bytes.Compare(a.Origin.Node[:], b.Origin.Node[:]), bytes.Compare(a.Origin.Incarnation[:], b.Origin.Incarnation[:])) < 0
	})
	return out
}

// checkPositions quarantines two different refs for one frame position,
// across all evidence and every accepted durable prefix.
func (s *state) checkPositions() {
	seen := map[position]record.NormalRef{}
	add := func(refs ...record.NormalRef) {
		for _, r := range refs {
			key := position{r.Stream, r.Sequence}
			if old, ok := seen[key]; ok && old != r {
				s.block(selection.ReasonContradiction, 0, r.Creator, "two frames at %x:%d", r.Stream.Origin, r.Sequence)
			}
			seen[key] = r
		}
	}
	for _, g := range s.in.Grants {
		add(g.Ref)
		add(g.Dependencies...)
	}
	for _, c := range s.in.Choices {
		add(c.Ref)
		add(c.Fragments...)
	}
	for _, sel := range s.in.Selections {
		add(sel.Ref, sel.Choice)
	}
	for _, r := range s.in.Results {
		add(r.Ref)
	}
	for _, c := range s.sources {
		add(c.Last)
		add(c.Dependencies...)
	}
}

// checkFrontier indexes the grants in (Base, Through] and verifies that the
// frontier has a positive basis and exactly one grant per serial, each
// following its predecessor. It reports whether slots can be resolved.
func (s *state) checkFrontier() bool {
	f := s.in.Frontier
	if f.Through < s.in.Base {
		s.block(selection.ReasonContradiction, 0, record.Launch{}, "frontier %d below base %d", f.Through, s.in.Base)
		return false
	}
	ok := f.Basis != selection.FrontierUnproven
	if !ok {
		s.block(selection.ReasonUnknownFrontier, 0, record.Launch{}, "no positive frontier basis")
	}
	for _, g := range s.in.Grants {
		switch old, dup := s.grants[g.Serial]; {
		case g.Serial <= s.in.Base:
		case g.Serial > f.Through:
			s.block(selection.ReasonContradiction, g.Serial, g.Origin, "grant beyond frontier %d", f.Through)
		case dup && old.Ref != g.Ref:
			s.block(selection.ReasonContradiction, g.Serial, g.Origin, "two grants for one serial")
		default:
			s.grants[g.Serial] = g
		}
	}
	for k := s.in.Base + 1; k <= f.Through; k++ {
		g, found := s.grants[k]
		switch {
		case !found:
			s.block(selection.ReasonUnknownFrontier, k, record.Launch{}, "no exact grant")
			ok = false
		case g.Predecessor != k-1:
			s.block(selection.ReasonContradiction, k, g.Origin, "predecessor %d", g.Predecessor)
		}
	}
	return ok
}

// resolveSlots resolves every serial in (Base, Through] in predecessor
// order. A blocked slot keeps the cut from being selected; later slots are
// still checked so every reason is reported.
func (s *state) resolveSlots() []selection.Slot {
	var cut []selection.Slot
	for k := s.in.Base + 1; k <= s.in.Frontier.Through; k++ {
		if slot, ok := s.resolve(s.grants[k]); ok {
			cut = append(cut, slot)
		}
	}
	return cut
}

// slotFacts is the exact evidence for one grant.
type slotFacts struct {
	commit, decline *selection.Choice
	selection       *selection.Selection
	protected       bool
}

// resolve applies Takeover.md:99-114 to one grant through recovery.Classify.
func (s *state) resolve(g selection.Grant) (selection.Slot, bool) {
	f, ok := s.gather(g)
	if !ok {
		return selection.Slot{}, false
	}
	if g.Serial <= s.selected && f.commit == nil && f.decline == nil {
		// A slot is selected from its durable choice only.
		reason := selection.ReasonContradiction
		if !s.absent(g) {
			reason = selection.ReasonUnknownChoice // it can be on what was not read
		}
		s.block(reason, g.Serial, g.Origin, "selected up to %d, but no disk has its choice", s.selected)
		return selection.Slot{}, false
	}
	v := recovery.Classify(s.evidence(g, f))
	switch {
	case v.Hold == recovery.Quarantined:
		s.block(selection.ReasonContradiction, g.Serial, g.Origin, "%s", v.Reason)
		return selection.Slot{}, false
	case v.Treatment == recovery.TreatHold:
		s.block(selection.ReasonUnknownChoice, g.Serial, g.Origin, "%s", v.Reason)
		return selection.Slot{}, false
	}
	slot := selection.Slot{Serial: g.Serial, Grant: g.Ref, Origin: g.Origin, Class: v.Class, Protected: f.protected}
	choice := f.commit
	slot.Outcome, slot.Basis = selection.OutcomeCommit, selection.BasisCommit
	switch {
	case v.Class == recovery.ClassStaged:
		slot.Outcome, slot.Basis = selection.OutcomeNoEffect, selection.BasisClosedAbsence
	case f.commit == nil:
		choice = f.decline
		slot.Outcome, slot.Basis = selection.OutcomeNoEffect, selection.BasisDecline
	}
	if f.selection != nil {
		slot.Basis = selection.BasisSelected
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
func (s *state) evidence(g selection.Grant, f slotFacts) recovery.SlotEvidence {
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
func (s *state) gather(g selection.Grant) (slotFacts, bool) {
	var f slotFacts
	ok := true
	for _, c := range s.in.Choices {
		if c.Grant != g.Ref {
			continue
		}
		target := &f.decline
		if c.Commit {
			target = &f.commit
		}
		switch {
		case !s.mayChoose(g, c):
			s.block(selection.ReasonContradiction, g.Serial, g.Origin, "choice created by another launch")
			ok = false
		case *target != nil && (*target).Ref != c.Ref:
			s.block(selection.ReasonContradiction, g.Serial, g.Origin, "two choices of one kind")
			ok = false
		default:
			*target = &c
		}
	}
	for _, r := range s.in.Results {
		f.protected = f.protected || r.Grant == g.Ref
	}
	return f, s.checkReport(g, f) && s.gatherSelection(g, &f) && ok
}

// mayChoose reports whether c is by the launch that had the say over g: the grant's own, or
// after a restart the next one of its node, which can only DECLINE what the sequencer sealed as
// open. Then a choice of the earlier launch is none: it had none when it was sealed.
func (s *state) mayChoose(g selection.Grant, c selection.Choice) bool {
	own := c.Ref.Creator == g.Origin
	choice := uint8(2)
	if c.Commit {
		choice = 1
	}
	may := own
	for _, a := range s.in.Adoptions {
		if a.Grant != g.Ref {
			continue
		}
		chooses := a.By.Chooses(a.Slot, g.Origin, c.Ref.Creator, choice)
		if own {
			may = may && chooses
		} else {
			may = may || chooses && follows(a, c.Ref)
		}
	}
	return may || s.declinedByNext(g, c)
}

// follows reports whether a listed report comes before the choice in its stream, as R02 wants.
func follows(a selection.Adoption, choice record.NormalRef) bool {
	return slices.ContainsFunc(a.Reports, func(r record.NormalRef) bool {
		return r.Stream == choice.Stream && r.Creator == choice.Creator && r.Sequence < choice.Sequence
	})
}

// checkReport quarantines a choice the origin's sealed report denies.
func (s *state) checkReport(g selection.Grant, f slotFacts) bool {
	cl := s.closures[g.Origin]
	chosen := f.commit != nil || f.decline != nil
	if !cl.direct || !chosen {
		return true
	}
	if cl.report.State == selection.CloseEmpty || g.Serial > cl.report.IssuedThrough {
		s.block(selection.ReasonContradiction, g.Serial, g.Origin, "choice outside the sealed report")
		return false
	}
	return true
}

// gatherSelection binds an earlier selection certificate to its exact
// choice bytes, which must agree with the selected outcome.
func (s *state) gatherSelection(g selection.Grant, f *slotFacts) bool {
	for _, sel := range s.in.Selections {
		if sel.Grant != g.Ref {
			continue
		}
		if f.selection != nil && *f.selection != sel {
			s.block(selection.ReasonContradiction, g.Serial, g.Origin, "two selections")
			return false
		}
		c, ok := s.choices[sel.Choice]
		switch {
		case !ok:
			s.block(selection.ReasonUnknownSource, g.Serial, g.Origin, "selected choice bytes missing")
			return false
		case c.Grant != g.Ref || c.Commit != sel.Commit:
			s.block(selection.ReasonContradiction, g.Serial, g.Origin, "selection against the durable choice")
			return false
		}
		f.selection = &sel
	}
	return true
}

// cover requires a preserved durable prefix for the choice and fragment
// frames and, for a COMMIT, for every grant dependency.
func (s *state) cover(slot *selection.Slot, c selection.Choice, g selection.Grant) bool {
	ok := true
	seen := map[int]bool{}
	need := func(reason selection.Reason, refs ...record.NormalRef) {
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
	need(selection.ReasonUnknownSource, c.Ref)
	need(selection.ReasonUnknownSource, c.Fragments...)
	if c.Commit {
		need(selection.ReasonUnknownDependency, g.Dependencies...)
	}
	return ok
}

// coverage is the index of the first preserved prefix holding r, or -1.
func (s *state) coverage(r record.NormalRef) int {
	for i, src := range s.sources {
		if src.Stream == r.Stream && r.Sequence <= src.Through {
			return i
		}
	}
	return -1
}

// checkLost requires what the proof stands on: no disk of the sequencer, that of everybody else, and a word about its own
// clients that no frame denies.
func (s *state) checkLost() {
	l := s.in.Lost
	if s.in.Frontier.Basis != selection.FrontierLostSequencer {
		return
	}
	if l == nil {
		s.block(selection.ReasonUnknownFrontier, 0, record.Launch{}, "nothing says which sequencer is lost")
		return
	}
	node := record.Launch{Node: l.Node}
	switch l.Own {
	case selection.OwnNone, selection.OwnUnaccepted, selection.OwnKept:
	case selection.OwnDenied:
		s.block(selection.ReasonContradiction, 0, node, "it is said to have had no clients of its own, and its owner partner holds a step of a write of one")
	default:
		s.block(selection.ReasonOwnWrites, 0, node, "its own clients can have been told of a write that only its disk has")
	}
	if _, read := s.disks[l.Node]; read {
		s.block(selection.ReasonContradiction, 0, node, "the disk of the lost sequencer is in the survey")
	}
	for _, n := range s.in.Admitted {
		if _, read := s.disks[n]; !read && n != l.Node && !slices.Contains(s.in.NoCopy, n) {
			s.block(selection.ReasonMissingReport, 0, record.Launch{Node: n}, "no sealed disk, and that of the sequencer is lost")
		}
	}
	for _, g := range s.grants {
		if !s.ofLost(g.Origin) || s.mayBeOpen(g) {
			continue
		}
		if l.Own != selection.OwnKept {
			s.block(selection.ReasonContradiction, g.Serial, g.Origin, "an own write of the lost sequencer, against the proof that none took effect")
		} else if !slices.ContainsFunc(s.in.Choices, func(c selection.Choice) bool { return c.Grant == g.Ref }) {
			s.block(selection.ReasonContradiction, g.Serial, g.Origin, "an own slot of the lost sequencer without a choice, and it is not the last one")
		}
	}
}

// ofLost reports whether o is a launch of the lost sequencer's node.
func (s *state) ofLost(o record.Launch) bool {
	return s.in.Frontier.Basis == selection.FrontierLostSequencer && s.in.Lost != nil && o.Node == s.in.Lost.Node
}

// mayBeOpen reports whether g, of the lost sequencer itself, can be one that the partner never accepted: the last grant, and
// no frame says more of it. A COMMIT names an acceptance, and a later grant or a selection needs one.
func (s *state) mayBeOpen(g selection.Grant) bool {
	if s.in.Lost.Own == selection.OwnNone || g.Serial != s.in.Frontier.Through || g.Serial <= s.selected {
		return false
	}
	for _, c := range s.in.Choices {
		if c.Grant == g.Ref && (c.Commit || s.in.Lost.Own == selection.OwnKept) {
			return false
		}
	}
	for _, c := range s.in.Selections {
		if c.Grant == g.Ref {
			return false
		}
	}
	for _, r := range s.in.Results {
		if r.Grant == g.Ref {
			return false
		}
	}
	return true
}

// declinedByNext reports whether c is a DECLINE by another reported launch of g's node, whose seal by the sequencer is lost
// with its disk. Whether it counts makes no difference: without a COMMIT on the origin's whole disk g has no effect.
func (s *state) declinedByNext(g selection.Grant, c selection.Choice) bool {
	if s.in.Frontier.Basis != selection.FrontierLostSequencer || c.Commit || c.Ref.Creator.Node != g.Origin.Node || !s.closures[c.Ref.Creator].direct || !s.absent(g) {
		return false
	}
	sealed := func(a selection.Adoption) bool { return a.Grant == g.Ref }
	return !slices.ContainsFunc(s.in.Adoptions, sealed) // else the seal is there, and it decides
}

// checkLostPartner requires what the proof stands on: no disk of the partner, that of everybody else, and each grant from a
// sequencer that reported itself.
func (s *state) checkLostPartner() {
	if s.in.Frontier.Basis != selection.FrontierLostPartner {
		return
	}
	if s.in.LostPartner == nil {
		s.block(selection.ReasonUnknownFrontier, 0, record.Launch{}, "nothing says which partner is lost")
		return
	}
	lost := *s.in.LostPartner
	if _, read := s.disks[lost]; read {
		s.block(selection.ReasonContradiction, 0, record.Launch{Node: lost}, "the disk of the lost partner is in the survey")
	}
	for _, n := range s.in.Admitted {
		if _, read := s.disks[n]; !read && n != lost && !slices.Contains(s.in.NoCopy, n) {
			s.block(selection.ReasonMissingReport, 0, record.Launch{Node: n}, "no sealed disk, and that of the owner partner is lost")
		}
	}
	for _, g := range s.grants {
		by := g.Ref.Creator
		if by.Node == lost {
			s.block(selection.ReasonContradiction, g.Serial, by, "a grant by the lost partner")
		} else if !s.closures[by].direct {
			s.block(selection.ReasonUnknownFrontier, g.Serial, by, "the sequencer of the grant did not report")
		}
	}
}

func (s *state) ofLostPartner(o record.Launch) bool {
	return s.in.Frontier.Basis == selection.FrontierLostPartner && s.in.LostPartner != nil && *s.in.LostPartner == o.Node
}

// neverSelected reports whether g is above all that is selected, and no frame says more of it.
func (s *state) neverSelected(g selection.Grant) bool {
	return g.Serial > s.selected && !slices.ContainsFunc(s.in.Choices, func(c selection.Choice) bool { return c.Grant == g.Ref }) &&
		!slices.ContainsFunc(s.in.Selections, func(c selection.Selection) bool { return c.Grant == g.Ref }) &&
		!slices.ContainsFunc(s.in.Results, func(r selection.Result) bool { return r.Grant == g.Ref })
}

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
func (s *state) addReport(c selection.Coverage) {
	if c.State == selection.CloseUnknown {
		return
	}
	if c.IssuedThrough > s.in.Frontier.Through {
		s.block(selection.ReasonContradiction, 0, c.Origin, "report issued through %d beyond frontier %d", c.IssuedThrough, s.in.Frontier.Through)
	}
	if old := s.closures[c.Origin]; old.direct && (old.report.State != c.State || old.report.IssuedThrough != c.IssuedThrough) {
		s.block(selection.ReasonContradiction, 0, c.Origin, "two different sealed reports")
	}
	s.closures[c.Origin] = closure{direct: true, report: c}
	s.sources = append(s.sources, c.Sources...)
}

// acceptEquivalent applies Takeover.md:88-97: positive exclusion and an
// independently proven frontier covering every grant of the lifetime.
func (s *state) acceptEquivalent(o record.Launch) {
	last := s.lastSerial(o)
	why := "no report and no equivalent"
	for _, e := range s.in.Equivalents {
		switch {
		case e.Missing != o:
			continue
		case !s.excluded(o):
			why = "equivalent without positive exclusion"
		case e.Proof == selection.FrontierUnproven:
			why = "equivalent without frontier proof"
		case e.Proof == selection.FrontierLostSequencer && !s.ofLost(o):
			why = "only the sequencer can be given up"
		case e.Proof == selection.FrontierLostPartner && !s.ofLostPartner(o):
			why = "only the owner partner can be given up beside the sequencer"
		case e.Proof == selection.FrontierNoCopy && !slices.Contains(s.in.NoCopy, o.Node):
			why = "only a node without a copy can be given up so"
		case e.IssuedThrough < last:
			why = "equivalent frontier ends before the lifetime's last grant"
		default:
			s.closures[o] = closure{equivalent: true, noCopy: e.Proof == selection.FrontierNoCopy}
			s.sources = append(s.sources, e.Sources...)
			return
		}
	}
	s.block(selection.ReasonMissingReport, 0, o, "%s", why)
}

func (s *state) excluded(o record.Launch) bool {
	for _, x := range s.in.Excluded {
		if x == o {
			return true
		}
	}
	return false
}

// lastSerial is the highest in-range serial granted to o.
func (s *state) lastSerial(o record.Launch) uint64 {
	var last uint64
	for k := s.in.Base + 1; k <= s.in.Frontier.Through; k++ {
		if g, ok := s.grants[k]; ok && g.Origin == o {
			last = k
		}
	}
	return last
}

// checkDisks holds each own journal against every statement about it, and requires the
// disk of each admitted node.
func (s *state) checkDisks() {
	for _, d := range s.in.Disks {
		if _, twice := s.disks[d.Node]; twice {
			s.block(selection.ReasonContradiction, 0, record.Launch{Node: d.Node}, "two sealed disks of one node")
		}
		s.disks[d.Node] = d
		s.selected = max(s.selected, d.Selected)
	}
	s.absence = len(s.in.Admitted) > 0
	for _, n := range s.in.Admitted {
		d, read := s.disks[n]
		switch {
		case !read && s.withoutCopy(n): // what its disk said could only deny an end that the origin's own disk lost
		case !read && s.replaced(n):
			// What else its disk said is unknown. Of a lost sequencer it could only deny an end that the origin's own disk lost.
			s.absence = s.absence && (s.ofLost(record.Launch{Node: n}) || s.ofLostPartner(record.Launch{Node: n}))
		case !read:
			s.block(selection.ReasonMissingReport, 0, record.Launch{Node: n}, "no sealed disk")
		}
		if d.Unread != "" {
			s.block(selection.ReasonDoubtfulDisk, 0, record.Launch{Node: n}, "not read whole: %s", d.Unread)
		}
		if d.Mark != "" {
			s.block(selection.ReasonDoubtfulDisk, 0, record.Launch{Node: n}, "mark of loss: %s", d.Mark)
		}
	}
	if s.selected > s.in.Frontier.Through {
		s.block(selection.ReasonUnknownFrontier, s.selected, record.Launch{}, "selected beyond frontier %d", s.in.Frontier.Through)
	}
	for _, d := range s.in.Disks {
		for _, st := range d.Statements {
			s.checkStatement(st)
		}
	}
	for _, c := range s.sources {
		s.checkStatement(selection.Statement{Stream: c.Stream, Through: c.Through, Frame: &c.Last})
	}
}

// replaced reports whether node has an accepted equivalent and no report.
func (s *state) replaced(node record.UUID) bool {
	found := false
	for l, c := range s.closures {
		if l.Node == node {
			if c.direct && !s.ofLostPartner(l) { // of that one the sequencer can have sealed an earlier launch
				return false
			}
			found = found || !c.direct
		}
	}
	return found
}

// checkStatement compares st with the own journal that it is about. A journal that its own
// node does not have ends at zero. Without the disk of that node there is nothing to
// compare, and then nothing of it is taken for absent either.
func (s *state) checkStatement(st selection.Statement) {
	d, read := s.disks[st.Stream.Origin]
	if !read {
		return
	}
	var end selection.End
	if i := slices.IndexFunc(d.Ends, func(e selection.End) bool { return e.Stream == st.Stream }); i >= 0 {
		end = d.Ends[i]
	}
	origin := record.Launch{Node: d.Node}
	if st.Through > end.Through {
		reason := selection.ReasonContradiction
		if d.Unread != "" {
			reason = selection.ReasonDoubtfulDisk // the rest can be on what was not read
		}
		s.block(reason, 0, origin, "journal %x ends at %d, a disk names it up to %d", st.Stream.Journal, end.Through, st.Through)
		return
	}
	if st.Frame == nil || st.Frame.Sequence > end.Through {
		return
	}
	switch own, has := end.Frames[st.Frame.Sequence]; {
	case !has:
		s.block(selection.ReasonDoubtfulDisk, 0, origin, "journal %x does not show its frame %d, which a disk names", st.Stream.Journal, st.Frame.Sequence)
	case own != *st.Frame:
		s.block(selection.ReasonContradiction, 0, origin, "journal %x has another frame %d than a disk names", st.Stream.Journal, st.Frame.Sequence)
	}
}

// absent reports whether the missing choice of g is proven: its origin sealed the
// lifetime, its disk is whole and without a mark, and no admitted disk is missing but that of a
// lost sequencer. Of such a one's own grant the word of its partner proves it (mayBeOpen).
func (s *state) absent(g selection.Grant) bool {
	if s.ofLost(g.Origin) {
		return s.absence && s.closures[g.Origin].equivalent && s.mayBeOpen(g)
	}
	if s.ofLostPartner(g.Origin) {
		c := s.closures[g.Origin]
		return s.absence && (c.direct || c.equivalent) && s.neverSelected(g)
	}
	d, read := s.disks[g.Origin.Node]
	if !read && slices.Contains(s.in.NoCopy, g.Origin.Node) {
		return s.absence && s.closures[g.Origin].noCopy && s.neverSelected(g)
	}
	return s.closures[g.Origin].direct && s.absence && read && d.Unread == "" && d.Mark == ""
}

// withoutCopy reports whether node keeps no copy, and nothing else stands for a launch of it.
func (s *state) withoutCopy(node record.UUID) bool {
	for l, c := range s.closures {
		if l.Node == node && !c.noCopy {
			return false
		}
	}
	return slices.Contains(s.in.NoCopy, node)
}
