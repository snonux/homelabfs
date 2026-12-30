package origintxn

import (
	"fmt"
	"maps"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/selection"
)

// The proof of a checkpoint that A made while it went on (RecoverInput.CheckpointInside;
// docs/spec/Transactions/10-one-order-mixed-chain.md, item 7, 5f).

// inside reports whether the checkpoint names a slot of c below its last one, and may.
func (c *lineage) inside(in RecoverInput) bool {
	n := len(c.cut)
	return in.CheckpointInside && n > 0 && in.Checkpoint.Manifest.Cut.Slot.Serial < c.cut[n-1].Serial
}

// checkInside verifies the checkpoint at its slot inside chains[i], which r has resolved over
// the whole evidence. It folds the history again up to that slot, into a Recovered of its own:
// what comes later (a result, a floor, the end of a session) is not known there, and r is the
// history of all.
func (r *Recovered) checkInside(in RecoverInput, chains []*lineage, i int) error {
	if r.below != nil || in.Checkpoint.Mixed.Start != nil {
		// A recovery that starts at a checkpoint skips the whole of its authority, so
		// the slots behind this one would be lost without an error.
		return fmt.Errorf("%w: no start at a checkpoint inside an authority, and none inside one behind a start", ErrUnsupported)
	}
	at := &Recovered{successor: r.successor, baseline: in.Baseline, frames: map[record.NormalRef][]byte{}}
	c, err := chains[i].upTo(in.Checkpoint.Manifest.Cut.Slot.Serial)
	if err != nil {
		return err
	}
	for _, x := range append(slices.Clone(chains[:i]), c) {
		if err := at.fold(x); err != nil {
			return err
		}
		at.ownWrites(x)
		at.pass(x)
	}
	if err := at.checkCheckpoint(in, c); err != nil {
		return err
	}
	r.checkpointEffects = at.checkpointEffects
	return nil
}

// upTo is c as its A had it once slot serial was over: the slots up to it, and what the
// transactions among them had come to. What a disk says of the later slots stays aside in
// behind, for the source cuts.
func (c *lineage) upTo(serial uint64) (*lineage, error) {
	p := *c
	p.cut = slices.DeleteFunc(slices.Clone(c.cut), func(s selection.Slot) bool { return s.Serial > serial })
	if n := len(p.cut); n == 0 || p.cut[n-1].Serial != serial {
		return nil, fmt.Errorf("%w: checkpoint at a slot that nobody chose", ErrContradiction)
	}
	later := func(g grant) bool { return g.header.Slot.Serial > serial }
	p.behind = map[record.NormalRef]bool{}
	for _, g := range slices.Concat(slices.Collect(maps.Values(c.grants)), c.ledger) {
		if later(g) {
			p.behind[g.ref] = true
		}
	}
	p.grants = maps.Clone(c.grants)
	maps.DeleteFunc(p.grants, func(_ record.NormalRef, g grant) bool { return later(g) })
	p.ledger = slices.DeleteFunc(slices.Clone(c.ledger), later)
	var phases []selection.TxnPhase
	for _, s := range p.cut {
		if _, phase, ok := selection.PhaseOf(s.Grant, p.grants[s.Grant].rec); ok {
			phases = append(phases, phase)
		}
	}
	t := selection.SelectTransactions(selection.TxnInput{Cut: p.cut, Phases: phases})
	if err := blocked(t.Blocks, t.Quarantined()); err != nil {
		return nil, err
	}
	p.verdicts = t.Transactions
	return &p, nil
}

// endsInside are the sealed ends of c cut where the checkpoint cuts each stream. A checkpoint
// counts as covering its cuts whole, so a cut may take in no frame of a later slot: whoever let
// go of the frames below it would lose that slot. Only its grant, choice, fragments,
// certificate and result are looked for. M's acceptance of it stands in A's stream behind the
// grant, and B's is in no journal.
func (c *lineage) endsInside(m record.ClosureCheckpoint, ends sealedEnds) (sealedEnds, error) {
	out := sealedEnds{}
	for _, s := range m.Sources {
		e, ok := ends[s.Stream]
		if !ok || s.Through == 0 {
			continue
		}
		if s.Through > e.Through {
			return nil, fmt.Errorf("%w: checkpoint source %v ends at %d, behind the sealed journal's %d", ErrContradiction, s.Stream, s.Through, e.Through)
		}
		cut := e
		cut.Through, cut.Frames = s.Through, maps.Clone(e.Frames)
		maps.DeleteFunc(cut.Frames, func(n uint64, _ record.NormalRef) bool { return n > s.Through })
		out[s.Stream] = cut
	}
	for ref := range c.framesBehind() {
		if out.contains(ref) {
			return nil, fmt.Errorf("%w: checkpoint source %v takes in frame %d of a later slot", ErrContradiction, ref.Stream, ref.Sequence)
		}
	}
	return out, nil
}

func (c *lineage) framesBehind() map[record.NormalRef]bool {
	out := maps.Clone(c.behind)
	for _, x := range c.choices {
		if c.behind[x.Grant] {
			out[x.Ref] = true
			for _, f := range x.Fragments {
				out[f] = true
			}
		}
	}
	for _, x := range c.results {
		if c.behind[x.Grant] {
			out[x.Ref] = true
		}
	}
	for grant, certificates := range c.certificates {
		for _, x := range certificates {
			if c.behind[grant] {
				out[x.ref] = true
			}
		}
	}
	return out
}
