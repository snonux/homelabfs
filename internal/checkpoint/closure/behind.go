package closure

import (
	"maps"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// The next checkpoint of an authority behind a start inside of it (r15 slice 6b;
// docs/spec/Transactions/12-a-checkpoint-while-a-runs.md, item 10).

// predecessor is the checkpoint that a manifest goes on from: an ordinary one, named by its own
// digest, or a start, named by the digest of the whole start with its facts and images.
type predecessor struct {
	record.ClosureCheckpoint
	start *record.MixedClosureCheckpoint
}

func (p *predecessor) digest() (record.Hash, error) {
	if p.start != nil {
		return record.MixedClosureCheckpointDigest(*p.start)
	}
	return record.ClosureCheckpointDigest(p.ClosureCheckpoint)
}

func ordinary(m *record.ClosureCheckpoint) *predecessor {
	if m == nil {
		return nil
	}
	return &predecessor{ClosureCheckpoint: *m}
}

func before(m *record.ClosureCheckpoint, start *record.MixedClosureCheckpoint) (*predecessor, error) {
	if start == nil {
		return ordinary(m), nil
	}
	if m != nil {
		return nil, refuse(RuleSlots, "a start and another predecessor")
	}
	return &predecessor{ClosureCheckpoint: start.Manifest, start: start}, nil
}

// goesOn requires a manifest behind a start to be of the start's authority, with a slot after it,
// and to list each stream of the start from the frame at the start's cut on. A stream that the
// start does not list begins at its first frame.
func goesOn(m record.ClosureCheckpoint, cuts sourceIndex, start *record.MixedClosureCheckpoint) error {
	if start == nil {
		return nil
	}
	k := start.Manifest.Cut.Slot
	if start.Mixed.Inside == nil || k.Authority != m.Cut.Slot.Authority || k.Sequencer != m.Cut.Slot.Sequencer || k.Serial >= m.Cut.Slot.Serial {
		return refuse(RuleSlots, "a checkpoint that does not go on from a start inside its authority")
	}
	anchors := map[record.OriginStream]uint64{}
	for _, s := range start.Manifest.Sources {
		anchors[s.Stream] = max(s.Through, 1)
		if c, ok := cuts[s.Stream]; !ok || c.Through < s.Through {
			return refuse(RuleSources, "stream of origin %s is not listed up to the cut of the start", s.Stream.Origin)
		}
	}
	for stream, c := range cuts {
		if want := max(anchors[stream], 1); c.Anchor != want {
			return refuse(RuleSources, "stream of origin %s begins at frame %d, want %d behind the start", stream.Origin, c.Anchor, want)
		}
	}
	return nil
}

// behind takes the frame at each cut of the start out of the index: it is of a slot of the start.
// So is what a memory holder accepted later of such a slot, and with it each word of a receiver
// (NormalFrontier) that its copy goes up to there: no slot rests on that. The rest is a typed graph,
// whether it has a phase grant or not.
func (ix *index) behind(start record.MixedClosureCheckpoint) error {
	cuts := map[record.OriginStream]record.SourceCut{}
	for _, s := range start.Manifest.Sources {
		cuts[s.Stream] = s
	}
	below := func(ref record.NormalRef) bool { return ref.Sequence <= cuts[ref.Stream].Through }
	late, frontiers := map[record.NormalRef]bool{}, map[record.NormalRef][]record.NormalRef{}
	for ref, raw := range ix.frames {
		s := cuts[ref.Stream]
		if below(ref) && (s.Last == nil || ref != *s.Last) {
			return refuse(RuleSources, "frame %s:%d is not the one at the cut of the start", ref.Stream.Origin, ref.Sequence)
		}
		r, err := record.DecodeNormal(raw)
		if err != nil {
			return err
		}
		if a, ok := r.Payload.(record.MemoryAcceptance); below(ref) || ok && below(a.Grant) {
			ix.drop(ref)
			late[ref] = !below(ref)
		} else if _, ok := r.Payload.(record.NormalFrontier); ok {
			frontiers[ref] = typedDeps(r.Payload)
		}
	}
	for more := true; more; { // a copy can end with the word of another receiver
		more = false
		for ref, names := range frontiers {
			if slices.ContainsFunc(names, func(r record.NormalRef) bool { return late[r] }) {
				ix.drop(ref)
				delete(frontiers, ref)
				late[ref], more = true, true
			}
		}
	}
	ix.mixed, ix.start = true, &start
	return nil
}

func (ix *index) drop(ref record.NormalRef) {
	delete(ix.frames, ref)
	delete(ix.selections, ref)
	delete(ix.grants, ref)
	delete(ix.phases, ref)
	delete(ix.choices, ref)
	maps.DeleteFunc(ix.results, func(_, result record.NormalRef) bool { return result == ref })
}
