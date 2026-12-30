package closure

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// Stream is one verified durable contiguous prefix of an origin stream,
// starting at sequence Anchor. Capture never reads RAM-only frames: owner
// A's committed RAM overlay is capture input only once it is durable here.
//
// It has either all its Frames, or Read (stream.go), of which only the frames that a
// manifest needs are kept.
type Stream struct {
	Stream record.OriginStream
	Anchor uint64
	Frames [][]byte
	Read   *Read
}

// View is a committed view of the closure at the capture gate: the
// installed authority, K (the newest selected slot) and every stream of the
// obligation inventory as its durable prefix.
type View struct {
	Authority record.NormalAuthority
	Cut       record.SelectedRef
	Streams   []Stream
}

// Meta carries the fields Capture does not derive from the view: the
// baseline and archive artifacts are produced elsewhere (no service
// integration, no semantic compaction here).
type Meta struct {
	Checkpoint                record.UUID
	Promise                   *record.NormalRef
	Predecessor               *record.ClosureCheckpoint
	Baseline                  record.ArtifactRef
	Catalog, Payload, Ledgers record.Hash
	Archive                   []record.ArchiveRef // in any order
	Pins                      []record.RetentionPin
	Evidence                  []byte
	// Anchors names, per stream, the first sequence the checkpoint chain
	// archived when that is below the view's first frame: the frames between
	// were released. A stream it does not name starts at the view's Anchor.
	Anchors map[record.OriginStream]uint64
	// History is the digest of the history at K, which a 5c checkpoint carries
	// and a recovery that starts at it cannot compute (part 10, item 5).
	History record.Hash
	// Start is the start inside the view's authority that CaptureMixed goes on from (behind.go).
	Start *record.MixedClosureCheckpoint
}

// Frames indexes every frame of the view that is in memory by its exact ref.
func (v View) Frames() (map[record.NormalRef][]byte, error) {
	out := map[record.NormalRef][]byte{}
	for _, s := range v.Streams {
		err := s.each(func(ref record.NormalRef, raw []byte) error { out[ref] = raw; return nil })
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

// index holds the decoded payloads Capture needs, keyed for lookup.
type index struct {
	frames     map[record.NormalRef][]byte
	selections map[record.NormalRef]record.SlotSelection
	grants     map[record.NormalRef]record.NormalGrant
	phases     map[record.NormalRef]record.TxnSlot
	choices    map[record.NormalRef]record.OriginChoice
	results    map[record.NormalRef]record.NormalRef // selection certificate -> result
	order      []record.NormalRef                    // grants in stream order
	mixed      bool
	start      *record.MixedClosureCheckpoint // all of the above lies behind it
}

func newIndex(v View, allowMixed bool) (*index, error) {
	ix := &index{frames: map[record.NormalRef][]byte{}, selections: map[record.NormalRef]record.SlotSelection{}, grants: map[record.NormalRef]record.NormalGrant{},
		phases: map[record.NormalRef]record.TxnSlot{}, choices: map[record.NormalRef]record.OriginChoice{}, results: map[record.NormalRef]record.NormalRef{}}
	for _, s := range v.Streams { // in order: of two results for one selection the later counts
		if !allowMixed && s.Read != nil && s.Read.phase != nil {
			return nil, phaseSlot(*s.Read.phase)
		}
		if err := keptPhase(s); err != nil {
			return nil, err
		}
		err := s.each(func(ref record.NormalRef, raw []byte) error {
			if !allowMixed && txnRange(ref.Kind) {
				return phaseSlot(ref)
			}
			r, err := record.DecodeNormal(raw)
			if err != nil {
				return err
			}
			ix.frames[ref] = raw
			ix.add(ref, r.Payload)
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	return ix, nil
}

// keptPhase refuses a stream that read a phase grant and did not keep its bytes:
// a mixed capture needs them, and a kind 3 capture still refuses the grant.
func keptPhase(s Stream) error {
	if s.Read == nil || s.Read.phase == nil {
		return nil
	}
	for _, f := range s.Read.kept {
		if f.sequence == s.Read.phase.Sequence {
			return nil
		}
	}
	return phaseSlot(*s.Read.phase)
}

// phaseSlot refuses a capture over a phase grant of a transaction or its setup
// (docs/spec/Transactions/05-one-order.md, item 2). A manifest maps ordinary slots only:
// it would leave the grant out without a word, and a trim or a handover would rely on it.
func phaseSlot(ref record.NormalRef) error {
	return refuse(RuleDecisions, "a capture cannot carry the phase grant of kind %d at %d of origin %s yet", ref.Kind, ref.Sequence, ref.Stream.Origin)
}

func (ix *index) add(ref record.NormalRef, payload any) {
	switch p := payload.(type) {
	case record.SlotSelection:
		ix.selections[ref] = p
	case record.NormalGrant:
		ix.grants[ref] = p
		ix.order = append(ix.order, ref)
	case record.OriginChoice:
		ix.choices[ref] = p
	case record.NormalResult:
		ix.results[p.Selected.Certificate] = ref
	default:
		if h, ok := record.PhaseGrant(p); ok {
			ix.phases[ref] = h
			ix.order = append(ix.order, ref)
			ix.mixed = true
		}
	}
}

// Capture builds the closure checkpoint manifest for K from a committed
// view. It refuses phase grants, which require CaptureMixed. It runs Verify
// (with every view stream as the obligation inventory) and VerifyFrames, so a
// returned manifest has passed both.
func Capture(v View, meta Meta) (record.ClosureCheckpoint, error) {
	return capture(v, meta, false, false)
}

// capture takes the frames as a typed graph if the view has a phase grant, and always if typed.
func capture(v View, meta Meta, allowMixed, typed bool) (record.ClosureCheckpoint, error) {
	pred, err := before(meta.Predecessor, meta.Start)
	if err != nil {
		return record.ClosureCheckpoint{}, err
	}
	ix, err := newIndex(v, allowMixed)
	if err != nil {
		return record.ClosureCheckpoint{}, err
	}
	ix.mixed = ix.mixed || typed
	if meta.Start != nil {
		if err := ix.behind(*meta.Start); err != nil {
			return record.ClosureCheckpoint{}, err
		}
	}
	h, err := record.NormalAuthorityHash(v.Authority)
	if err != nil {
		return record.ClosureCheckpoint{}, err
	}
	m := record.ClosureCheckpoint{Checkpoint: meta.Checkpoint, Cluster: v.Authority.Cluster, Closure: v.Authority.Closure, Authority: h,
		Promise: meta.Promise, Cut: v.Cut, Baseline: meta.Baseline, Catalog: meta.Catalog, Payload: meta.Payload, Ledgers: meta.Ledgers,
		Pins: meta.Pins, Evidence: meta.Evidence}
	if pred != nil {
		d, err := pred.digest()
		if err != nil {
			return record.ClosureCheckpoint{}, err
		}
		m.Predecessor = &d
	}
	if m.Slots, err = ix.chain(m, pred); err != nil {
		return record.ClosureCheckpoint{}, err
	}
	if m.Volumes, err = volumeCuts(v.Authority, ix, m.Slots, pred); err != nil {
		return record.ClosureCheckpoint{}, err
	}
	if m.Sources, err = sourceCuts(v.Streams, meta.Anchors); err != nil {
		return record.ClosureCheckpoint{}, err
	}
	m.Archive = slices.Clone(meta.Archive)
	slices.SortFunc(m.Archive, func(a, b record.ArchiveRef) int {
		return cmp.Or(bytes.Compare(streamKey(a.Stream), streamKey(b.Stream)), cmp.Compare(a.FirstIndex, b.FirstIndex))
	})
	ix.unresolved(&m)
	if err := ix.openRun(m); err != nil {
		return record.ClosureCheckpoint{}, err
	}
	if ix.mixed {
		if err := ix.decisions(&m, v); err != nil {
			return record.ClosureCheckpoint{}, err
		}
	}
	return m, verifyCaptured(m, v, ix, meta)
}

func verifyCaptured(m record.ClosureCheckpoint, v View, ix *index, meta Meta) error {
	in := Inputs{Authority: v.Authority, Predecessor: meta.Predecessor, Start: meta.Start, Promise: m.Promise}
	for _, s := range v.Streams {
		in.Required = append(in.Required, s.Stream)
	}
	if ix.mixed {
		g, err := ix.txnGraph(v)
		if err != nil {
			return err
		}
		in.Transactions = g
	}
	if err := Verify(m, in); err != nil {
		return err
	}
	pred, err := before(meta.Predecessor, meta.Start)
	if err != nil {
		return err
	}
	return verifyFrames(m, ix.frames, pred)
}

// chain walks the selection certificates from K back to the predecessor's
// K (or serial 1) and maps each slot to its grant, choice, fragment and
// result. A certificate missing from the durable view fails the capture.
func (ix *index) chain(m record.ClosureCheckpoint, pred *predecessor) ([]record.SlotMapping, error) {
	// Keep the predecessor digest across a transition. Only a predecessor
	// in this same lineage contributes a serial to the new chain.
	start, err := firstSerial(m, pred)
	if err != nil {
		return nil, err
	}
	k := m.Cut
	var slots []record.SlotMapping
	for cert := k.Certificate; k.Slot.Serial >= start; {
		sel, ok := ix.selections[cert]
		if !ok {
			return nil, fmt.Errorf("closure capture: selection %s:%d is not in a durable source", cert.Stream.Origin, cert.Sequence)
		}
		slot, err := ix.slot(cert, sel)
		if err != nil {
			return nil, err
		}
		slots = append(slots, slot)
		if sel.Slot.Serial == start {
			break
		}
		if sel.Predecessor == nil {
			return nil, errors.New("closure capture: selection chain ends before the predecessor's K")
		}
		cert = sel.Predecessor.Certificate
	}
	slices.Reverse(slots)
	return slots, nil
}

func (ix *index) slot(cert record.NormalRef, sel record.SlotSelection) (record.SlotMapping, error) {
	s := record.SlotMapping{Serial: sel.Slot.Serial, Selection: cert, Grant: sel.Grant, Choice: sel.Choice}
	choice, ok := ix.choices[sel.Choice]
	if !ok {
		return s, fmt.Errorf("closure capture: slot %d choice is not in a durable source", s.Serial)
	}
	for _, f := range choice.Fragment {
		raw, ok := ix.frames[f]
		if !ok {
			continue
		}
		if r, err := record.DecodeNormal(raw); err == nil {
			if frag, isFragment := r.Payload.(record.OriginFragment); isFragment && sha256.Sum256(frag.GrantBytes) == sel.Grant.SHA256 {
				s.Fragment = f
				if !stagedByRight(s, sel.Slot, choice, frag, ix.frames) {
					s.Fragment = record.NormalRef{}
				}
			}
		}
	}
	if s.Fragment == (record.NormalRef{}) {
		return s, fmt.Errorf("closure capture: slot %d fragment is not in a durable source", s.Serial)
	}
	if r, ok := ix.results[cert]; ok {
		s.Result = &r
	}
	return s, nil
}

// ErrNoCut refuses a capture at a place that no slot of one of the volumes lies before.
var ErrNoCut = errors.New("no selected cut for volume")

// volumeCuts takes, per member volume, the newest captured selection that
// affects it, else the predecessor's cut for it.
func volumeCuts(a record.NormalAuthority, ix *index, slots []record.SlotMapping, pred *predecessor) ([]record.VolumeCut, error) {
	var out []record.VolumeCut
	for _, member := range a.Volumes {
		cut := record.VolumeCut{Volume: member.Volume, Generation: member.Generation}
		found := false
		for _, s := range slots {
			if sel := ix.selections[s.Selection]; slices.Contains(sel.Volumes, member.Volume) {
				cut.Cut, found = record.SelectedRef{Slot: sel.Slot, Certificate: s.Selection}, true
			}
		}
		for i := 0; !found && pred != nil && i < len(pred.Volumes); i++ {
			if pred.Volumes[i].Volume == member.Volume {
				cut.Cut, found = pred.Volumes[i].Cut, true
			}
		}
		if !found {
			return nil, fmt.Errorf("closure capture: %w %s", ErrNoCut, member.Volume)
		}
		out = append(out, cut)
	}
	return out, nil
}

// sourceCuts lists every view stream at its durable end, sorted by stream.
func sourceCuts(streams []Stream, anchors map[record.OriginStream]uint64) ([]record.SourceCut, error) {
	out := make([]record.SourceCut, 0, len(streams))
	for _, s := range streams {
		c := record.SourceCut{Stream: s.Stream, Anchor: s.Anchor, Through: s.Through()}
		if n := len(s.Frames); n > 0 {
			ref, _ := record.NormalReference(s.Frames[n-1]) // checked by View.Frames
			c.Last = &ref
		} else if s.Read != nil && s.Read.count > 0 {
			last := s.Read.last
			c.Last = &last
		}
		if first, ok := anchors[s.Stream]; ok {
			if first == 0 || first > s.Anchor {
				return nil, fmt.Errorf("closure capture: origin %s has archive anchor %d and first frame %d", s.Stream.Origin, first, s.Anchor)
			}
			c.Anchor = first
		}
		out = append(out, c)
	}
	slices.SortFunc(out, func(a, b record.SourceCut) int { return bytes.Compare(streamKey(a.Stream), streamKey(b.Stream)) })
	return out, nil
}

// streamKey is the canonical OriginStream byte order (Normal-format.md).
func streamKey(s record.OriginStream) []byte {
	b := slices.Concat(s.Cluster[:], s.Volume[:], s.Generation[:], s.Configuration[:])
	b = binary.BigEndian.AppendUint64(b, s.Epoch)
	return slices.Concat(b, s.Origin[:], s.Journal[:])
}

// unresolved records every grant of K's lineage above K: IssuedThrough,
// one PENDING observation and one dependency node each, in canonical ref
// order (stream, then sequence) across every view stream.
func (ix *index) unresolved(m *record.ClosureCheckpoint) {
	k := m.Cut.Slot
	m.IssuedThrough = k.Serial
	order := slices.Clone(ix.order)
	slices.SortFunc(order, func(a, b record.NormalRef) int {
		if c := bytes.Compare(streamKey(a.Stream), streamKey(b.Stream)); c != 0 {
			return c
		}
		return cmp.Compare(a.Sequence, b.Sequence)
	})
	for _, ref := range order {
		slot, deps, ok := ix.grantAt(ref)
		if !ok || ref.Creator != k.Sequencer || slot.Authority != k.Authority || slot.Serial <= k.Serial {
			continue
		}
		m.IssuedThrough = max(m.IssuedThrough, slot.Serial)
		m.Unresolved = append(m.Unresolved, ref)
		m.Results = append(m.Results, record.ResultObservation{Grant: ref, State: resultPending})
		m.Graph = append(m.Graph, record.RecoveryNode{Frame: ref, Dependencies: deps})
	}
}

func (ix *index) grantAt(ref record.NormalRef) (record.OrderedSlot, []record.NormalRef, bool) {
	if g, ok := ix.grants[ref]; ok {
		return g.Slot, g.Dependencies, true
	}
	if h, ok := ix.phases[ref]; ok {
		return h.Slot, h.Dependencies, true
	}
	return record.OrderedSlot{}, nil, false
}
