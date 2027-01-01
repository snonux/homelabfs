package selection

import (
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// A node that is admitted and keeps no copy (docs/design/Fourth-node.md, "What a takeover needs of D"). It hands its choice to the
// sequencer only once a node with a copy, and not the sequencer, has confirmed it from its own disk. So every choice of it that was ever selected is
// on one of these disks, and its own one is not needed: a slot of it that is above all that is selected, and of which none of them has the
// choice, was promised to nobody, and its closed origin chooses no more. It has no effect. One at or below a selected slot waits, as then a disk
// lost something. That every disk with a copy is here, but for that of the lost node, is asked of them (checkDisks, checkLost, checkLostPartner).

// ofNoCopy reports whether o is a launch of such a node.
func (s *state) ofNoCopy(o record.Launch) bool { return slices.Contains(s.in.NoCopy, o.Node) }

// withoutCopy reports whether node is such a node, and nothing else stands for a launch of it. One of which nobody knows a launch had no slot.
func (s *state) withoutCopy(node record.UUID) bool {
	if !slices.Contains(s.in.NoCopy, node) {
		return false
	}
	for l, c := range s.closures {
		if l.Node == node && !c.noCopy {
			return false
		}
	}
	return true
}
