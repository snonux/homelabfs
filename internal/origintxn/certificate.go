package origintxn

import (
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/selection"
)

// A's certificate stands for the choice of an origin whose disk is not in the evidence
// (part 10 of the transactions, item 2, "O is gone too"). A writes a certificate
// (SlotSelection) only behind the acceptance of O's choice by M, which is A for another
// origin, and it names the choice and its outcome. The grant and the certificate are
// durable in A's stream before A sends them (G-13, option (a)), so A's journal has every
// grant and every certificate that led to an answer: a grant of O without a certificate
// was answered to nobody. Such a grant is not decided here. It waits for O's disk.

// certificate is one SlotSelection of an authority's sequencer in its own journal.
type certificate struct {
	ref       record.NormalRef
	selection record.SlotSelection
}

// certificate notes a SlotSelection in a journal. One that the sequencer of its authority
// did not create proves nothing and is not counted.
func (e *evidence) certificate(ref record.NormalRef, p record.SlotSelection) {
	c := e.chains[p.Slot.Authority]
	if c == nil || ref.Creator != c.authority.Sequencer {
		return
	}
	if c.certificates == nil {
		c.certificates = map[record.NormalRef][]certificate{}
	}
	c.certificates[p.Grant] = append(c.certificates[p.Grant], certificate{ref, p})
}

// certifiable reports whether A's certificates may stand for the journal of node, which is
// not in the evidence and has no copy: only for another origin and with the reading on,
// with A's own journal and A's sealed disk, which has A's ledger, and with A's launch
// ended. A that lives still holds in RAM what it accepted, and is asked to seal it.
func (c *lineage) certifiable(in RecoverInput, node record.UUID) bool {
	a := c.authority.Sequencer
	return in.OthersWrites && node != a.Node && slices.Contains(in.Gone, a) &&
		slices.ContainsFunc(in.Journals, func(j Journal) bool { return j.Node == a.Node }) &&
		slices.ContainsFunc(c.disks, func(d selection.Disk) bool { return d.Node == a.Node })
}

// certify takes, for every admitted node without a journal and without a copy, the choices
// that A's certificates name for its ordinary writes. Any other grant of such a node stays
// without a choice, and the selection waits for it: uncertified names the first.
func (c *lineage) certify(in RecoverInput) error {
	for _, node := range c.authority.Admitted {
		if c.copied(in, node) || slices.ContainsFunc(in.Journals, func(j Journal) bool { return j.Node == node }) || !c.certifiable(in, node) {
			continue
		}
		if c.certified == nil {
			c.certified = map[record.UUID]bool{}
		}
		c.certified[node] = true
		for _, g := range c.ledger {
			if g.header.OriginLaunch.Node != node {
				continue
			}
			if err := c.certifyGrant(g); err != nil {
				return err
			}
		}
	}
	return nil
}

// certifyGrant takes the choice that A's certificate names for g, a grant in A's ledger
// whose origin's journal is not in the evidence. Two certificates that differ, and one
// that does not fit the grant, are a contradiction.
func (c *lineage) certifyGrant(g grant) error {
	certs := c.certificates[g.ref]
	if len(certs) == 0 || !c.othersWrite(g) {
		if c.uncertified == nil || g.header.Slot.Serial < c.uncertified.header.Slot.Serial {
			c.uncertified = &g
		}
		return nil
	}
	s := certs[0].selection
	for _, x := range certs[1:] {
		if x.selection.Outcome != s.Outcome || x.selection.Choice != s.Choice {
			return fmt.Errorf("%w: two certificates of A for serial %d", ErrContradiction, g.header.Slot.Serial)
		}
	}
	if s.Slot != g.header.Slot || s.Choice.Stream != g.header.Origin || s.Choice.Creator != g.header.OriginLaunch {
		return fmt.Errorf("%w: a certificate of A that does not fit its grant at serial %d", ErrContradiction, g.header.Slot.Serial)
	}
	choice := selection.Choice{Ref: s.Choice, Grant: g.ref, Commit: s.Outcome == 1}
	c.grants[g.ref], c.chosen[g.ref] = g, s.Choice
	c.choices, c.selections = append(c.choices, choice), append(c.selections, selection.SelectionOf(certs[0].ref, s))
	// The origin's journal was durable up to this choice: M accepted it, and the certificate
	// says so. The frames themselves are not needed, the grant in A's ledger has the redo.
	c.cover(s.Choice)
	return nil
}

// waitsForDisk names what a wait is for when a grant of an origin without a disk has no
// certificate.
func (c *lineage) waitsForDisk(err error) error {
	if g := c.uncertified; g != nil {
		node := g.header.OriginLaunch.Node
		return fmt.Errorf("%w: serial %d of origin %x has no certificate of A, so only the disk of node %x says what it chose: hand it in", err, g.header.Slot.Serial, node[:4], node[:4])
	}
	return err
}
