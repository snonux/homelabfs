package origintxn

import (
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/selection"
)

// The disk of one node never comes back, that of B or of the third node C, and A lives (docs/spec/Takeover/23-a-new-partner.md, "With
// transactions", and 25-a-third-node-given-up.md; RecoverInput.LostPartners, LostThirds). A
// sent B nothing of its own work that decides anything and was not durable in A's journal first (the data of a write may go ahead of its sync; without the
// choice it decides nothing), and it alone selects and answers. So what B had in memory
// was never more than A's journal has, and A, which reported itself, is the memory holder of all others and its own witness. What can be missing
// is the end of the journal of the node that is given up: a slot of it is decided by its choice if any disk has that, has no effect if A never
// selected it, and waits if A did.

// givesUpBesideA sets the node that is given up under c, by what the evidence says of it.
func (c *lineage) givesUpBesideA(partner, third bool) error {
	a, b := c.authority.Sequencer, c.authority.OwnerPartner
	switch {
	case partner && third, c.lost && (partner || third):
		return fmt.Errorf("%w: two nodes are said to be lost under one authority", ErrContradiction)
	case partner:
		c.givenUp = &b.Node
	case third:
		rest := slices.DeleteFunc(slices.Clone(c.authority.Admitted), func(n record.UUID) bool { return n == a.Node || n == b.Node })
		if len(rest) != 1 {
			return fmt.Errorf("%w: the third node is said to be lost, and the authority has %d such nodes", ErrContradiction, len(rest))
		}
		c.givenUp = &rest[0]
	}
	return nil
}

// checkGivenUp holds what the evidence has against the word that the disk of that node is lost and that A reported itself.
func (c *lineage) checkGivenUp(in RecoverInput) error {
	if c.givenUp == nil {
		return nil
	}
	gone := *c.givenUp
	for _, j := range in.Journals {
		for _, raw := range j.Frames {
			if j.Node != gone {
				break
			}
			if ref, err := record.NormalReference(raw); err != nil || c.has(ref.Stream) { // later frames are there if the node came back
				return fmt.Errorf("%w: the disk of node %x is said to be lost, and its journal is in the evidence", ErrContradiction, gone[:4])
			}
		}
	}
	switch {
	case slices.ContainsFunc(c.disks, func(d selection.Disk) bool { return d.Node == gone }):
		return fmt.Errorf("%w: the disk of node %x is said to be lost, and it is in the evidence", ErrContradiction, gone[:4])
	case !c.copied(in, gone):
		return fmt.Errorf("%w: the disk of node %x is lost, and nothing says what its memory holder A has of its journal", ErrWaiting, gone[:4])
	}
	if b := c.authority.OwnerPartner; gone == b.Node && !slices.Contains(in.Gone, b) {
		return fmt.Errorf("%w: the disk of B is said to be lost, and its launch %x of node %x has not ended", ErrWaiting, b.Incarnation[:4], b.Node[:4])
	}
	for _, n := range c.authority.Admitted { // a copy instead of one is no whole disk
		if n != gone && !slices.ContainsFunc(c.disks, func(d selection.Disk) bool { return d.Node == n }) {
			return fmt.Errorf("%w: the disk of node %x is lost, and that of node %x is not there either", ErrWaiting, gone[:4], n[:4])
		}
	}
	return nil
}

// grantsOfLiving puts the grants in the journal of an A that stayed into the ledger. The witness of its disk names none of them: all are in
// that journal, and a second copy would be as large as all data. A third node that is given up has no launch in the authority, so each one
// that A granted something has to have ended.
func (e *evidence) grantsOfLiving(in RecoverInput) error {
	for _, c := range e.chains {
		if c.givenUp == nil {
			continue
		}
		for _, j := range in.Journals {
			if j.Node != c.authority.Sequencer.Node {
				continue
			}
			for _, raw := range j.Frames {
				ref, err := record.NormalReference(raw)
				if err != nil {
					return fmt.Errorf("%w: %v", ErrContradiction, err)
				}
				if !c.has(ref.Stream) || ref.Creator != c.authority.Sequencer || ref.Kind != record.NormalGrantKind && !phaseKind(ref.Kind) {
					continue
				}
				g, err := decodeGrant(raw)
				if err != nil {
					return fmt.Errorf("%w: a grant of A: %v", ErrContradiction, err)
				}
				if g.header.Slot.Authority != c.hash {
					return fmt.Errorf("%w: a grant of A in a stream of another authority", ErrContradiction)
				}
				if to := g.header.OriginLaunch; to.Node == *c.givenUp && !slices.Contains(in.Gone, to) {
					return fmt.Errorf("%w: the disk of node %x is said to be lost, and its launch %x, which has slot %d, has not ended", ErrWaiting, to.Node[:4], to.Incarnation[:4], g.header.Slot.Serial)
				}
				old := g.header.Slot.Serial <= c.base()
				if old != c.below(g.ref) {
					return fmt.Errorf("%w: the grant of slot %d is on the other side of the start's source cut than its slot", ErrContradiction, g.header.Slot.Serial)
				}
				if !old {
					c.ledger = append(c.ledger, g)
				}
			}
		}
	}
	return nil
}

// besideA changes the input of Select to the rule for one lost node beside an A that lives.
func (c *lineage) besideA(in *selection.Input) {
	if c.givenUp == nil {
		return
	}
	a, gone := c.authority.Sequencer, *c.givenUp
	in.Frontier.Basis, in.LostPartner = selection.FrontierLostPartner, &gone
	for i := range in.Equivalents {
		if in.Equivalents[i].Missing.Node == gone {
			in.Equivalents[i].Proof = selection.FrontierLostPartner
		}
	}
	reported := func(r selection.Report) bool { return r.Coverage().Origin == a }
	if !slices.ContainsFunc(in.Reports, reported) { // it had no slot of its own, and reported itself all the same
		in.Reports = append(in.Reports, selection.CloseReport{OriginCloseReport: record.OriginCloseReport{Origin: a, Reporter: a, State: 3}})
	}
}
