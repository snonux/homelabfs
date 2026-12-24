package origintxn

import (
	"fmt"
	"maps"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/selection"
)

// A grant without a choice has no effect only if somebody else than its origin bears that
// out ("A seal can end too early", docs/spec/Takeover, part 1). Either the memory holder of
// every admitted origin sealed what it retained: A selects nothing that this one has not
// accepted. Or the sealed disks of all admitted nodes are there, and selection.Select holds
// each journal against them.

// end takes the place of a frame into the journals that the evidence has of c.
func (c *lineage) end(ref record.NormalRef) {
	i := slices.IndexFunc(c.ends, func(e selection.End) bool { return e.Stream == ref.Stream })
	if i < 0 {
		i = len(c.ends)
		c.ends = append(c.ends, selection.End{Stream: ref.Stream, First: 1, Frames: map[uint64]record.NormalRef{}})
	}
	e := &c.ends[i]
	e.Through, e.Frames[ref.Sequence] = max(e.Through, ref.Sequence), ref
}

// witnesses sorts the sealed disks and the grants of the ledger by their authority.
func (e *evidence) witnesses(in RecoverInput) error {
	for _, w := range in.Witnesses {
		c := e.chains[w.Authority]
		if c == nil {
			return fmt.Errorf("%w: a sealed disk for an authority that was never installed before", ErrContradiction)
		}
		c.disks = append(c.disks, w.Disk)
		for _, raw := range w.Ledger {
			g, err := decodeGrant(raw)
			if err != nil {
				return fmt.Errorf("%w: a ledger: %v", ErrContradiction, err)
			}
			if w.Disk.Node != c.authority.Sequencer.Node || g.ref.Creator != c.authority.Sequencer || g.header.Slot.Authority != c.hash {
				return fmt.Errorf("%w: a ledger with a grant that is not its sequencer's", ErrContradiction)
			}
			c.ledger = append(c.ledger, g)
		}
	}
	return nil
}

// survey puts the disks into the input of Select, and returns the nodes whose disk is gone:
// a copy replaces their journal. Any other node without a sealed disk makes Select wait,
// unless the holders of all origins sealed their copies.
func (c *lineage) survey(in RecoverInput, out *selection.Input) (map[record.UUID]bool, error) {
	copied := func(node record.UUID) bool {
		return slices.ContainsFunc(in.Equivalents, func(e Equivalent) bool { return e.Missing == node && e.Authority == c.hash })
	}
	all := !slices.ContainsFunc(c.authority.Admitted, func(n record.UUID) bool { return !copied(n) })
	out.Admitted, out.Disks = c.authority.Admitted, slices.Clone(c.disks)
	gone := map[record.UUID]bool{}
	for _, node := range c.authority.Admitted {
		i := slices.IndexFunc(out.Disks, func(d selection.Disk) bool { return d.Node == node })
		switch {
		case i >= 0:
			if err := c.whole(out.Disks[i]); err != nil {
				return nil, err
			}
			if copied(node) {
				out.Disks[i] = c.complete(out.Disks[i])
			}
		case all:
			out.Disks = append(out.Disks, c.complete(selection.Disk{Node: node}))
		case copied(node) && !slices.ContainsFunc(in.Journals, func(j Journal) bool { return j.Node == node }):
			gone[node] = true
		}
	}
	return gone, nil
}

// complete adds to d's own journals the frames that the copy of its memory holder has: a
// lost end that is there again is no loss.
func (c *lineage) complete(d selection.Disk) selection.Disk {
	d.Ends = slices.Clone(d.Ends)
	for _, e := range c.ends {
		if e.Stream.Origin != d.Node {
			continue
		}
		i := slices.IndexFunc(d.Ends, func(x selection.End) bool { return x.Stream == e.Stream })
		if i < 0 {
			d.Ends = append(d.Ends, e)
			continue
		}
		frames := maps.Clone(e.Frames)
		maps.Copy(frames, d.Ends[i].Frames)
		d.Ends[i].Through, d.Ends[i].Frames = max(d.Ends[i].Through, e.Through), frames
	}
	return d
}

// whole refuses a journal, with the copy of it if there is one, that is without a frame of
// its sealed disk.
func (c *lineage) whole(d selection.Disk) error {
	for _, e := range d.Ends {
		have := map[uint64]record.NormalRef{}
		if i := slices.IndexFunc(c.ends, func(x selection.End) bool { return x.Stream == e.Stream }); i >= 0 {
			have = c.ends[i].Frames
		}
		for n, ref := range e.Frames {
			switch ref.Kind {
			case record.NormalFragmentKind, record.NormalChoiceKind, record.NormalResultKind:
				if have[n] != ref {
					return fmt.Errorf("%w: frame %d of origin %x is on its sealed disk and not in its journal", ErrWaiting, n, d.Node[:4])
				}
			}
		}
	}
	return nil
}

// closeOrigins says how each origin's lifetimes are closed: a journal that is there was
// sealed, one behind a copy has an equivalent.
func closeOrigins(in *selection.Input, last map[record.Launch]uint64, gone map[record.UUID]bool) {
	for node := range gone {
		if !slices.ContainsFunc(in.Grants, func(g selection.Grant) bool { return g.Origin.Node == node }) {
			last[record.Launch{Node: node}] = 0
		}
	}
	for l, serial := range last {
		if !gone[l.Node] {
			in.Reports = append(in.Reports, selection.CloseReport{OriginCloseReport: record.OriginCloseReport{Origin: l, Reporter: l, State: 3, IssuedThrough: serial}})
			continue
		}
		in.Origins, in.Excluded = append(in.Origins, l), append(in.Excluded, l)
		in.Equivalents = append(in.Equivalents, selection.Equivalent{Missing: l, IssuedThrough: in.Frontier.Through, Proof: selection.FrontierSurvey})
	}
}
