package origintxn

import (
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/selection"
)

// The history of an authority that still runs, up to a slot that is over
// (docs/spec/Transactions/12-a-checkpoint-while-a-runs.md, item 2).

// Prefix is a place in an authority that still runs: the slot Cut with A's certificate for it,
// and how far each stream of the authority is read, from its first frame on. Every frame of the
// slots up to Cut lies within Sources, and none of a later slot.
type Prefix struct {
	Cut     record.SelectedRef
	Sources []record.SourceCut
}

// RecoverPrefix reads the history up to p in the authority in.Successor, which still runs. All
// else of in is the evidence that this authority began from. in.Journals also have its own
// frames, each durable at the caller; those behind p.Sources are not looked at.
//
// It asks for no seal, and that is safe because nothing can be missing: the slots up to the
// place have no gap, and for each of them the choice and the result of its origin and A's
// certificate are there. What nobody has seen can only be of a later slot, of which this history says nothing.
// So it is no evidence for a takeover, and it starts no successor.
//
// A place with an open transaction is refused: A may be inside its run, and a checkpoint there
// would have neither its plan nor its redo.
func RecoverPrefix(in RecoverInput, p Prefix) (*Recovered, error) {
	if in.Checkpoint != nil || in.Archives != nil || in.ArchiveThrough != nil || in.ReplayArchive {
		return nil, fmt.Errorf("%w: a checkpoint or its archives as evidence for a prefix", ErrUnsupported)
	}
	hash, err := record.NormalAuthorityHash(in.Successor)
	if err != nil {
		return nil, err
	}
	if p.Cut.Slot.Authority != hash || p.Cut.Slot.Serial == 0 {
		return nil, fmt.Errorf("%w: a prefix of another authority than the one that runs", ErrContradiction)
	}
	own, err := p.evidence(&in, hash)
	if err != nil {
		return nil, err
	}
	r, err := Recover(in)
	if err != nil {
		return nil, err
	}
	r.successor = record.Hash{}
	r.started.Store(true)
	chains, _, err := readLineages(own)
	if err != nil {
		return nil, err
	}
	c := chains[0]
	if err := c.certify(own); err != nil {
		return nil, err
	}
	if err := c.choose(own, r.baseline, nil); err != nil {
		return nil, err
	}
	if err := p.reached(c); err != nil {
		return nil, err
	}
	if err := r.fold(c); err != nil {
		return nil, err
	}
	r.ownWrites(c)
	r.pass(c)
	for _, t := range r.transactions {
		if t.Outcome == nil {
			return nil, fmt.Errorf("%w: a prefix that ends with request %d open", ErrUnsupported, t.ID.Request.Number)
		}
	}
	return r, r.close()
}

// evidence takes the frames of the running authority out of in, and returns those within the
// prefix as the evidence of that authority alone. Its disks are the prefixes themselves.
func (p Prefix) evidence(in *RecoverInput, hash record.Hash) (RecoverInput, error) {
	a := in.Successor
	out := RecoverInput{Predecessors: []record.NormalAuthority{a}, Gone: []record.Launch{a.Sequencer, a.OwnerPartner}, OwnWrites: in.OwnWrites, OthersWrites: in.OthersWrites}
	c := &lineage{hash: hash, authority: a}
	cuts := map[record.OriginStream]record.SourceCut{}
	for _, s := range p.Sources {
		if _, twice := cuts[s.Stream]; twice || s.Anchor != 1 || !c.currentSource(s.Stream) || (s.Through == 0) != (s.Last == nil) {
			return out, fmt.Errorf("%w: prefix source %v is no stream of the authority from its first frame on", ErrContradiction, s.Stream)
		}
		cuts[s.Stream] = s
	}
	rest := make([]Journal, 0, len(in.Journals))
	for _, node := range a.Admitted {
		out.Witnesses = append(out.Witnesses, Witness{Authority: hash, Disk: selection.Disk{Node: node}})
	}
	for _, j := range in.Journals {
		before, within := Journal{Node: j.Node}, Journal{Node: j.Node}
		for _, raw := range j.Frames {
			ref, err := record.NormalReference(raw)
			if err != nil {
				return out, fmt.Errorf("%w: %v", ErrContradiction, err)
			}
			if !c.has(ref.Stream) {
				before.Frames = append(before.Frames, raw)
				continue
			}
			s, listed := cuts[ref.Stream]
			if !listed {
				return out, fmt.Errorf("%w: the prefix omits stream %v", ErrContradiction, ref.Stream)
			}
			if ref.Sequence > s.Through {
				continue
			}
			i := slices.IndexFunc(out.Witnesses, func(w Witness) bool { return w.Disk.Node == j.Node })
			if i < 0 {
				return out, fmt.Errorf("%w: a journal of the authority from a node that it did not admit", ErrContradiction)
			}
			within.Frames = append(within.Frames, raw)
			if err := p.take(&out.Witnesses[i], a, ref, raw); err != nil {
				return out, err
			}
		}
		rest, out.Journals = append(rest, before), append(out.Journals, within)
	}
	in.Journals = rest
	for _, w := range out.Witnesses {
		for _, e := range w.Disk.Ends {
			if s := cuts[e.Stream]; uint64(len(e.Frames)) != s.Through || e.Frames[s.Through] != *s.Last {
				return out, fmt.Errorf("%w: the journal of %v is not whole up to frame %d", ErrWaiting, e.Stream, s.Through)
			}
			delete(cuts, e.Stream)
		}
	}
	for _, s := range cuts {
		if s.Through != 0 {
			return out, fmt.Errorf("%w: no journal has stream %v", ErrWaiting, s.Stream)
		}
	}
	return out, nil
}

// take adds one frame within the prefix to the disk of its node, and a grant to the ledger.
func (p Prefix) take(w *Witness, a record.NormalAuthority, ref record.NormalRef, raw []byte) error {
	i := slices.IndexFunc(w.Disk.Ends, func(e selection.End) bool { return e.Stream == ref.Stream })
	if i < 0 {
		i = len(w.Disk.Ends)
		w.Disk.Ends = append(w.Disk.Ends, selection.End{Stream: ref.Stream, First: 1, Frames: map[uint64]record.NormalRef{}})
	}
	e := &w.Disk.Ends[i]
	if _, twice := e.Frames[ref.Sequence]; twice || ref.Sequence == 0 {
		return fmt.Errorf("%w: two frames at one journal position", ErrContradiction)
	}
	e.Through, e.Frames[ref.Sequence] = max(e.Through, ref.Sequence), ref
	if ref.Creator == a.Sequencer && (ref.Kind == record.NormalGrantKind || phaseKind(ref.Kind)) {
		w.Ledger = append(w.Ledger, raw)
	}
	if ref.Kind != record.NormalResultKind {
		return nil
	}
	d, err := decode(raw)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrContradiction, err)
	}
	if x, ok := d.rec.Payload.(record.NormalResult); ok && x.Selected.Slot.Serial == p.Cut.Slot.Serial && x.Selected != p.Cut {
		return fmt.Errorf("%w: the result at the place names another certificate", ErrContradiction)
	}
	return nil
}

// reached refuses a prefix that is not exactly the slots up to its place, each over.
func (p Prefix) reached(c *lineage) error {
	k := p.Cut.Slot.Serial
	for _, serial := range c.frames {
		if serial > k {
			return fmt.Errorf("%w: the prefix takes in a frame of slot %d, behind its place %d", ErrContradiction, serial, k)
		}
	}
	if uint64(len(c.cut)) != k || uint64(len(c.ledger)) != k || len(c.certified) > 0 {
		return fmt.Errorf("%w: the prefix has %d slots and %d grants up to its place %d, or a choice that only its certificate has", ErrWaiting, len(c.cut), len(c.ledger), k)
	}
	for _, s := range c.cut {
		certificates := c.certificates[s.Grant]
		if len(certificates) == 0 {
			return fmt.Errorf("%w: no certificate for slot %d within the prefix", ErrWaiting, s.Serial)
		}
		if !slices.ContainsFunc(c.results, func(x selection.Result) bool { return x.Grant == s.Grant }) {
			return fmt.Errorf("%w: slot %d has no result within the prefix", ErrWaiting, s.Serial)
		}
		if s.Serial == k && (c.grants[s.Grant].header.Slot != p.Cut.Slot || !slices.ContainsFunc(certificates, func(x certificate) bool { return x.ref == p.Cut.Certificate })) {
			return fmt.Errorf("%w: the place of the prefix is not slot %d as A certified it", ErrContradiction, k)
		}
	}
	return nil
}
