package selection

import (
	"git.buetow.org/homelabfs/internal/journal/record"
)

// "A seal can end too early" (docs/spec/Takeover/01-recovery-unit-and-restart.md): an
// origin's word that a grant has no choice is worth something only next to what every
// admitted disk says of the origin's journals.

// End is how far one of a node's own journals goes. Frames has the exact frame at each
// number from First to Through. A journal without a frame has Through zero.
type End struct {
	Stream  record.OriginStream
	First   uint64
	Through uint64
	Frames  map[uint64]record.NormalRef
}

// Statement is what a disk says of a journal, its own or another node's. Through: the
// journal was once durable up to there; zero if that is not said, as of a frame that its
// creator may have sent from memory. Frame is the exact frame that is named, if one is.
type Statement struct {
	Stream  record.OriginStream
	Through uint64
	Frame   *record.NormalRef
}

// Disk is all that the sealed disk of one admitted node says. Unread says why it was not
// read whole, Mark that an own journal lost or may have lost something: with either, the
// closure waits. Selected is the highest slot of the closure's authority that the disk
// names as selected.
type Disk struct {
	Node       record.UUID
	Unread     string
	Mark       string
	Ends       []End
	Statements []Statement
	Selected   uint64
}

// checkDisks holds each own journal against every statement about it, and requires the
// disk of each admitted node.
func (s *state) checkDisks() {
	for _, d := range s.in.Disks {
		if _, twice := s.disks[d.Node]; twice {
			s.block(ReasonContradiction, 0, record.Launch{Node: d.Node}, "two sealed disks of one node")
		}
		s.disks[d.Node] = d
		s.selected = max(s.selected, d.Selected)
	}
	s.endsOfDisks()
	s.absence = len(s.in.Admitted) > 0
	for _, n := range s.in.Admitted {
		d, read := s.disks[n]
		switch {
		case !read && s.withoutCopy(n): // its disk could only deny an end that the origin's own disk lost, too
		case !read && s.replaced(n):
			// What else its disk said is unknown. Of a lost sequencer, or of a lost partner beside a sequencer that lives, it could only
			// deny an end that the origin's own disk lost.
			s.absence = s.absence && (s.ofLost(record.Launch{Node: n}) || s.ofLostPartner(record.Launch{Node: n}))
		case !read:
			s.block(ReasonMissingReport, 0, record.Launch{Node: n}, "no sealed disk")
		}
		if d.Unread != "" {
			s.block(ReasonDoubtfulDisk, 0, record.Launch{Node: n}, "not read whole: %s", d.Unread)
		}
		if d.Mark != "" {
			s.block(ReasonDoubtfulDisk, 0, record.Launch{Node: n}, "mark of loss: %s", d.Mark)
		}
	}
	if s.selected > s.in.Frontier.Through {
		s.block(ReasonUnknownFrontier, s.selected, record.Launch{}, "selected beyond frontier %d", s.in.Frontier.Through)
	}
	for _, d := range s.in.Disks {
		for _, st := range d.Statements {
			s.checkStatement(st)
		}
	}
	for _, c := range s.sources {
		s.checkStatement(Statement{Stream: c.Stream, Through: c.Through, Frame: &c.Last})
	}
}

// endsOfDisks finds the end of each journal in the disk of its own node.
func (s *state) endsOfDisks() {
	s.ends = map[record.OriginStream]End{}
	for node, d := range s.disks {
		for _, e := range d.Ends {
			if _, twice := s.ends[e.Stream]; !twice && e.Stream.Origin == node {
				s.ends[e.Stream] = e
			}
		}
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
func (s *state) checkStatement(st Statement) {
	d, read := s.disks[st.Stream.Origin]
	if !read {
		return
	}
	end := s.ends[st.Stream]
	origin := record.Launch{Node: d.Node}
	if st.Through > end.Through {
		reason := ReasonContradiction
		if d.Unread != "" {
			reason = ReasonDoubtfulDisk // the rest can be on what was not read
		}
		s.block(reason, 0, origin, "journal %x ends at %d, a disk names it up to %d", st.Stream.Journal, end.Through, st.Through)
		return
	}
	if st.Frame == nil || st.Frame.Sequence > end.Through {
		return
	}
	switch own, has := end.Frames[st.Frame.Sequence]; {
	case !has:
		s.block(ReasonDoubtfulDisk, 0, origin, "journal %x does not show its frame %d, which a disk names", st.Stream.Journal, st.Frame.Sequence)
	case own != *st.Frame:
		s.block(ReasonContradiction, 0, origin, "journal %x has another frame %d than a disk names", st.Stream.Journal, st.Frame.Sequence)
	}
}

// absent reports whether the missing choice of g is proven: its origin sealed the
// lifetime, its disk is whole and without a mark, and no admitted disk is missing but that of a
// lost sequencer. Of such a one's own grant the word of its partner proves it (mayBeOpen), and of a lost partner's that of the
// sequencer (neverSelected). Of a node without a copy the disks of those with one prove it (no_copy.go).
func (s *state) absent(g Grant) bool {
	if s.ofLost(g.Origin) {
		return s.absence && s.closures[g.Origin].equivalent && s.mayBeOpen(g)
	}
	if s.ofLostPartner(g.Origin) {
		c := s.closures[g.Origin]
		return s.absence && (c.direct || c.equivalent) && s.neverSelected(g)
	}
	d, read := s.disks[g.Origin.Node]
	if !read && s.ofNoCopy(g.Origin) {
		return s.absence && s.closures[g.Origin].noCopy && s.neverSelected(g)
	}
	return s.closures[g.Origin].direct && s.absence && read && d.Unread == "" && d.Mark == ""
}
