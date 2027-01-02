package takeover

// An attempt in which the owner stays, as it lives (docs/spec/Takeover/23-a-new-partner.md, task n15, and 25-a-third-node-given-up.md, task hb5).
// Either B alone is lost, and the third node is the next partner, or the third node alone is, and B stays the partner. The attempt is that of a
// takeover, with the same steps in the same order, but A itself leads it and is the next sequencer in its present launch. So A promises, is closed
// and reports like any node of a pair, and the lost node is excluded as a lost A is. The volume rests from D3 to V1.

import (
	"errors"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/selection"
	"git.buetow.org/homelabfs/internal/recovery/survey"
)

// NeedsTakeover is the way on where A cannot stay.
const NeedsTakeover = "a takeover without --owner-stays, at node C, with the node of A as the lost one. It needs the node of B up with its disk"

// Third is the node of a that keeps a copy and has no role, false if there is not exactly one. A fourth node without a copy is none: each attempt
// gives that one up.
func Third(a record.NormalAuthority) (record.UUID, bool) {
	if len(a.Volumes) != 1 {
		return record.UUID{}, false
	}
	rest := slices.DeleteFunc(slices.Clone(a.Volumes[0].Replicas), func(n record.UUID) bool { return n == a.Sequencer.Node || n == a.OwnerPartner.Node })
	if len(rest) != 1 {
		return record.UUID{}, false
	}
	return rest[0], true
}

// ownerStays is what the command and the authority alone say against an attempt in which A stays.
func (l *lines) ownerStays(cmd Command, a record.NormalAuthority, self record.Launch) {
	switch third, ok := Third(a); {
	case cmd.LostNode == a.OwnerPartner.Node || ok && cmd.LostNode == third:
	case !ok:
		l.add(BlockLostNotB, "make a plan, and name exactly what is to end", "node %s is named, and the owner is to stay: with %d volumes, or other than three copies, that gives up its partner B alone, %s", cmd.LostNode, len(a.Volumes), a.OwnerPartner.Node)
	default:
		l.add(BlockLostNotB, "make a plan, and name exactly what is to end", "node %s is named, and the owner is to stay: that gives up its partner B, %s, or the third node, %s", cmd.LostNode, a.OwnerPartner.Node, third)
	}
	switch {
	case self == a.Sequencer:
	case self.Node == a.Sequencer.Node:
		l.add(BlockOwnLaunch, NeedsTakeover, "this node runs as launch %s, but the authority names %s as A: the memory of that one is gone, so it cannot stay the owner", self.Incarnation, a.Sequencer.Incarnation)
	default:
		l.add(BlockNotOnA, "give it on node "+a.Sequencer.Node.String()+", which is A. If A does not live either, "+NeedsTakeover, "this node is not A, and only an A that lives can stay the owner")
	}
	if cmd.Cold {
		l.add(BlockNotCold, "give the command without --cold, or without --owner-stays", "behind a cold start no A lives that could stay the owner")
	}
}

// besideOwner is S4 for a node whose disk never comes, beside an A that lives.
func besideOwner(s Survey) ([]selection.Equivalent, error) {
	var said []record.OriginCloseReport
	for _, set := range s.Sets {
		said = append(said, set.Records...)
	}
	proven, err := survey.LostPartner(survey.Attempt{Authority: s.Authority, Promise: s.Promise, Excluded: s.Excluded}, s.Missing, said)
	if errors.Is(err, survey.ErrNotProven) {
		err = &passing{"partner-not-proven", err}
	}
	return proven, err
}
