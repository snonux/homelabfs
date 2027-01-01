package origintxn

import (
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/selection"
)

// The disk of B never comes back, and A lives (docs/spec/Takeover/23-a-new-partner.md, "With transactions"; RecoverInput.LostPartners). A
// sent B nothing of its own work that decides anything and was not durable in A's journal first (the data of a write may go ahead of its sync; without the
// choice it decides nothing), and it alone selects and answers. So what B had in memory
// was never more than A's journal has, and A, which reported itself, is the memory holder of all others and its own witness. What can be missing
// is the end of B's own journal: a slot of B's is decided by its choice if any disk has that, has no effect if A never selected it, and waits
// if A did.

// checkLostPartner holds what the evidence has against the word that B's disk is lost and that A reported itself.
func (c *lineage) checkLostPartner(in RecoverInput) error {
	if !c.lostB {
		return nil
	}
	a, b := c.authority.Sequencer, c.authority.OwnerPartner
	if c.lost {
		return fmt.Errorf("%w: both A (node %x) and B (node %x) are said to be lost under one authority", ErrContradiction, a.Node[:4], b.Node[:4])
	}
	for _, j := range in.Journals {
		for _, raw := range j.Frames {
			if j.Node != b.Node {
				break
			}
			if ref, err := record.NormalReference(raw); err != nil || c.has(ref.Stream) { // later frames are there if the node came back
				return fmt.Errorf("%w: the disk of B (node %x) is said to be lost, and its journal is in the evidence", ErrContradiction, b.Node[:4])
			}
		}
	}
	switch {
	case slices.ContainsFunc(c.disks, func(d selection.Disk) bool { return d.Node == b.Node }):
		return fmt.Errorf("%w: the disk of B (node %x) is said to be lost, and it is in the evidence", ErrContradiction, b.Node[:4])
	case !c.copied(in, b.Node):
		return fmt.Errorf("%w: the disk of B (node %x) is lost, and nothing says what its memory holder A has of its journal", ErrWaiting, b.Node[:4])
	case !slices.Contains(in.Gone, b):
		return fmt.Errorf("%w: the disk of B is said to be lost, and its launch %x of node %x has not ended", ErrWaiting, b.Incarnation[:4], b.Node[:4])
	}
	for _, n := range c.authority.Admitted { // a copy instead of one is no whole disk
		if n != b.Node && !slices.ContainsFunc(c.disks, func(d selection.Disk) bool { return d.Node == n }) {
			return fmt.Errorf("%w: the disk of B is lost, and that of node %x is not there either", ErrWaiting, n[:4])
		}
	}
	return nil
}

// grantsOfLiving puts the grants in the journal of an A that stayed into the ledger. The witness of its disk names none of them: all are in
// that journal, and a second copy would be as large as all data.
func (e *evidence) grantsOfLiving(in RecoverInput) error {
	for _, c := range e.chains {
		if !c.lostB {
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

// withoutB changes the input of Select to the rule for a lost B beside an A that lives.
func (c *lineage) withoutB(in *selection.Input) {
	if !c.lostB {
		return
	}
	a, gone := c.authority.Sequencer, c.authority.OwnerPartner.Node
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
