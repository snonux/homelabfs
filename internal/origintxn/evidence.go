package origintxn

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/selection"
)

// This file reads the evidence of a recovery: which frame belongs to which
// authority, and what is visibly missing.

// slotAuthority names the authority of the slot a fragment, choice or result
// belongs to, with the enclosed grant of a fragment. named is false for every
// other kind of the shared origin stream (barriers, reports).
func slotAuthority(d decoded) (authority record.Hash, g grant, named bool, err error) {
	switch p := d.rec.Payload.(type) {
	case record.OriginFragment:
		if g, err = decodeGrant(p.GrantBytes); err != nil {
			return authority, g, false, err
		}
		return g.header.Slot.Authority, g, true, nil
	case record.OriginChoice:
		return p.Slot.Authority, g, true, nil
	case record.NormalResult:
		return p.Selected.Slot.Authority, g, true, nil
	}
	return authority, g, false, nil
}

// HoldsAuthority reports whether any of a journal's frames belongs to a slot of
// authority. A frame it cannot read is an error, never a no.
func HoldsAuthority(frames [][]byte, authority record.Hash) (bool, error) {
	for _, raw := range frames {
		d, err := decode(raw)
		if err != nil {
			return false, err
		}
		got, _, named, err := slotAuthority(d)
		if err != nil {
			return false, err
		}
		if named && got == authority {
			return true, nil
		}
	}
	return false, nil
}

// evidence collects the frames of all journals and copies. A journal and the
// copy of the same node complete each other, so nothing is judged as missing
// before all of them are read.
type evidence struct {
	chains    map[record.Hash]*lineage
	places    map[record.OriginStream]map[uint64]record.NormalRef
	fragments map[record.NormalRef]record.NormalRef // to the grant each encloses
	later     []decoded                             // choices and results
	seen      map[record.Hash]record.Hash           // frame bytes to their slot's authority
	journals  map[part][][]byte
}

// part is what one node chose under one authority.
type part struct {
	authority record.Hash
	node      record.UUID
}

// readLineages sorts the evidence by authority, in the installed order. A frame
// of an authority the control root does not know is a contradiction. copies are
// the equivalents, completed from the journals.
func readLineages(in RecoverInput) (order []*lineage, copies []Equivalent, err error) {
	e := &evidence{chains: map[record.Hash]*lineage{}, places: map[record.OriginStream]map[uint64]record.NormalRef{}, fragments: map[record.NormalRef]record.NormalRef{}, seen: map[record.Hash]record.Hash{}, journals: map[part][][]byte{}}
	for _, a := range in.Predecessors {
		hash, err := record.NormalAuthorityHash(a)
		if err != nil {
			return nil, nil, err
		}
		c := &lineage{hash: hash, authority: a, grants: map[record.NormalRef]grant{}, chosen: map[record.NormalRef]record.NormalRef{}, through: map[record.OriginStream]record.NormalRef{}}
		if len(order) == 0 && in.inside != nil {
			c.begins(in.inside)
		}
		c.lost = slices.Contains(in.Lost, hash)
		if err := c.givesUpBesideA(slices.Contains(in.LostPartners, hash), slices.Contains(in.LostThirds, hash)); err != nil {
			return nil, nil, err
		}
		e.chains[hash], order = c, append(order, c)
	}
	if slices.ContainsFunc(slices.Concat(in.Lost, in.LostPartners, in.LostThirds), func(h record.Hash) bool { return e.chains[h] == nil }) {
		return nil, nil, fmt.Errorf("%w: a lost disk of an authority that was never installed before", ErrContradiction)
	}
	held, err := e.sources(in)
	if err != nil {
		return nil, nil, err
	}
	for _, c := range order {
		if err := c.stale(); err != nil {
			return nil, nil, err
		}
	}
	if in.Checkpoint != nil {
		if c := e.chains[in.Checkpoint.Manifest.Authority]; c != nil {
			c.resultSelections = make(map[record.NormalRef]record.SelectedRef)
		}
	}
	if in.prefix {
		order[0].resultSelections = make(map[record.NormalRef]record.SelectedRef)
	}
	if err := e.decisions(); err != nil {
		return nil, nil, err
	}
	if err := e.witnesses(in); err != nil {
		return nil, nil, err
	}
	if err := errors.Join(e.grantsOfLost(in), e.grantsOfLiving(in)); err != nil {
		return nil, nil, err
	}
	e.index(order)
	for i, x := range in.Equivalents {
		if x.EndsAt == nil { // a place is handed on as it is
			if x, err = e.complete(x, held[i]); err != nil {
				return nil, nil, err
			}
		}
		if c := e.chains[x.Authority]; c.from != nil && x.EndsAt == nil {
			x.Frames = c.handOn(x.Missing, x.came)
		}
		x.came = nil
		copies = append(copies, x)
	}
	return order, copies, nil
}

// sources reads the journals and then the copies. held has, for each copy, the digest of
// each of its frames. A copy also hands on the place where an earlier recovery ended its
// authority (Equivalent.EndsAt); the first such place stands.
func (e *evidence) sources(in RecoverInput) (held []map[record.Hash]bool, err error) {
	nodes := map[record.UUID]bool{}
	for _, j := range in.Journals {
		if nodes[j.Node] {
			return nil, fmt.Errorf("%w: two journals of one node", ErrContradiction)
		}
		nodes[j.Node] = true
		if _, err := e.read(j.Node, nil, j.Frames); err != nil {
			return nil, err
		}
	}
	for _, x := range in.Equivalents {
		c := e.chains[x.Authority]
		if c == nil {
			return nil, fmt.Errorf("%w: a copy for an authority that was never installed before", ErrContradiction)
		}
		if x.EndsAt != nil && (len(x.Frames) > 0 || x.Fence != (record.Hash{})) {
			return nil, fmt.Errorf("%w: a record of the place where a recovery ended has frames or a fence", ErrContradiction)
		}
		if x.EndsAt != nil && (c.endsAt == nil || *x.EndsAt < *c.endsAt) {
			c.endsAt = x.EndsAt
		}
		sums, err := e.read(x.Missing, &x.Authority, x.Frames)
		if err != nil {
			return nil, err
		}
		if m := memoryHolder(c.authority, x.Missing); x.Holder != m {
			return nil, fmt.Errorf("%w: a copy for origin %x from launch %x, which was not its memory holder: that was launch %x of node %x", ErrWaiting, x.Missing[:4], x.Holder.Incarnation[:4], m.Incarnation[:4], m.Node[:4])
		}
		held = append(held, sums)
	}
	return held, nil
}

// index gives each authority what was read of it: each node's own frames of its slots, the
// other authorities, and the streams of its epochs that have a frame.
func (e *evidence) index(order []*lineage) {
	for p, frames := range e.journals {
		c := e.chains[p.authority]
		if c.journals == nil {
			c.journals = map[record.UUID][][]byte{}
		}
		c.journals[p.node] = frames
	}
	for _, c := range order {
		c.all = order
		for stream := range e.places {
			if c.has(stream) {
				c.streams = append(c.streams, stream)
			}
		}
	}
}

// complete checks that a copy, whose frames have the digests held, has the
// choice of every result its origin is known to have, and adds what only the
// origin's journal has. A result exists only behind M's acceptance of its
// choice, so a copy without that choice is not all that M retained.
func (e *evidence) complete(x Equivalent, held map[record.Hash]bool) (Equivalent, error) {
	c := e.chains[x.Authority]
	for _, d := range e.later {
		p, ok := d.rec.Payload.(record.NormalResult)
		if ok && p.Selected.Slot.Authority == x.Authority && d.ref.Stream.Origin == x.Missing && !held[c.chosen[p.Grant].SHA256] {
			return x, fmt.Errorf("%w: a copy for origin %x without the choice of a result: its holder lost it or gave it up below a start that was not handed in, or it is not whole", ErrWaiting, x.Missing[:4])
		}
	}
	x.Frames = slices.Clone(x.Frames)
	for _, raw := range e.journals[part{x.Authority, x.Missing}] {
		if !held[sha256.Sum256(raw)] {
			x.Frames = append(x.Frames, raw)
		}
	}
	return x, nil
}

// read takes one node's journal, or with only the copy its memory holder
// retained under that one authority. A holder also retains other origins'
// frames, which are skipped; under another authority it was another holder.
// held has the digest of every frame.
func (e *evidence) read(node record.UUID, only *record.Hash, frames [][]byte) (held map[record.Hash]bool, err error) {
	held = make(map[record.Hash]bool, len(frames))
	for _, raw := range frames {
		sum := record.Hash(sha256.Sum256(raw))
		held[sum] = true
		if authority, ok := e.seen[sum]; ok && only != nil && authority == *only {
			continue // most of a copy is in the journal too
		}
		d, err := decode(raw)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrContradiction, err)
		}
		if d.ref.Stream.Origin != node {
			if only != nil {
				continue
			}
			return nil, fmt.Errorf("%w: a frame of another origin in a journal", ErrContradiction)
		}
		authority, g, named, err := e.slotOf(d, only)
		if err != nil {
			return nil, err
		}
		if named && only == nil {
			p := part{authority, node}
			e.journals[p] = append(e.journals[p], raw)
		}
		if p, ok := d.rec.Payload.(record.SlotSelection); ok && only == nil {
			if err := e.certificate(d.ref, p); err != nil {
				return nil, err
			}
		}
		if known, err := e.place(d.ref); err != nil {
			return nil, err
		} else if known || !named {
			continue
		}
		e.seen[sum] = authority
		e.chains[authority].end(d.ref)
		if serial := e.chains[authority].note(d, g); serial <= e.chains[authority].base() {
			return nil, fmt.Errorf("%w: a frame of kind %d of slot %d behind the start, which is at slot %d", ErrContradiction, d.ref.Kind, serial, e.chains[authority].base())
		}
		if _, ok := d.rec.Payload.(record.OriginFragment); !ok {
			e.later = append(e.later, d)
			continue
		}
		if err := e.fragment(d, g, authority); err != nil {
			return nil, err
		}
	}
	return held, nil
}

// note keeps the serial of the slot that the fragment (with its grant g), choice or result d is of.
func (c *lineage) note(d decoded, g grant) (serial uint64) {
	serial = serialOf(d, g)
	if c.frames == nil {
		c.frames = map[record.NormalRef]uint64{}
	}
	c.frames[d.ref] = serial
	return serial
}

func serialOf(d decoded, g grant) uint64 {
	switch p := d.rec.Payload.(type) {
	case record.OriginChoice:
		return p.Slot.Serial
	case record.NormalResult:
		return p.Selected.Slot.Serial
	}
	return g.header.Slot.Serial
}

// slotOf is slotAuthority for a frame of a journal, or of a copy for only: the authority
// must be one that was installed, and in a copy the one the copy is for.
func (e *evidence) slotOf(d decoded, only *record.Hash) (authority record.Hash, g grant, named bool, err error) {
	authority, g, named, err = slotAuthority(d)
	switch {
	case err != nil:
		return authority, g, false, fmt.Errorf("%w: %v", ErrContradiction, err)
	case named && only != nil && authority != *only:
		return authority, g, false, fmt.Errorf("%w: a copy holds a frame of another authority", ErrContradiction)
	case named && e.chains[authority] == nil:
		return authority, g, false, fmt.Errorf("%w: a slot of an authority that was never installed before", ErrContradiction)
	}
	return authority, g, named, nil
}

// fragment takes the grant g that the fragment d of authority encloses.
func (e *evidence) fragment(d decoded, g grant, authority record.Hash) error {
	if g.header.Origin != d.ref.Stream || g.header.OriginLaunch != d.ref.Creator || g.rec.Operation != d.rec.Operation {
		return fmt.Errorf("%w: a fragment encloses another origin's grant", ErrContradiction)
	}
	c := e.chains[authority]
	c.grants[g.ref], e.fragments[d.ref] = g, g.ref
	c.cover(d.ref)
	return nil
}

// place notes a frame's journal position and reports one that was read before,
// from the node's other source.
func (e *evidence) place(ref record.NormalRef) (known bool, err error) {
	at := e.places[ref.Stream]
	if at == nil {
		at = map[uint64]record.NormalRef{}
		e.places[ref.Stream] = at
	}
	old, known := at[ref.Sequence]
	if known && old != ref {
		return false, fmt.Errorf("%w: two frames at one journal position", ErrContradiction)
	}
	at[ref.Sequence] = ref
	return known, nil
}

// decisions takes the choices and results. A choice is synced with its fragment
// and before its result, so either one alone shows a hole, also at the end of a
// journal, where nothing else would.
func (e *evidence) decisions() error {
	for _, d := range e.later {
		p, ok := d.rec.Payload.(record.OriginChoice)
		if !ok {
			continue
		}
		c := e.chains[p.Slot.Authority]
		g, whole := c.grants[p.Grant]
		if whole && c.ended(g) {
			continue // an earlier recovery's successor began without it, see lineage.ended
		}
		whole = whole && len(p.Fragment) > 0 && !slices.ContainsFunc(p.Fragment, func(f record.NormalRef) bool { return e.fragments[f] != p.Grant })
		if !whole {
			return fmt.Errorf("%w: a choice without the fragment of its grant", ErrWaiting)
		}
		if p.Slot != g.header.Slot {
			return fmt.Errorf("%w: a choice for another slot", ErrContradiction)
		}
		c.choices, c.chosen[p.Grant] = append(c.choices, selection.ChoiceOf(d.ref, p)), d.ref
		c.cover(d.ref)
	}
	for _, d := range e.later {
		p, ok := d.rec.Payload.(record.NormalResult)
		if !ok {
			continue
		}
		c := e.chains[p.Selected.Slot.Authority]
		if _, ok := c.chosen[p.Grant]; !ok {
			return fmt.Errorf("%w: a result without the choice of its grant", ErrWaiting)
		}
		c.results = append(c.results, selection.ResultOf(d.ref, p))
		if c.resultSelections != nil {
			c.resultSelections[d.ref] = p.Selected
		}
	}
	return nil
}

// memoryHolder is the slot rule's M for the grants of an origin node: B for the
// sequencer's own node, else A.
func memoryHolder(a record.NormalAuthority, origin record.UUID) record.Launch {
	if origin == a.Sequencer.Node {
		return a.OwnerPartner
	}
	return a.Sequencer
}

// covered requires, for every origin the authority admitted, its journal or the
// copy its memory holder retained; without one an unseen COMMIT choice is
// possible. A journal that lost its tail reads like a shorter one, and only
// that copy can show the difference. So a journal counts alone only if the copy
// is positively gone. The refusal for a holder that lives asks for its seal and warns of
// ending it (O2 of the review of r15 slice 4d-4e): what it holds is in RAM, and if the
// journal ends in a frame that was cut off, nothing else shows whether A acted on it.
// The old A is no such holder (C61): it acts on nothing that is not in its own journal,
// so behind the stop of a takeover it may be ended, and nothing could seal it.
func (c *lineage) covered(in RecoverInput) error {
	for _, node := range c.authority.Admitted {
		if c.copied(in, node) {
			continue
		}
		if !slices.ContainsFunc(in.Journals, func(j Journal) bool { return j.Node == node }) {
			if in.OwnWrites && node == c.authority.Sequencer.Node {
				return fmt.Errorf("%w: no journal of A (node %x) and no copy of its memory holder B", ErrOwnUndecided, node[:4])
			}
			if in.OthersWrites && node != c.authority.Sequencer.Node {
				return fmt.Errorf("%w: no journal of the admitted origin %x. A's certificates alone do not decide for it: only its own disk says how far A's stream went, see certificate.go", ErrWaiting, node[:4])
			}
			return fmt.Errorf("%w: no journal of the admitted origin %x", ErrWaiting, node[:4])
		}
		if c.givenUp != nil {
			continue // A reported itself, and goes on. What B has in memory of A's work is in A's journal
		}
		m := memoryHolder(c.authority, node)
		if m == c.authority.Sequencer && !slices.Contains(in.Gone, m) {
			return fmt.Errorf("%w: launch %x of node %x, the old A, may still hold choices of origin %x. There is no seal of it: what it acted on is in its own journal. Once a takeover has stopped it, not before, start that node again; the launch is then handed in as ended", ErrWaiting, m.Incarnation[:4], m.Node[:4], node[:4])
		}
		if !slices.Contains(in.Gone, m) {
			return fmt.Errorf("%w: launch %x of node %x may still hold choices that the journal of origin %x lost: seal it, do not stop it. Ending it can lose the only copy of an end of that journal that was cut off, and the volume then stays refused for good; only a launch that has ended already is handed in as ended", ErrWaiting, m.Incarnation[:4], m.Node[:4], node[:4])
		}
	}
	return nil
}
