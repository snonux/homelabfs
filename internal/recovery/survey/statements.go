package survey

import (
	"fmt"
	"reflect"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/selection"
	"git.buetow.org/homelabfs/internal/recovery/tornwitness"
)

// memoryKind reports whether the creator of a frame may send it before it is on its disk.
// These are A's and B's: a remote completion needs only the origin's disk and A's memory.
func memoryKind(kind uint16) bool {
	switch kind {
	case record.NormalGrantKind, record.NormalAcceptanceKind, record.NormalSelectionKind:
		return true
	}
	return kind >= record.TxnSessionKind && kind <= record.TxnCompleteKind
}

var (
	refType    = reflect.TypeFor[record.NormalRef]()
	slotType   = reflect.TypeFor[record.SelectedRef]()
	streamType = reflect.TypeFor[record.OriginStream]()
	// promiseType names in Exclusions a frame that proves nothing (P1e, docs/spec/Takeover/07-rc09-rc12-rc01-promise-store.md).
	promiseType = reflect.TypeFor[record.TransitionPromise]()
)

// staying are the types whose number is the first frame that has to stay, or the one of which a cut left the beginning. It may
// not be there yet, or never was, so they say only that the frames before it were.
var staying = map[reflect.Type]bool{
	reflect.TypeFor[record.SnapshotFloor](): true,
	reflect.TypeFor[record.StreamStart]():   true,
	reflect.TypeFor[record.RetentionPin]():  true,
	reflect.TypeFor[record.TornTail]():      true,
}

// sayings collects what decoded records say of the authority's journals and slots.
type sayings struct {
	scope
	statements []selection.Statement
	selected   uint64
	unknown    error // something names a journal in a way that this version does not know
}

func (c *sayings) walk(v reflect.Value) {
	switch v.Kind() {
	case reflect.Pointer, reflect.Interface:
		if !v.IsNil() {
			c.walk(v.Elem())
		}
	case reflect.Slice, reflect.Array:
		if v.Type().Elem().Kind() == reflect.Uint8 {
			return // enclosed frames are taken where their kind is known
		}
		for i := range v.Len() {
			c.walk(v.Index(i))
		}
	case reflect.Map:
		for it := v.MapRange(); it.Next(); {
			c.walk(it.Key())
			c.walk(it.Value())
		}
	case reflect.Struct:
		c.structure(v)
	default: // numbers, texts and flags name no journal
	}
}

func (c *sayings) structure(v reflect.Value) {
	switch v.Type() {
	case refType:
		c.ref(v.Interface().(record.NormalRef))
		return
	case promiseType:
		c.promise(v.Interface().(record.TransitionPromise))
		return
	case slotType:
		if s := v.Interface().(record.SelectedRef); s.Slot.Authority == c.hash {
			c.selected = max(c.selected, s.Slot.Serial)
		}
	}
	for i := range v.NumField() {
		if f := v.Field(i); f.Type() != streamType {
			c.walk(f)
		} else if s := f.Interface().(record.OriginStream); c.journal(s) {
			c.counted(v, s)
		}
	}
}

func (c *sayings) ref(r record.NormalRef) {
	if memoryKind(r.Kind) {
		c.names(r, 0)
		return
	}
	c.names(r, r.Sequence)
}

// promise takes what p names. Under a successor that is the first frame of a journal of the node that led the attempt, if that node had no
// certificate to name. The reports of an attempt have it perhaps before anybody has a copy of that frame, so the disk of that node can be
// lost with it, and a later attempt must not want it from the new disk. If the journal has such a frame, it is that one.
//
// So a survey does not see by this name that the disk lost that journal. Others do before it: a node of the pair without a frame of its own is
// NEEDS_OPERATOR(no-last-frame) in the plan and at C2, and disk-fill gives the partner one only once it proved that the authority never
// served (internal/recovery/diskfill/never.go). Whoever loosens one of these has to look here again.
func (c *sayings) promise(p record.TransitionPromise) {
	for _, r := range p.Exclusions {
		if r.Kind == record.NormalOpen {
			c.names(r, 0)
		} else {
			c.ref(r)
		}
	}
}

func (c *sayings) names(r record.NormalRef, through uint64) {
	if c.journal(r.Stream) {
		c.statements = append(c.statements, selection.Statement{Stream: r.Stream, Through: through, Frame: &r})
	}
}

// counted takes the fields of v that count frames of stream.
func (c *sayings) counted(v reflect.Value, stream record.OriginStream) {
	fields, known := tornwitness.CountedFields(v.Type())
	if !known {
		c.unknown = fmt.Errorf("a %s names journal %s in a way that this version does not know", v.Type(), stream.Journal)
		return
	}
	for _, name := range fields {
		n := v.FieldByName(name).Uint()
		if n > 0 && staying[v.Type()] {
			n--
		}
		if n > 0 {
			c.statements = append(c.statements, selection.Statement{Stream: stream, Through: n})
		}
	}
}
