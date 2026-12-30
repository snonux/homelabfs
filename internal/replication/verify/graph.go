package verify

import (
	"bytes"
	"cmp"
	"reflect"
	"slices"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// maxGraphNodes matches the normal3 recovery graph bound.
const maxGraphNodes = 4096

// load returns the decoded creator record for ref after checking its exact
// bytes, and remembers it as part of the slot being verified.
func (f *facts) load(ref record.NormalRef) (record.NormalRecord, error) {
	if r, ok := f.loaded[ref]; ok {
		return r, nil
	}
	raw, ok := f.lookup(ref)
	if !ok {
		return record.NormalRecord{}, reject(fsapi.Unavailable, "missing creator bytes")
	}
	if got, err := record.NormalReference(raw); err != nil || got != ref {
		return record.NormalRecord{}, reject(fsapi.Invalid, "creator bytes differ from reference")
	}
	r, err := record.DecodeNormal(raw)
	if err != nil {
		return record.NormalRecord{}, reject(fsapi.Invalid, "creator bytes do not decode")
	}
	f.loaded[ref] = r
	return r, nil
}

// decode loads ref into out, which must point to the payload type the
// reference's kind promises.
func (f *facts) decode(ref record.NormalRef, out any) error {
	r, err := f.load(ref)
	if err != nil {
		return err
	}
	target, payload := reflect.ValueOf(out).Elem(), reflect.ValueOf(r.Payload)
	if payload.Type() != target.Type() {
		return reject(fsapi.Invalid, "creator record has an unexpected kind")
	}
	target.Set(payload)
	return nil
}

// verifyGraph collects the transitive typed closure of roots and checks it
// with record.VerifyNormalGraphAuthorities. It is used only for a slot without
// predecessor, whose closure is bounded; a missing frame leaves the evidence
// unknown.
func (v *Verifier) verifyGraph(lookup func(record.NormalRef) ([]byte, bool), roots []record.NormalRef, selected record.SelectedRef) error {
	frames := map[record.NormalRef][]byte{}
	var graph []record.RecoveryNode
	for queue := slices.Clone(roots); len(queue) != 0; {
		ref := queue[0]
		queue = queue[1:]
		if _, seen := frames[ref]; seen {
			continue
		}
		if len(frames) >= maxGraphNodes {
			return reject(fsapi.NoSpace, "evidence graph exceeds bound")
		}
		raw, ok := lookup(ref)
		if !ok {
			return reject(fsapi.Unavailable, "missing creator bytes in evidence graph")
		}
		r, err := record.DecodeNormal(raw)
		if err != nil {
			return reject(fsapi.Invalid, "evidence graph frame does not decode")
		}
		deps := typedRefs(r.Payload)
		frames[ref] = raw
		graph = append(graph, record.RecoveryNode{Frame: ref, Dependencies: deps})
		queue = append(queue, deps...)
	}
	slices.SortFunc(graph, func(a, b record.RecoveryNode) int { return compareRefs(a.Frame, b.Frame) })
	recovery := record.NormalRecovery{Authority: v.authority, Selected: &selected, Graph: graph}
	installed, err := record.EncodeNormalAuthority(v.authority) // a lifetime seal is checked against it
	if err != nil {
		return err
	}
	if err := record.VerifyNormalGraphAuthorities(recovery, frames, [][]byte{installed}); err != nil {
		return reject(fsapi.Invalid, "evidence graph: "+err.Error())
	}
	return nil
}

// typedRefs returns the sorted unique NormalRefs a payload names, including
// the grant enclosed by an OriginFragment, as VerifyNormalGraph requires.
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
	if p, ok := payload.(record.OriginFragment); ok {
		if ref, err := record.NormalReference(p.GrantBytes); err == nil {
			refs = append(refs, ref)
		}
	}
	slices.SortFunc(refs, compareRefs)
	return slices.Compact(refs)
}

// compareRefs orders refs like the normal3 set key: stream fields in wire
// order, then sequence. Equal keys with different bytes stay adjacent and are
// rejected by the codec as a duplicate set key.
func compareRefs(a, b record.NormalRef) int {
	x, y := a.Stream, b.Stream
	for _, pair := range [][2]record.UUID{{x.Cluster, y.Cluster}, {x.Volume, y.Volume}, {x.Generation, y.Generation}, {x.Configuration, y.Configuration}} {
		if c := bytes.Compare(pair[0][:], pair[1][:]); c != 0 {
			return c
		}
	}
	if c := cmp.Compare(x.Epoch, y.Epoch); c != 0 {
		return c
	}
	for _, pair := range [][2]record.UUID{{x.Origin, y.Origin}, {x.Journal, y.Journal}} {
		if c := bytes.Compare(pair[0][:], pair[1][:]); c != 0 {
			return c
		}
	}
	return cmp.Compare(a.Sequence, b.Sequence)
}
