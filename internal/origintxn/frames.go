package origintxn

import (
	"bytes"
	"fmt"
	"reflect"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// Journals names a node's creator stream for one member volume.
type Journals func(node, volume record.UUID) record.OriginStream

// Streams allocates one launch's creator positions. Roles colocated on one
// launch share one Streams, because their frames share the sequence space.
type Streams struct {
	self     record.Launch
	journals Journals
	next     map[record.OriginStream]uint64
	place    Placer // of an Order, which then owns the positions
}

// NewStreams returns the creator positions of self, starting at sequence 1.
func NewStreams(self record.Launch, journals Journals) *Streams {
	return &Streams{self: self, journals: journals, next: map[record.OriginStream]uint64{}}
}

// NewPlacedStreams returns the creator positions of A where an Order owns them:
// every frame of every role of A is written through place.
func NewPlacedStreams(self record.Launch, journals Journals, place Placer) *Streams {
	s := NewStreams(self, journals)
	s.place = place
	return s
}

// Self is the launch that creates the frames.
func (s *Streams) Self() record.Launch { return s.self }

// encode writes payload as the next frame of self's stream for volume.
func (s *Streams) encode(volume, operation record.UUID, payload any) ([]byte, record.NormalRef, error) {
	return s.encodeWith(s.place, volume, operation, payload)
}

func (s *Streams) encodeWith(place Placer, volume, operation record.UUID, payload any) ([]byte, record.NormalRef, error) {
	stream := s.journals(s.self.Node, volume)
	if place == nil {
		sequence := s.next[stream] + 1
		raw, ref, err := s.frame(stream, sequence, operation, payload)
		if err == nil {
			s.next[stream] = sequence
		}
		return raw, ref, err
	}
	var raw []byte
	var ref record.NormalRef
	err := place(volume, func(sequence uint64) ([]byte, record.NormalRef, error) {
		var err error
		raw, ref, err = s.frame(stream, sequence, operation, payload)
		return raw, ref, err
	})
	if err != nil {
		return nil, record.NormalRef{}, err
	}
	return raw, ref, nil
}

func (s *Streams) frame(stream record.OriginStream, sequence uint64, operation record.UUID, payload any) ([]byte, record.NormalRef, error) {
	raw, err := record.EncodeNormal(record.NormalRecord{Stream: stream, Sequence: sequence, Operation: operation, Creator: s.self, Payload: payload})
	if err != nil {
		return nil, record.NormalRef{}, fmt.Errorf("origintxn: encode %T: %w", payload, err)
	}
	ref, err := record.NormalReference(raw)
	if err != nil {
		return nil, record.NormalRef{}, err
	}
	return raw, ref, nil
}

// decoded is one frame with its reference.
type decoded struct {
	raw []byte
	ref record.NormalRef
	rec record.NormalRecord
}

func decode(raw []byte) (decoded, error) {
	rec, err := record.DecodeNormal(raw)
	if err != nil {
		return decoded{}, fmt.Errorf("%w: %v", ErrBinding, err)
	}
	ref, err := record.NormalReference(raw)
	if err != nil {
		return decoded{}, fmt.Errorf("%w: %v", ErrBinding, err)
	}
	return decoded{raw: raw, ref: ref, rec: rec}, nil
}

// decodeAs decodes a frame whose payload must have type T, created by creator.
func decodeAs[T any](raw []byte, creator record.Launch) (decoded, T, error) {
	var zero T
	d, err := decode(raw)
	if err != nil {
		return d, zero, err
	}
	p, ok := d.rec.Payload.(T)
	if !ok || d.rec.Creator != creator {
		return d, zero, fmt.Errorf("%w: %T from %v", ErrBinding, d.rec.Payload, d.rec.Creator.Node)
	}
	return d, p, nil
}

// headerOf returns the slot header of a kind 3 grant or of a phase grant.
func headerOf(payload any) (record.TxnSlot, bool) {
	if g, ok := payload.(record.NormalGrant); ok {
		return record.TxnSlot{Authority: g.Authority, Slot: g.Slot, Predecessor: g.Predecessor, Baseline: g.Baseline, Origin: g.Origin, OriginLaunch: g.OriginLaunch,
			Recipient: g.Recipient, Result: g.Result, NoEffectResult: g.NoEffectResult, Dependencies: g.Dependencies, Cuts: g.Cuts}, true
	}
	v := reflect.ValueOf(payload)
	if v.Kind() != reflect.Struct {
		return record.TxnSlot{}, false
	}
	h, ok := v.FieldByName("Header").Interface().(record.TxnSlot)
	return h, ok
}

// grant is a decoded grant frame as every role holds it.
type grant struct {
	decoded
	header record.TxnSlot
}

func decodeGrant(raw []byte) (grant, error) {
	d, err := decode(raw)
	if err != nil {
		return grant{}, err
	}
	if _, ok := d.rec.Payload.(record.NormalGrant); !ok && !phaseKind(d.ref.Kind) {
		return grant{}, fmt.Errorf("%w: kind %d is not a grant", ErrBinding, d.ref.Kind)
	}
	h, ok := headerOf(d.rec.Payload)
	if !ok || d.rec.Creator != h.Slot.Sequencer {
		return grant{}, fmt.Errorf("%w: grant header", ErrBinding)
	}
	return grant{decoded: d, header: h}, nil
}

func phaseKind(kind uint16) bool {
	return kind >= record.TxnSessionKind && kind <= record.TxnCompleteKind
}

// typedRefs returns the sorted unique refs a payload names, including the
// grant an OriginFragment encloses, as the graph check requires.
func typedRefs(payload any) []record.NormalRef {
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
	return slices.Compact(refs)
}

// compareRefs orders refs by their canonical encoding, the wire set order.
func compareRefs(a, b record.NormalRef) int {
	x, _ := record.EncodeNormalRef(a)
	y, _ := record.EncodeNormalRef(b)
	return bytes.Compare(x, y)
}

// recoveryOf declares every frame with exactly its typed dependencies.
func recoveryOf(a record.NormalAuthority, issued uint64, selected *record.SelectedRef, frames map[record.NormalRef][]byte) (record.NormalRecovery, error) {
	graph := make([]record.RecoveryNode, 0, len(frames))
	for ref, raw := range frames {
		rec, err := record.DecodeNormal(raw)
		if err != nil {
			return record.NormalRecovery{}, err
		}
		graph = append(graph, record.RecoveryNode{Frame: ref, Dependencies: typedRefs(rec.Payload)})
	}
	slices.SortFunc(graph, func(x, y record.RecoveryNode) int { return compareRefs(x.Frame, y.Frame) })
	return record.NormalRecovery{Authority: a, IssuedThrough: issued, Selected: selected, Graph: graph}, nil
}
