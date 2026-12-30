package origintxn

import (
	"crypto/sha256"
	"fmt"
	"maps"
	"reflect"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/selection"
)

// A start inside an authority (docs/spec/Transactions/12-a-checkpoint-while-a-runs.md, item 6,
// 6b): the recovery reads of that authority only what lies behind the start's source cuts.

// inside is what a start says of the authority that it is inside of.
type inside struct {
	record.MixedInside
	cut      record.SelectedRef
	history  record.Hash // the digest at cut
	sources  map[record.OriginStream]record.SourceCut
	highest  uint64
	alive    []record.UUID
	journals map[record.UUID][][]byte // what is there of each node, also up to the cuts
}

func insideOf(cp record.MixedClosureCheckpoint) *inside {
	b := &inside{MixedInside: *cp.Mixed.Inside, cut: cp.Manifest.Cut, history: cp.Mixed.History, sources: map[record.OriginStream]record.SourceCut{}, journals: map[record.UUID][][]byte{}}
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

// within is what the start says of the authority with this hash, nil if it is not inside of it.
func (s *Start) within(hash record.Hash) *inside {
	if s == nil || s.Checkpoint.Manifest.Authority != hash || s.Checkpoint.Mixed.Inside == nil || s.Checkpoint.Mixed.Start == nil {
		return nil
	}
	return insideOf(s.Checkpoint)
}

// anchor is the first frame of a stream that a prefix is read from: the one at the cut of the
// start inside the authority, which no trim takes, or the very first.
func (b *inside) anchor(s record.OriginStream) uint64 {
	if b == nil {
		return 1
	}
	return max(b.sources[s].Through, 1)
}

// At is the last frame of stream that the start covers, nil if it has none or s is nil.
func (s *Start) At(stream record.OriginStream) *record.NormalRef {
	if s == nil {
		return nil
	}
	for _, c := range s.Checkpoint.Manifest.Sources {
		if c.Stream == stream {
			return c.Last
		}
	}
	return nil
}

// goesOn refuses a prefix that leaves out a stream of the start that it begins at, or ends at or
// below the start.
func (p Prefix) goesOn(from *inside, cuts map[record.OriginStream]record.SourceCut) error {
	if from == nil {
		return nil
	}
	if p.Cut.Slot.Serial <= from.cut.Slot.Serial {
		return fmt.Errorf("%w: a prefix up to slot %d behind a start at slot %d", ErrContradiction, p.Cut.Slot.Serial, from.cut.Slot.Serial)
	}
	for stream, s := range from.sources {
		if x, ok := cuts[stream]; !ok || x.Through < s.Through {
			return fmt.Errorf("%w: the prefix has stream %v not up to the cut of its start", ErrContradiction, stream)
		}
	}
	return nil
}

// behindStart reads what in.Start says of an authority that still runs and that it is inside of.
// own is the evidence of that authority within the prefix. Nothing of the authorities before is
// read, as in every recovery from a start.
func (p Prefix) behindStart(in, own RecoverInput) (*Recovered, RecoverInput, error) {
	hash := own.Witnesses[0].Authority
	if slices.ContainsFunc(in.Witnesses, func(w Witness) bool { return w.Authority == hash }) || slices.ContainsFunc(in.Equivalents, func(x Equivalent) bool { return x.Authority == hash }) {
		return nil, own, fmt.Errorf("%w: a sealed disk or a copy of an authority that still runs", ErrContradiction)
	}
	own.Predecessors, own.Start = append(slices.Clone(in.Predecessors), own.Predecessors...), in.Start
	r := &Recovered{frames: map[record.NormalRef][]byte{}}
	own, err := r.begin(own)
	return r, own, err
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

// split returns the frames of one node that lie behind the source cuts. A frame up to a cut
// that is of a slot behind the start is refused: the start's sources have none, so the journal
// lost its end and was written on.
func (b *inside) split(frames [][]byte) (behind [][]byte, err error) {
	for _, raw := range frames {
		ref, err := record.NormalReference(raw)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrContradiction, err)
		}
		s := b.sources[ref.Stream]
		if ref.Sequence > s.Through {
			behind = append(behind, raw)
			continue
		}
		if ref.Sequence == s.Through && ref != *s.Last {
			return nil, fmt.Errorf("%w: journal %v has another frame %d than the start", ErrContradiction, ref.Stream, ref.Sequence)
		}
		d, err := decode(raw)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrContradiction, err)
		}
		authority, g, named, err := slotAuthority(d)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrContradiction, err)
		}
		if serial := serialOf(d, g); named && (authority != b.cut.Slot.Authority || serial > b.cut.Slot.Serial) {
			return nil, fmt.Errorf("%w: frame %d of journal %v, below the source cut, is of slot %d behind the start", ErrContradiction, ref.Sequence, ref.Stream, serial)
		}
	}
	return behind, nil
}

// handOn is the copy that is handed on for node: as it came, and then what it lacks and node's
// journal has, also below the source cuts. It is what a recovery without the start hands on, so
// who keeps it finds the same bytes again.
func (c *lineage) handOn(node record.UUID, came [][]byte) [][]byte {
	out, has := slices.Clone(came), map[record.Hash]bool{}
	for _, raw := range came {
		has[sha256.Sum256(raw)] = true
	}
	for _, raw := range c.from.journals[node] {
		ref, err := record.NormalReference(raw)
		if err != nil || !c.has(ref.Stream) || has[sha256.Sum256(raw)] {
			continue // each was read before
		}
		switch ref.Kind {
		case record.NormalFragmentKind, record.NormalChoiceKind, record.NormalResultKind:
			out = append(out, raw)
		}
	}
	return out
}

// short is a disk whose own journal ends below the source cut of the start.
type short struct {
	node record.UUID
	err  error
}

// disk is d without what it says of frames up to the source cuts: they may be trimmed. Its own
// journals must reach the cuts, or it came back in an older state than the start was made in:
// then lost says so, and lineage.shorter decides.
func (b *inside) disk(d selection.Disk) (out selection.Disk, lost *short, err error) {
	d.Ends, d.Statements = slices.Clone(d.Ends), slices.Clone(d.Statements)
	for _, s := range b.sources {
		if s.Stream.Origin != d.Node || s.Last == nil {
			continue
		}
		i := slices.IndexFunc(d.Ends, func(e selection.End) bool { return e.Stream == s.Stream })
		if i < 0 || d.Ends[i].Through < s.Through {
			why := "it is in an older state"
			if d.Unread != "" {
				why = "it was not read whole: " + d.Unread
			}
			lost = &short{d.Node, fmt.Errorf("%w: the disk of node %x has journal %v not up to frame %d, where the start cuts it: %s", ErrWaiting, d.Node[:4], s.Stream, s.Through, why)}
			continue
		}
		e := &d.Ends[i]
		if ref, ok := e.Frames[s.Through]; ok && ref != *s.Last {
			return d, nil, fmt.Errorf("%w: the disk of node %x has another frame %d in journal %v than the start", ErrContradiction, d.Node[:4], s.Through, s.Stream)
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
	return d, lost, nil
}

// shorter refuses a disk whose own journal ends below the source cut, unless its memory holder
// sealed a copy for it. The start has what was lost below the cut, but not what was lost behind
// it. A's certificates are not enough: they count only next to a disk that says how far A's
// stream went (lineage.certifiable), and this one is known to be old. For A's own disk nothing
// stands: its grants and certificates are in no copy.
func (c *lineage) shorter(in RecoverInput) error {
	for _, s := range c.shorts {
		if s.node == c.authority.Sequencer.Node || !c.copied(in, s.node) {
			return s.err
		}
	}
	return nil
}

// StartInside is the start that the checkpoint cp makes, if cp is what a RecoverPrefix found and
// nothing else: its place, its source cuts, its facts and the start that the prefix began at. One
// inside the same authority must be named as the predecessor. Whoever may lead a recovery calls it
// with its own prefix and writes the digest down durably. The images are not checked here.
func (r *Recovered) StartInside(cp record.MixedClosureCheckpoint) (*Start, error) {
	if !r.prefix || cp.Mixed.Version != 3 || cp.Mixed.Start == nil {
		return nil, fmt.Errorf("%w: no start inside an authority, or no prefix that proves it", ErrUnsupported)
	}
	m := cp.Manifest
	same := len(m.Sources) == len(r.place.Sources) && m.IssuedThrough == m.Cut.Slot.Serial && len(m.Unresolved) == 0
	for _, s := range m.Sources {
		same = same && slices.ContainsFunc(r.place.Sources, func(x record.SourceCut) bool { return reflect.DeepEqual(s, x) })
	}
	if !same {
		return nil, fmt.Errorf("%w: the checkpoint has other sources than the prefix that its facts are from", ErrContradiction)
	}
	if m.Predecessor != nil && (r.start == nil || *m.Predecessor != r.start.Digest) || m.Predecessor == nil && r.start.within(m.Authority) != nil {
		return nil, fmt.Errorf("%w: the checkpoint names another start than the prefix began at", ErrContradiction)
	}
	facts, err := r.StartFacts(m.Cut, cp.Mixed.Start.Images)
	if err != nil {
		return nil, err
	}
	digest, err := record.MixedClosureCheckpointDigest(cp)
	if err != nil {
		return nil, err
	}
	want, err := record.MixedClosureCheckpointDigest(record.MixedClosureCheckpoint{Manifest: m, Mixed: facts})
	if err != nil || digest != want {
		return nil, fmt.Errorf("%w: the start has other facts than the prefix", ErrContradiction)
	}
	cp.Mixed.Identities = facts.Identities // a decoded checkpoint only names them
	return &Start{Checkpoint: cp, Digest: digest}, nil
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
