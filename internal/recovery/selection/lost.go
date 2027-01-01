package selection

import (
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// The sequencer's disk never comes back (docs/spec/Takeover/19-the-successor.md, "Without the disk of A"). A client of
// another node was only answered behind the durable COMMIT on that node's own disk, which holds the exact grant too. So with
// the whole disk of every other node, a grant that none of them has was never chosen, and one that its origin did not choose
// has no effect. The sequencer's own clients are the exception: what they were told of can be on its disk alone.

// OwnWrites is what is proven about the writes of the sequencer's own clients.
type OwnWrites uint8

const (
	OwnUnknown    OwnWrites = iota // nothing: the closure waits
	OwnNone                        // it never had clients of its own
	OwnUnaccepted                  // its owner partner lives, and never accepted a step of one: none was selected
	OwnKept                        // all that its owner partner accepted is in the evidence: what is not there was never selected
	OwnDenied                      // somebody proved OwnNone, and the owner partner lives and knows of a step of one
)

// LostSequencer is the basis of FrontierLostSequencer.
type LostSequencer struct {
	Node record.UUID
	Own  OwnWrites
}

// checkLost requires what the proof stands on: no disk of the sequencer, that of everybody else, and a word about its own
// clients that no frame denies.
func (s *state) checkLost() {
	l := s.in.Lost
	if s.in.Frontier.Basis != FrontierLostSequencer {
		return
	}
	if l == nil {
		s.block(ReasonUnknownFrontier, 0, record.Launch{}, "nothing says which sequencer is lost")
		return
	}
	node := record.Launch{Node: l.Node}
	switch l.Own {
	case OwnNone, OwnUnaccepted, OwnKept:
	case OwnDenied:
		s.block(ReasonContradiction, 0, node, "it is said to have had no clients of its own, and its owner partner holds a step of a write of one")
	default:
		s.block(ReasonOwnWrites, 0, node, "its own clients can have been told of a write that only its disk has")
	}
	if _, read := s.disks[l.Node]; read {
		s.block(ReasonContradiction, 0, node, "the disk of the lost sequencer is in the survey")
	}
	for _, n := range s.in.Admitted {
		if _, read := s.disks[n]; !read && n != l.Node && !s.ofNoCopy(record.Launch{Node: n}) {
			s.block(ReasonMissingReport, 0, record.Launch{Node: n}, "no sealed disk, and that of the sequencer is lost")
		}
	}
	for _, g := range s.grants {
		switch {
		case !s.ofLost(g.Origin) || s.mayBeOpen(g):
		case l.Own != OwnKept:
			s.block(ReasonContradiction, g.Serial, g.Origin, "an own write of the lost sequencer, against the proof that none took effect")
		case len(s.index.of[g.Ref].choices) == 0:
			s.block(ReasonContradiction, g.Serial, g.Origin, "an own slot of the lost sequencer without a choice, and it is not the last one")
		}
	}
}

// ofLost reports whether o is a launch of the lost sequencer's node.
func (s *state) ofLost(o record.Launch) bool {
	return s.in.Frontier.Basis == FrontierLostSequencer && s.in.Lost != nil && o.Node == s.in.Lost.Node
}

// mayBeOpen reports whether g, of the lost sequencer itself, can be one that the partner never accepted: the last grant, and
// no frame says more of it. A COMMIT names an acceptance, and a later grant or a selection needs one. With OwnKept any choice decides the
// slot, as one of another node's does.
func (s *state) mayBeOpen(g Grant) bool {
	if s.in.Lost.Own == OwnNone || g.Serial != s.in.Frontier.Through || g.Serial <= s.selected {
		return false
	}
	of := s.index.of[g.Ref]
	if s.in.Lost.Own == OwnKept && len(of.choices) > 0 {
		return false
	}
	return !of.result && len(of.selections) == 0 && !slices.ContainsFunc(of.choices, func(c Choice) bool { return c.Commit })
}

// declinedByNext reports whether c is a DECLINE by another reported launch of g's node, whose seal by the sequencer is lost
// with its disk. Whether it counts makes no difference: without a COMMIT on the origin's whole disk g has no effect.
func (s *state) declinedByNext(g Grant, c Choice) bool {
	if s.in.Frontier.Basis != FrontierLostSequencer || c.Commit || c.Ref.Creator.Node != g.Origin.Node || !s.closures[c.Ref.Creator].direct || !s.absent(g) {
		return false
	}
	return len(s.index.of[g.Ref].adoptions) == 0 // else the seal is there, and it decides
}
