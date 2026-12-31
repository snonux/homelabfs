package origintxn

import (
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/selection"
)

// The disk of A never comes back (docs/spec/Transactions/16-the-takeover-of-a-daemon.md, item 4; RecoverInput.Lost). An origin
// answers only behind its own sync, and B's set has all that B accepted of A's own work. So whole disks of all the other nodes
// and that set prove that a grant without a choice in them was never selected, and nobody waits for A's ledger.

// checkLost holds what the evidence has against the word that A's disk is lost.
func (c *lineage) checkLost(in RecoverInput) error {
	if !c.lost {
		return nil
	}
	gone := c.authority.Sequencer.Node
	for _, j := range in.Journals {
		for _, raw := range j.Frames {
			if j.Node != gone {
				break
			}
			if ref, err := record.NormalReference(raw); err != nil || c.has(ref.Stream) { // later frames are there if the node came back
				return fmt.Errorf("%w: the disk of A (node %x) is said to be lost, and its journal is in the evidence", ErrContradiction, gone[:4])
			}
		}
	}
	switch {
	case slices.ContainsFunc(c.disks, func(d selection.Disk) bool { return d.Node == gone }):
		return fmt.Errorf("%w: the disk of A (node %x) is said to be lost, and it is in the evidence", ErrContradiction, gone[:4])
	case !c.copied(in, gone):
		return fmt.Errorf("%w: the disk of A (node %x) is lost, and nothing has what its memory holder B kept of A's own work", ErrOwnUndecided, gone[:4])
	case !slices.Contains(in.Gone, c.authority.Sequencer):
		return fmt.Errorf("%w: the disk of A is said to be lost, and its launch %x of node %x has not ended", ErrWaiting, c.authority.Sequencer.Incarnation[:4], gone[:4])
	}
	for _, n := range c.authority.Admitted { // a copy instead of one is no whole disk
		if n != gone && !slices.ContainsFunc(c.disks, func(d selection.Disk) bool { return d.Node == n }) {
			return fmt.Errorf("%w: the disk of A is lost, and that of node %x is not there either", ErrWaiting, n[:4])
		}
	}
	return nil
}

// grantsOfLost puts the grants of a lost A that the copies of its journal have into the ledger. One of them that is not there
// has no choice either, as nobody has it.
func (e *evidence) grantsOfLost(in RecoverInput) error {
	for _, x := range in.Equivalents {
		c := e.chains[x.Authority]
		if c == nil || !c.lost || x.Missing != c.authority.Sequencer.Node {
			continue
		}
		for _, raw := range x.Frames {
			ref, err := record.NormalReference(raw)
			if err != nil {
				return fmt.Errorf("%w: %v", ErrContradiction, err)
			}
			if ref.Creator != c.authority.Sequencer || ref.Kind != record.NormalGrantKind && !phaseKind(ref.Kind) {
				continue
			}
			g, err := decodeGrant(raw)
			if err != nil {
				return fmt.Errorf("%w: a grant of the lost A: %v", ErrContradiction, err)
			}
			if g.header.Slot.Authority != c.hash {
				return fmt.Errorf("%w: a grant of the lost A for another authority", ErrContradiction)
			}
			if g.header.Slot.Serial > c.base() && !slices.ContainsFunc(c.ledger, func(o grant) bool { return o.ref == g.ref }) {
				c.ledger = append(c.ledger, g)
			}
		}
	}
	return nil
}

// withoutA changes the input of Select to the rule for a lost A.
func (c *lineage) withoutA(in *selection.Input) {
	if !c.lost {
		return
	}
	gone := c.authority.Sequencer.Node
	in.Frontier.Basis, in.Lost = selection.FrontierLostSequencer, &selection.LostSequencer{Node: gone, Own: selection.OwnKept}
	for i := range in.Equivalents {
		if in.Equivalents[i].Missing.Node == gone {
			in.Equivalents[i].Proof = selection.FrontierLostSequencer
		}
	}
}
