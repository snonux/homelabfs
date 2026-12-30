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
// and how far each stream of the authority is read, from its first frame on or from the frame
// at the cut of a start inside the authority. Every frame of the slots up to Cut lies within
// Sources, and none of a later slot.
type Prefix struct {
	Cut     record.SelectedRef
	Sources []record.SourceCut
}

// RecoverPrefix reads the history up to p in the authority in.Successor, which still runs. All
// else of in is the evidence that this authority began from. in.Journals also have its own
// frames, each durable at the caller, with a journal for each admitted node, if only an empty one;
// frames behind p.Sources are not looked at.
//
// It asks for no seal, and that is safe because nothing can be missing: the slots up to the
// place have no gap, and for each of them the choice and the result of its origin and A's
// certificate are there. What nobody has seen can only be of a later slot, of which this history says nothing.
// So it is no evidence for a takeover, and it starts no successor. A start made from it is one
// inside the authority: what lies behind the place is still read, see StartFacts.
//
// A place with an open transaction is refused: A may be inside its run, and a checkpoint there
// would have neither its plan nor its redo.
//
// in.Start may lie inside the same authority. Then only the frames behind it are read, and of
// those below it the one at each source cut must be there still, see behindStart.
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
	from := in.Start.within(hash)
	own, err := p.evidence(&in, hash, from)
	if err != nil {
		return nil, err
	}
	var r *Recovered
	if from != nil {
		r, own, err = p.behindStart(in, own)
	} else {
		r, err = Recover(in)
	}
	if err != nil {
		return nil, err
	}
	r.successor = record.Hash{}
	r.started.Store(true)
	r.prefix = true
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
	r.place, r.inside = p, record.MixedInside{Baseline: r.baseline, Opened: c.opened}
	r.pass(c)
	for _, t := range r.transactions {
		if t.Outcome == nil {
			return nil, fmt.Errorf("%w: a prefix that ends with request %d open", ErrUnsupported, t.ID.Request.Number)
		}
	}
	return r, r.close()
}

// evidence takes the frames of the running authority out of in, and returns those within the
// prefix as the evidence of that authority alone. Its disks are the prefixes themselves. from is
// the start inside the authority, if there is one: each stream is whole from its cut on.
func (p Prefix) evidence(in *RecoverInput, hash record.Hash, from *inside) (RecoverInput, error) {
	a := in.Successor
	out := RecoverInput{Predecessors: []record.NormalAuthority{a}, Gone: []record.Launch{a.Sequencer, a.OwnerPartner}, OwnWrites: in.OwnWrites, OthersWrites: in.OthersWrites, prefix: true}
	c := &lineage{hash: hash, authority: a}
	cuts := map[record.OriginStream]record.SourceCut{}
	for _, s := range p.Sources {
		if _, twice := cuts[s.Stream]; twice || s.Anchor != from.anchor(s.Stream) || !c.currentSource(s.Stream) || (s.Through == 0) != (s.Last == nil) {
			return out, fmt.Errorf("%w: prefix source %v is no stream of the authority from its first frame on, or from the cut of the start", ErrContradiction, s.Stream)
		}
		cuts[s.Stream] = s
	}
	if err := p.goesOn(from, cuts); err != nil {
		return out, err
	}
	rest := make([]Journal, 0, len(in.Journals))
	for _, node := range a.Admitted {
		if !slices.ContainsFunc(in.Journals, func(j Journal) bool { return j.Node == node }) {
			return out, fmt.Errorf("%w: no journal of the admitted node %x, not even an empty one", ErrWaiting, node[:4])
		}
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
			if ref.Sequence < s.Anchor {
				within.Frames = append(within.Frames, raw) // below the start: it is held against it
				continue
			}
			i := slices.IndexFunc(out.Witnesses, func(w Witness) bool { return w.Disk.Node == j.Node })
			if i < 0 {
				return out, fmt.Errorf("%w: a journal of the authority from a node that it did not admit", ErrContradiction)
			}
			within.Frames = append(within.Frames, raw)
			if err := out.Witnesses[i].take(a, ref, raw); err != nil {
				return out, err
			}
		}
		rest, out.Journals = append(rest, before), append(out.Journals, within)
	}
	in.Journals = rest
	for _, w := range out.Witnesses {
		for _, e := range w.Disk.Ends {
			if s := cuts[e.Stream]; uint64(len(e.Frames)) != s.Through-s.Anchor+1 || e.Frames[s.Through] != *s.Last {
				return out, fmt.Errorf("%w: the journal of %v is not whole from frame %d to %d", ErrWaiting, e.Stream, s.Anchor, s.Through)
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
func (w *Witness) take(a record.NormalAuthority, ref record.NormalRef, raw []byte) error {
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
	return nil
}

// reached refuses a prefix that is not exactly the slots up to its place, each over. Behind a
// start they are those after it.
func (p Prefix) reached(c *lineage) error {
	k := p.Cut.Slot.Serial
	n := k - c.base()
	for _, serial := range c.frames {
		if serial > k {
			return fmt.Errorf("%w: the prefix takes in a frame of slot %d, behind its place %d", ErrContradiction, serial, k)
		}
	}
	if uint64(len(c.cut)) != n || uint64(len(c.ledger)) != n || len(c.certified) > 0 {
		return fmt.Errorf("%w: the prefix has %d slots and %d grants of the %d up to its place %d, or a choice that only its certificate has", ErrWaiting, len(c.cut), len(c.ledger), n, k)
	}
	var before []record.SelectedRef // the slot before, as A certified it
	if c.from != nil {
		before = []record.SelectedRef{c.from.cut}
	}
	halves := map[record.UUID]bool{}
	for _, s := range c.cut {
		certified, err := c.over(s, before)
		if err != nil {
			return err
		}
		if _, ok := c.grants[s.Grant].rec.Payload.(record.TxnAffinity); ok && s.Outcome == selection.OutcomeCommit {
			halves[s.Grant.Stream.Volume] = true
		}
		before = certified
	}
	if !slices.Contains(before, p.Cut) {
		return fmt.Errorf("%w: the place of the prefix is not slot %d as A certified it", ErrContradiction, k)
	}
	if n := len(halves); n > 0 && n < len(c.authority.Volumes) {
		return fmt.Errorf("%w: a prefix that ends within the closure's affinity", ErrUnsupported)
	}
	return nil
}

// over holds slot s of the cut against all that a prefix needs of it: its grant in A's ledger,
// resting on the slot before it, A's certificates with the choice and outcome of its origin, and
// a result that names one of them. It returns the slot as those certificates name it.
func (c *lineage) over(s selection.Slot, before []record.SelectedRef) (certified []record.SelectedRef, err error) {
	g := c.grants[s.Grant]
	if !slices.ContainsFunc(c.ledger, func(x grant) bool { return x.ref == g.ref }) {
		return nil, fmt.Errorf("%w: the grant of slot %d is not in the ledger", ErrWaiting, s.Serial)
	}
	if p := g.header.Predecessor; (p == nil) != (before == nil) || p != nil && !slices.Contains(before, *p) {
		return nil, fmt.Errorf("%w: slot %d does not rest on the slot before it as A certified that", ErrContradiction, s.Serial)
	}
	commit := slices.ContainsFunc(c.choices, func(x selection.Choice) bool { return x.Ref == c.chosen[g.ref] && x.Commit })
	for _, x := range c.certificates[g.ref] {
		if x.selection.Slot != g.header.Slot || x.selection.Choice != c.chosen[g.ref] || (x.selection.Outcome == 1) != commit {
			return nil, fmt.Errorf("%w: A's certificate for slot %d is not of its choice", ErrContradiction, s.Serial)
		}
		certified = append(certified, record.SelectedRef{Slot: g.header.Slot, Certificate: x.ref})
	}
	if len(certified) == 0 {
		return nil, fmt.Errorf("%w: no certificate for slot %d within the prefix", ErrWaiting, s.Serial)
	}
	over := false
	for _, x := range c.results {
		if x.Grant != s.Grant {
			continue
		}
		if x.Ref.Stream != g.header.Origin { // of a later launch it may be, of another node not
			return nil, fmt.Errorf("%w: the result of slot %d is not its origin's", ErrContradiction, s.Serial)
		}
		if !slices.Contains(certified, c.resultSelections[x.Ref]) {
			return nil, fmt.Errorf("%w: the result of slot %d names another certificate", ErrContradiction, s.Serial)
		}
		over = true
	}
	if !over {
		return nil, fmt.Errorf("%w: slot %d has no result within the prefix", ErrWaiting, s.Serial)
	}
	return certified, nil
}
