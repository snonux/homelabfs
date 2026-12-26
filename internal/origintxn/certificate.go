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

// certifiable reports whether A's certificates may stand for choices that the journal of
// node lacks: only for another origin and with the reading on, with A's own journal and A's
// sealed disk, which has A's ledger, with A's launch ended (an A that lives still holds in
// RAM what it accepted, and is asked to seal it), and with the journal and the sealed disk
// of node itself.
//
// That last condition is O1 of the review of slice 5a. A certificate proves its own slot,
// and no number of them proves that A's journal is whole: a disk of A that came back in an
// older state lacks the last grants and their certificates and looks like a shorter
// history. Something else than A's journal must say how far A's stream went, at least up
// to every grant to node. Only node's own sealed disk does: it names each frame of A that
// node received, so the selection finds a journal of A that ends before one. B's copy does
// not: A does not wait for B before it sends a grant to another origin, so B may lag behind
// an answered write. Without node's disk the recovery waits (covered).
func (c *lineage) certifiable(in RecoverInput, node record.UUID) bool {
	a := c.authority.Sequencer
	has := func(n record.UUID) bool {
		return slices.ContainsFunc(in.Journals, func(j Journal) bool { return j.Node == n }) &&
			slices.ContainsFunc(c.disks, func(d selection.Disk) bool { return d.Node == n })
	}
	return in.OthersWrites && node != a.Node && slices.Contains(in.Gone, a) && has(a.Node) && has(node)
}

// certify takes the choices that A's certificates name for the ordinary writes of an
// admitted node whose own journal lost them (H4 of the review of part 10's text). Such a
// journal is not whole: what it still has is read, it is not held against what the disks
// say of it (survey), and nothing of it is taken for absent. Any other grant of such a node
// stays without a choice, and the selection waits for it: uncertified names the first. A
// choice in a journal against its certificate is a contradiction.
func (c *lineage) certify(in RecoverInput) error {
	if !in.OthersWrites {
		return nil
	}
	for _, node := range c.authority.Admitted {
		if c.copied(in, node) || !c.certifiable(in, node) {
			continue
		}
		own := slices.DeleteFunc(slices.Clone(c.ledger), func(g grant) bool { return g.header.OriginLaunch.Node != node })
		lost, err := c.lostChoice(own)
		if err != nil {
			return err
		}
		if !lost {
			continue
		}
		if c.certified == nil {
			c.certified = map[record.UUID]bool{}
		}
		c.certified[node] = true
		for _, g := range own {
			if _, chosen := c.chosen[g.ref]; chosen {
				continue
			}
			if err := c.certifyGrant(g); err != nil {
				return err
			}
		}
	}
	return nil
}

// lostChoice reports whether one of the grants, all of one node, has a certificate of A and
// no choice in the evidence. A choice that is there must be the one its certificate names,
// with its outcome.
func (c *lineage) lostChoice(own []grant) (lost bool, err error) {
	for _, g := range own {
		certs := c.certificates[g.ref]
		if len(certs) == 0 || !c.othersWrite(g) {
			continue
		}
		ref, chosen := c.chosen[g.ref]
		if !chosen {
			lost = true
			continue
		}
		i := slices.IndexFunc(c.choices, func(x selection.Choice) bool { return x.Ref == ref })
		for _, x := range certs {
			if x.selection.Choice != ref || i < 0 || c.choices[i].Commit != (x.selection.Outcome == 1) {
				return false, fmt.Errorf("%w: the journal of origin %x has another choice for serial %d than A's certificate names", ErrContradiction, g.header.OriginLaunch.Node[:4], g.header.Slot.Serial)
			}
		}
	}
	return lost, nil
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
	c.end(s.Choice)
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

// keeps returns what the successor must make durable of c before it serves (H3 of the
// review of part 10's text): for each node with an ordinary write that was decided from its
// own journal alone, with no certificate of A and no copy, a copy of what that journal has
// of c, under the name of its memory holder. A's certificates cannot decide such a slot, so
// without the copy a later recovery that lacks the node's disk would wait for it for ever,
// over a closure that had served the write. The journal passed the selection, which held
// it against the sealed disks, so it has what its memory holder retained. Nothing is kept
// where the certificates have every chosen slot: the copy has every write of the node
// under c, and that is paid only for a slot that needs it.
func (c *lineage) keeps(in RecoverInput) []Equivalent {
	var out []Equivalent
	for _, node := range c.authority.Admitted {
		alone := slices.ContainsFunc(c.cut, func(slot selection.Slot) bool {
			g := c.grants[slot.Grant]
			_, chosen := c.chosen[slot.Grant]
			return chosen && g.header.OriginLaunch.Node == node && c.othersWrite(g) && len(c.certificates[slot.Grant]) == 0
		})
		if !alone || c.copied(in, node) || len(c.journals[node]) == 0 {
			continue
		}
		out = append(out, Equivalent{Authority: c.hash, Holder: memoryHolder(c.authority, node), Missing: node, Frames: slices.Clone(c.journals[node])})
	}
	return out
}

// unheld takes the own journal of a node that lost a certified choice out of the
// comparison of the disks (O2 of the review of slice 5a): no disk's statement about that
// journal is held against it, and its end counts up to the certified choices. Everything
// else that the node's sealed disk says stays in force: the check that the journal has
// what the disk has, the slot it saw selected, what it says of the other nodes' journals,
// and its marks. Those words are what shows a disk of A in an older state.
func (c *lineage) unheld(disks []selection.Disk, node record.UUID) {
	for i, d := range disks {
		d.Statements = slices.DeleteFunc(slices.Clone(d.Statements), func(s selection.Statement) bool { return s.Stream.Origin == node })
		if d.Node == node {
			d = c.complete(d)
		}
		disks[i] = d
	}
}
