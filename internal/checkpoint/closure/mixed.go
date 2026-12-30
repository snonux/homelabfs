package closure

import (
	"bytes"
	"fmt"
	"reflect"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// openRun refuses a capture while a phase grant is outstanding: a run holds
// the closure until it ends (part 10, item 5).
func (ix *index) openRun(m record.ClosureCheckpoint) error {
	for _, u := range m.Unresolved {
		if txnRange(u.Kind) {
			return refuse(RuleIssued, "a capture inside a run: phase grant %s:%d is outstanding", u.Stream.Origin, u.Sequence)
		}
	}
	selected := map[record.NormalRef]bool{}
	for _, s := range m.Slots {
		selected[s.Grant] = true
	}
	for ref := range ix.phases {
		h := ix.phases[ref]
		if h.Slot.Serial <= m.Cut.Slot.Serial && !selected[ref] {
			return refuse(RuleDecisions, "phase grant %s:%d at or below K is not a selected slot", ref.Stream.Origin, ref.Sequence)
		}
	}
	return nil
}

func (ix *index) decisions(m *record.ClosureCheckpoint, v View) error {
	g, err := ix.txnGraph(v)
	if err != nil {
		return err
	}
	m.Decisions, err = Decisions(*g, m.Cut)
	return err
}

func (ix *index) txnGraph(v View) (*TxnGraph, error) {
	graph := make([]record.RecoveryNode, 0, len(ix.frames))
	for ref, raw := range ix.frames {
		r, err := record.DecodeNormal(raw)
		if err != nil {
			return nil, err
		}
		graph = append(graph, record.RecoveryNode{Frame: ref, Dependencies: typedDeps(r.Payload)})
	}
	slices.SortFunc(graph, func(a, b record.RecoveryNode) int { return compareRefs(a.Frame, b.Frame) })
	issued := v.Cut.Slot.Serial
	for _, h := range ix.phases {
		issued = max(issued, h.Slot.Serial)
	}
	for _, g := range ix.grants {
		issued = max(issued, g.Slot.Serial)
	}
	cut := v.Cut
	return &TxnGraph{Recovery: record.NormalRecovery{Authority: v.Authority, IssuedThrough: issued, Selected: &cut, Graph: graph}, Frames: ix.frames, Start: ix.start}, nil
}

func typedDeps(payload any) []record.NormalRef {
	var refs []record.NormalRef
	var walk func(reflect.Value)
	walk = func(v reflect.Value) {
		switch {
		case v.Kind() == reflect.Pointer || v.Kind() == reflect.Interface:
			if !v.IsNil() {
				walk(v.Elem())
			}
		case v.Type() == reflect.TypeFor[record.NormalRef]():
			refs = append(refs, v.Interface().(record.NormalRef))
		case v.Kind() == reflect.Struct:
			for i := range v.NumField() {
				walk(v.Field(i))
			}
		case v.Kind() == reflect.Slice && v.Type().Elem().Kind() != reflect.Uint8:
			for i := range v.Len() {
				walk(v.Index(i))
			}
		}
	}
	walk(reflect.ValueOf(payload))
	if f, ok := payload.(record.OriginFragment); ok {
		if ref, err := record.NormalReference(f.GrantBytes); err == nil {
			refs = append(refs, ref)
		}
	}
	slices.SortFunc(refs, compareRefs)
	return slices.CompactFunc(refs, func(a, b record.NormalRef) bool { return a == b })
}

// CaptureMixed builds a 5c checkpoint of a mixed chain: the manifest of
// Capture, and what item 5 says it carries beside the image of today.
// facts is the recovered history at K; History in facts or meta must match. The highest
// serials of earlier authorities are in no stream of v and come from facts.
// With meta.Start it is the next checkpoint in an authority behind a start inside of it: v has
// each stream from the frame at the start's source cut on, and the manifest has the slots after
// the start and names it as its predecessor.
func CaptureMixed(v View, meta Meta, facts record.MixedChain) (record.MixedClosureCheckpoint, error) {
	if facts.Version == 3 && facts.Place != v.Cut { // no recovery proves this one later
		return record.MixedClosureCheckpoint{}, refuse(RuleDecisions, "a start inside an authority at another slot than its facts are of")
	}
	if meta.Start != nil && facts.Version != 3 {
		return record.MixedClosureCheckpoint{}, refuse(RuleDecisions, "a checkpoint behind a start inside an authority that is no such start itself")
	}
	inside := facts.Version == 3
	m, err := capture(v, meta, true, inside)
	if err != nil {
		return record.MixedClosureCheckpoint{}, err
	}
	phase := false
	for _, s := range m.Slots {
		phase = phase || s.Grant.Kind != record.NormalGrantKind
	}
	if !phase && !inside { // it could be an ordinary one. A start inside an authority could not
		return record.MixedClosureCheckpoint{}, refuse(RuleDecisions, "a mixed checkpoint needs a phase slot")
	}
	if facts.Version < 1 || facts.Version > 3 {
		return record.MixedClosureCheckpoint{}, fmt.Errorf("closure capture: a mixed checkpoint needs the recovered history")
	}
	if meta.History != (record.Hash{}) && facts.History != (record.Hash{}) && meta.History != facts.History {
		return record.MixedClosureCheckpoint{}, refuse(RuleDigest, "history digest is not the recovered one")
	}
	if facts.History == (record.Hash{}) {
		facts.History = meta.History
	}
	if facts.History == (record.Hash{}) {
		return record.MixedClosureCheckpoint{}, refuse(RuleDigest, "a mixed checkpoint needs the history digest at its place")
	}
	facts.Place = m.Cut
	facts.Highest = withEarlier(highestSerials(v), facts.Highest)
	return record.MixedClosureCheckpoint{Manifest: m, Mixed: facts}, nil
}

// withEarlier adds the serials of the authorities that no frame of the view is of. The
// view's own is what its frames say; the recovery refuses facts that say another one.
func withEarlier(seen, facts []record.AuthoritySerial) []record.AuthoritySerial {
	out := slices.Clone(seen)
	for _, f := range facts {
		if !slices.ContainsFunc(seen, func(s record.AuthoritySerial) bool { return s.Authority == f.Authority }) {
			out = append(out, f)
		}
	}
	slices.SortFunc(out, func(a, b record.AuthoritySerial) int { return bytes.Compare(a.Authority[:], b.Authority[:]) })
	return out
}

func highestSerials(v View) []record.AuthoritySerial {
	high := map[record.Hash]uint64{}
	for _, s := range v.Streams {
		_ = s.each(func(_ record.NormalRef, raw []byte) error {
			r, err := record.DecodeNormal(raw)
			if err != nil {
				return err
			}
			if g, ok := r.Payload.(record.NormalGrant); ok {
				high[g.Slot.Authority] = max(high[g.Slot.Authority], g.Slot.Serial)
			}
			if h, ok := record.PhaseGrant(r.Payload); ok {
				high[h.Slot.Authority] = max(high[h.Slot.Authority], h.Slot.Serial)
			}
			return nil
		})
	}
	var out []record.AuthoritySerial
	for a, n := range high {
		out = append(out, record.AuthoritySerial{Authority: a, Serial: n})
	}
	slices.SortFunc(out, func(a, b record.AuthoritySerial) int { return bytes.Compare(a.Authority[:], b.Authority[:]) })
	return out
}
