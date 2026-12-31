package takeover

// A new partner beside an owner that lives (task n15; docs/spec/Takeover/23-a-new-partner.md): B alone is lost. The attempt is that of a
// takeover, with the same steps in the same order, but A itself leads it and is the next sequencer in its present launch, and the
// third node is the next partner. So A promises, is closed and reports like any node of a pair, and the lost B is excluded as a
// lost A is. The volume rests from D3 to V1.

import (
	"errors"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/selection"
	"git.buetow.org/homelabfs/internal/recovery/survey"
)

// NeedsTakeover is the way on where A cannot stay.
const NeedsTakeover = "a takeover without --owner-stays, at node C, with the node of A as the lost one. It needs the node of B up with its disk"

// NeedsNoStop is for an authority with transactions, whose B had in its memory what no other disk than A's has.
const NeedsNoStop = "leave A and C running, and stop neither while B may come back: no change ends before that. If B was started again, a takeover at C needs the file that homelabfs takeover-journals writes at the stopped node of A"

// ownerStays is what the command and the authority alone say against a new partner.
func (l *lines) ownerStays(cmd Command, a record.NormalAuthority, self record.Launch) {
	if a.OwnerPartner.Node != cmd.LostNode {
		l.add(BlockLostNotB, "make a plan, and name exactly what is to end", "node %s is named, and the owner is to stay, but its partner B is %s", cmd.LostNode, a.OwnerPartner.Node)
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
	if on, _ := a.Runs(); on {
		l.add(BlockTransaction, NeedsNoStop, "the authority runs transactions, and the first version gives no new partner to such a one")
	}
}

// withoutPartner is S4 for a partner whose disk never comes, beside an A that lives.
func withoutPartner(s Survey) ([]selection.Equivalent, error) {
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
