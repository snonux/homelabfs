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
		if c.from != nil {
			disk, lost, err := c.from.disk(w.Disk)
			if err != nil {
				return err
			}
			if w.Disk = disk; lost != nil {
				c.shorts = append(c.shorts, *lost)
			}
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
			if old := g.header.Slot.Serial <= c.base(); old != c.below(g.ref) {
				return fmt.Errorf("%w: the grant of slot %d is on the other side of the start's source cut than its slot", ErrContradiction, g.header.Slot.Serial)
			} else if !old {
				c.ledger = append(c.ledger, g)
			}
		}
	}
	return nil
}

// open returns the only grant behind the last chosen slot, if it is the next one and there
// is exactly one.
func (c *lineage) open() (ref record.NormalRef, one bool) {
	last := c.base()
	for ref := range c.chosen {
		last = max(last, c.grants[ref].header.Slot.Serial)
	}
	behind := map[record.NormalRef]uint64{}
	for _, g := range slices.Concat(slices.Collect(maps.Values(c.grants)), c.ledger) {
		if serial := g.header.Slot.Serial; serial > last {
			behind[g.ref], ref = serial, g.ref
		}
	}
	return ref, len(behind) == 1 && behind[ref] == last+1
}

// decidedLater reports whether a later authority was started from the history with hash
// baseline: a grant that was chosen under it rests on that. A grant that nobody chose is not
// enough, and neither is an authority that chose nothing: it is passed over.
func (c *lineage) decidedLater(baseline record.Hash) bool {
	for _, next := range c.later {
		if len(next.chosen) == 0 {
			baseline = next.digest(baseline)
			continue
		}
		for ref := range next.chosen {
			if next.grants[ref].header.Baseline != baseline {
				return false
			}
		}
		return true
	}
	return false
}

// fencedBefore reports whether node was positively fenced before c was installed and did not
// come back, see Equivalent.Fence. Each successor inherits the whole FenceLineage, so an old
// fence of a node that came back is in it too: a trace of the node under any authority that has
// the fence, before c or after it, refutes the fence.
func (c *lineage) fencedBefore(in RecoverInput, node record.UUID) bool {
	return slices.ContainsFunc(in.Equivalents, func(e Equivalent) bool {
		return e.Missing == node && e.Authority == c.hash && len(e.Frames) == 0 && e.Fence != (record.Hash{}) &&
			slices.Contains(c.authority.FenceLineage, e.Fence) &&
			!in.Start.alive(in.skipped, e.Fence, node) &&
			!slices.ContainsFunc(c.all, func(x *lineage) bool {
				return slices.Contains(x.authority.FenceLineage, e.Fence) && x.alive(node)
			})
	})
}

// alive reports whether the evidence has a trace of a launch of node under c: a role, a frame
// of its own of whatever kind, a grant to it, or a disk that names one of its frames.
func (c *lineage) alive(node record.UUID) bool {
	own := func(s record.OriginStream) bool { return s.Origin == node }
	if c.from != nil && slices.Contains(c.from.alive, node) || node == c.authority.Sequencer.Node || node == c.authority.OwnerPartner.Node || slices.ContainsFunc(c.streams, own) {
		return true
	}
	for _, g := range slices.Concat(slices.Collect(maps.Values(c.grants)), c.ledger) {
		if g.header.OriginLaunch.Node == node {
			return true
		}
	}
	return slices.ContainsFunc(c.disks, func(d selection.Disk) bool {
		return slices.ContainsFunc(d.Ends, func(e selection.End) bool { return own(e.Stream) && e.Through > 0 }) ||
			slices.ContainsFunc(d.Statements, func(s selection.Statement) bool { return own(s.Stream) && (s.Through > 0 || s.Frame != nil) }) ||
			d.Node == node && (d.Selected > 0 || len(d.Statements) > 0)
	})
}

// has reports whether s is a stream of c's epochs.
func (c *lineage) has(s record.OriginStream) bool {
	return slices.ContainsFunc(c.authority.Volumes, func(v record.NormalVolume) bool {
		return v.Volume == s.Volume && v.Generation == s.Generation && v.Configuration == s.Configuration && v.Epoch == s.Epoch
	})
}

// copied reports whether the memory holder of node sealed a copy for c. A record of a place
// (Equivalent.EndsAt) is none.
func (c *lineage) copied(in RecoverInput, node record.UUID) bool {
	return Copied(in.Equivalents, c.hash, node)
}

// unledgered reports whether the ledger is missing and not all copies are there instead.
func (c *lineage) unledgered(in RecoverInput) bool {
	disk := slices.ContainsFunc(c.disks, func(d selection.Disk) bool { return d.Node == c.authority.Sequencer.Node })
	return !disk && !c.lost && slices.ContainsFunc(c.authority.Admitted, func(n record.UUID) bool { return !c.copied(in, n) })
}

// survey puts the disks into the input of Select, and returns the nodes whose disk is gone:
// a copy replaces their journal. Any other node without a sealed disk makes Select wait,
// unless the holders of all origins sealed their copies.
func (c *lineage) survey(in RecoverInput, out *selection.Input) (map[record.UUID]bool, error) {
	copied := func(node record.UUID) bool { return c.copied(in, node) }
	all := !slices.ContainsFunc(c.authority.Admitted, func(n record.UUID) bool { return !copied(n) })
	out.Admitted, out.Disks = c.authority.Admitted, slices.Clone(c.disks)
	gone := map[record.UUID]bool{}
	for _, node := range c.authority.Admitted {
		i := slices.IndexFunc(out.Disks, func(d selection.Disk) bool { return d.Node == node })
		switch {
		case c.lost && node == c.authority.Sequencer.Node, c.lostB && node == c.authority.OwnerPartner.Node: // its node can have a journal of a later authority
			gone[node] = true
		case c.certified[node]: // it has a sealed disk, see certifiable
			if err := c.whole(out.Disks[i]); err != nil {
				return nil, err
			}
			c.unheld(out.Disks, node)
			gone[node] = true // an equivalent closes its lifetimes: nothing of it is absent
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
			if c.fencedBefore(in, node) { // its disk has no word about c
				out.Disks = append(out.Disks, selection.Disk{Node: node})
				continue
			}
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
// its sealed disk, and a ledger that is without a grant of its sequencer's disk.
func (c *lineage) whole(d selection.Disk) error {
	for _, e := range d.Ends {
		have := map[uint64]record.NormalRef{}
		if i := slices.IndexFunc(c.ends, func(x selection.End) bool { return x.Stream == e.Stream }); i >= 0 {
			have = c.ends[i].Frames
		}
		for n, ref := range e.Frames {
			if c.below(ref) {
				continue
			}
			switch ref.Kind {
			case record.NormalFragmentKind, record.NormalChoiceKind, record.NormalResultKind:
				if have[n] != ref {
					return fmt.Errorf("%w: frame %d of origin %x is on its sealed disk and not in its journal", ErrWaiting, n, d.Node[:4])
				}
			}
			if d.Node == c.authority.Sequencer.Node && (ref.Kind == record.NormalGrantKind || phaseKind(ref.Kind)) &&
				!slices.ContainsFunc(c.ledger, func(g grant) bool { return g.ref == ref }) {
				return fmt.Errorf("%w: grant %d is on the sealed disk of the sequencer and not in the ledger", ErrWaiting, n)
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

// Copied reports whether kept has a copy for node under authority. A record of a place
// (Equivalent.EndsAt) is none: it stands for no disk and no journal. Every spot that asks
// "did a copy come in" asks here (M1 of the review of O1 to O3).
func Copied(kept []Equivalent, authority record.Hash, node record.UUID) bool {
	return slices.ContainsFunc(kept, func(e Equivalent) bool {
		return e.Authority == authority && e.Missing == node && e.EndsAt == nil
	})
}
