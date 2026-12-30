package origintxn

import (
	"crypto/sha256"
	"fmt"
	"maps"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/selection"
)

// A start inside an authority (docs/spec/Transactions/12-a-checkpoint-while-a-runs.md, item 6,
// 6b): the recovery reads of that authority only what lies behind the start's source cuts.

// inside is what a start says of the authority that it is inside of.
type inside struct {
	record.MixedInside
	cut     record.SelectedRef
	history record.Hash // the digest at cut
	sources map[record.OriginStream]record.SourceCut
	highest uint64
	alive   []record.UUID
	dropped map[record.UUID][][]byte // the frames up to the cuts that are there still, by node
}

func insideOf(cp record.MixedClosureCheckpoint) *inside {
	b := &inside{MixedInside: *cp.Mixed.Inside, cut: cp.Manifest.Cut, history: cp.Mixed.History, sources: map[record.OriginStream]record.SourceCut{}, dropped: map[record.UUID][][]byte{}}
	for _, s := range cp.Manifest.Sources {
		b.sources[s.Stream] = s
	}
	for _, s := range cp.Mixed.Highest {
		if s.Authority == cp.Manifest.Authority {
			b.highest = s.Serial
		}
	}
	for _, a := range cp.Mixed.Start.Alive {
		if a.Authority == cp.Manifest.Authority {
			b.alive = a.Nodes
		}
	}
	return b
}

// base is the serial of the slot that c is read behind, zero for all of it.
func (c *lineage) base() uint64 {
	if c.from == nil {
		return 0
	}
	return c.from.cut.Slot.Serial
}

// below reports whether ref lies within the source cuts of the start inside c.
func (c *lineage) below(ref record.NormalRef) bool {
	return c.from != nil && ref.Sequence <= c.from.sources[ref.Stream].Through
}

// begins lets c begin behind b. The frame at each source cut stands for all below it.
func (c *lineage) begins(b *inside) {
	c.from, c.opened = b, slices.Clone(b.Opened)
	for _, s := range b.sources {
		if s.Last != nil {
			c.cover(*s.Last)
			c.end(*s.Last)
		}
	}
}

// split parts the frames of one node at the source cuts.
func (b *inside) split(frames [][]byte) (below, behind [][]byte, err error) {
	for _, raw := range frames {
		ref, err := record.NormalReference(raw)
		if err != nil {
			return nil, nil, fmt.Errorf("%w: %v", ErrContradiction, err)
		}
		s := b.sources[ref.Stream]
		if ref.Sequence > s.Through {
			behind = append(behind, raw)
			continue
		}
		if ref.Sequence == s.Through && ref != *s.Last {
			return nil, nil, fmt.Errorf("%w: journal %v has another frame %d than the start", ErrContradiction, ref.Stream, ref.Sequence)
		}
		below = append(below, raw)
	}
	return below, behind, nil
}

// whole puts together what there still is of node under the authority: the copy's frames below
// the source cuts, those of the journal that the copy lacks, and frames, all behind the cuts.
func (b *inside) whole(node record.UUID, copied, frames [][]byte) [][]byte {
	out, has := slices.Clone(copied), map[record.Hash]bool{}
	for _, raw := range copied {
		has[sha256.Sum256(raw)] = true
	}
	for _, raw := range b.dropped[node] {
		if !has[sha256.Sum256(raw)] {
			out = append(out, raw)
		}
	}
	return append(out, frames...)
}

// disk is d without what it says of frames up to the source cuts: they may be trimmed. Its own
// journals must reach the cuts, or it came back in an older state than the start was made in.
func (b *inside) disk(d selection.Disk) (selection.Disk, error) {
	d.Ends, d.Statements = slices.Clone(d.Ends), slices.Clone(d.Statements)
	for _, s := range b.sources {
		if s.Stream.Origin != d.Node || s.Last == nil {
			continue
		}
		i := slices.IndexFunc(d.Ends, func(e selection.End) bool { return e.Stream == s.Stream })
		if i < 0 || d.Ends[i].Through < s.Through {
			return d, fmt.Errorf("%w: the disk of node %x has journal %v not up to frame %d, where the start cuts it: it is in an older state", ErrWaiting, d.Node[:4], s.Stream, s.Through)
		}
		e := &d.Ends[i]
		if ref, ok := e.Frames[s.Through]; ok && ref != *s.Last {
			return d, fmt.Errorf("%w: the disk of node %x has another frame %d in journal %v than the start", ErrContradiction, d.Node[:4], s.Through, s.Stream)
		}
		if e.Frames = maps.Clone(e.Frames); e.Frames == nil {
			e.Frames = map[uint64]record.NormalRef{}
		}
		e.Frames[s.Through] = *s.Last
	}
	for i, s := range d.Statements {
		if s.Frame != nil && s.Frame.Sequence < b.sources[s.Stream].Through {
			d.Statements[i].Frame = nil
		}
	}
	return d, nil
}

// rests refuses a slot right behind the start that does not rest on the start's own slot.
func (c *lineage) rests() error {
	if c.from == nil {
		return nil
	}
	for _, g := range slices.Concat(slices.Collect(maps.Values(c.grants)), c.ledger) {
		if p := g.header.Predecessor; g.header.Slot.Serial == c.base()+1 && (p == nil || *p != c.from.cut) {
			return fmt.Errorf("%w: slot %d does not rest on the slot that the start is at", ErrContradiction, g.header.Slot.Serial)
		}
	}
	return nil
}

// session is the session whose opening is the frame ref of c, also below a start.
func (c *lineage) session(ref record.NormalRef, r *Recovered) (recoveredSession, bool) {
	if open, ok := c.grants[ref].rec.Payload.(record.TxnSession); ok {
		return recoveredSession{id: sessionID(open)}, true
	}
	i := slices.IndexFunc(c.opened, func(o record.MixedOpened) bool { return o.Frame == ref })
	if i < 0 {
		return recoveredSession{}, false
	}
	k := slices.IndexFunc(r.sessions, func(s recoveredSession) bool { return s.operation == c.opened[i].Operation })
	if k < 0 {
		return recoveredSession{}, false
	}
	return r.sessions[k], true
}
