package olddir

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"reflect"
	"slices"
	"strings"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/rollback"
)

// named collects what the records of a directory name.
type named struct {
	generations   map[record.UUID]bool
	epoch, serial uint64
	slots         map[record.Hash]uint64              // the highest of each authority
	of            record.Hash                         // the authority whose slots the value counts that is being walked
	stray         error                               // a slot of which nothing says whose it is
	losses        map[record.Hash]rollback.StatedLoss // by the hash of the frame
	set           record.UUID                         // whose records are wanted; zero: of none
	records       map[record.Hash][]byte
	covered       map[record.OriginStream]uint64           // how far a checkpoint has each stream
	written       map[record.OriginStream]record.NormalRef // the highest frame of each stream that anything names
	carried       bool                                     // bytes within the value may be a record: carrier
}

func newNamed() *named {
	return &named{generations: map[record.UUID]bool{}, slots: map[record.Hash]uint64{}, losses: map[record.Hash]rollback.StatedLoss{}, records: map[record.Hash][]byte{}, covered: map[record.OriginStream]uint64{}, written: map[record.OriginStream]record.NormalRef{}}
}

const (
	frameMagic  = "HFSNREC\x00"
	objectMagic = "HFSNOBJ\x00"
)

// frame takes one whole normal frame.
func (n *named) frame(raw []byte) (record.NormalRecord, error) {
	r, err := record.DecodeNormal(raw)
	if err != nil {
		return r, err
	}
	n.value(r)
	var set record.UUID
	switch p := r.Payload.(type) {
	case record.NormalLossRecovery:
		n.losses[sha256.Sum256(raw)] = rollback.StatedLoss{Transition: p.Transition, Generation: p.NewGeneration, Frame: sha256.Sum256(raw)}
	case record.SnapshotBarrier:
		set = p.Set
	case record.SnapshotHoldAck:
		set = p.Set
	case record.BackupRelease:
		set = p.Set
	}
	if n.set.Valid() && set == n.set {
		n.records[sha256.Sum256(raw)] = bytes.Clone(raw)
	}
	return r, nil
}

func (n *named) authority(raw []byte) (record.NormalAuthority, error) {
	a, err := record.DecodeNormalAuthority(raw)
	if err == nil {
		n.value(a)
	}
	return a, err
}

// value takes any decoded value. Bytes in it are the data of a client, who may well have a frame in a file, and name nothing.
func (n *named) value(v any) { n.under(v, false) }

// uncounted is value for the record of a retirement. Its cut is a slot that the directory of the set has itself, and no retirement may change the slots.
func (n *named) uncounted(v any) {
	slots := n.slots
	n.slots = map[record.Hash]uint64{}
	n.value(v)
	n.slots = slots
}

// carrier is value for a record of the control plane, which has frames, authorities and promises as bytes.
func (n *named) carrier(v any) { n.under(v, true) }

func (n *named) under(v any, carried bool) {
	before, of := n.carried, n.of
	n.carried, n.of = carried, record.Hash{}
	n.walk(reflect.ValueOf(v))
	n.carried, n.of = before, of
}

var (
	uuidType      = reflect.TypeFor[record.UUID]()
	namespaceType = reflect.TypeFor[record.NormalNamespace]()
	sourceCutType = reflect.TypeFor[record.SourceCut]()
	refType       = reflect.TypeFor[record.NormalRef]()
	// slotTypes have the number of a slot in the field Serial or Slot. The serial of a replica's policy is none.
	slotTypes = []reflect.Type{reflect.TypeFor[record.OrderedSlot](), reflect.TypeFor[record.SlotMapping](), reflect.TypeFor[record.AuthoritySerial](),
		reflect.TypeFor[record.OrderStart](), reflect.TypeFor[record.OrderStartProven](), reflect.TypeFor[record.ReportFloor]()}
	// counts says where a record names the authority whose slots it counts, itself and in what it encloses.
	counts = map[reflect.Type][]string{
		reflect.TypeFor[record.OrderedSlot]():         {"Authority"},
		reflect.TypeFor[record.AuthoritySerial]():     {"Authority"},
		reflect.TypeFor[record.LifetimeReport]():      {"Authority"},
		reflect.TypeFor[record.LifetimeSeal]():        {"Authority"},
		reflect.TypeFor[record.PlacementTransition](): {"Predecessor"},
		reflect.TypeFor[record.ClosureCheckpoint]():   {"Cut", "Slot", "Authority"},
		reflect.TypeFor[record.OriginCloseReport]():   {"Promise", "PredecessorAuthority"},
		reflect.TypeFor[record.ReportEquivalent]():    {"Promise", "PredecessorAuthority"},
		reflect.TypeFor[record.NormalRecovery]():      {"Selected", "Slot", "Authority"}, // else recovered
	}
)

// count takes a slot of the authority h.
func (n *named) count(h record.Hash, slot uint64, where string) {
	if h == (record.Hash{}) {
		if slot > 0 && n.stray == nil {
			n.stray = fmt.Errorf("a record of the form %s names slot %d and not of which authority", where, slot)
		}
		return
	}
	n.slots[h] = max(n.slots[h], slot)
}

// authorityOf gives the authority whose slots v counts, if it says one. Without a selected slot a recovery is of what it recovers.
func authorityOf(v reflect.Value) (h record.Hash, ok bool) {
	names, ok := counts[v.Type()]
	if !ok {
		return h, false
	}
	at := v
	for _, name := range names {
		if at = at.FieldByName(name); at.Kind() == reflect.Pointer {
			if at.IsNil() {
				return recovered(v), true
			}
			at = at.Elem()
		}
	}
	for i := range h { // Interface would refuse a field that is not exported
		h[i] = byte(at.Index(i).Uint())
	}
	return h, true
}

func recovered(v reflect.Value) (h record.Hash) {
	if !v.CanInterface() {
		return h
	}
	r, ok := v.Interface().(record.NormalRecovery)
	if !ok {
		return h
	}
	a := r.Authority
	if len(r.Predecessors) == 1 {
		a = r.Predecessors[0]
	} else if len(r.Predecessors) > 1 {
		return h
	}
	h, _ = record.NormalAuthorityHash(a) // decoded, so it has one
	return h
}

func (n *named) walk(v reflect.Value) {
	switch v.Kind() {
	case reflect.Pointer, reflect.Interface:
		if !v.IsNil() {
			n.walk(v.Elem())
		}
	case reflect.Slice, reflect.Array:
		if v.Type().Elem().Kind() == reflect.Uint8 {
			if v.Kind() == reflect.Slice && n.carried {
				n.enclosed(v.Bytes())
			}
			return
		}
		for i := range v.Len() {
			n.walk(v.Index(i))
		}
	case reflect.Map:
		for it := v.MapRange(); it.Next(); {
			n.walk(it.Key())
			n.walk(it.Value())
		}
	case reflect.Struct:
		n.structure(v)
	default: // the fields say what a number is
	}
}

func (n *named) structure(v reflect.Value) {
	t := v.Type()
	if t == sourceCutType && v.CanInterface() {
		c := v.Interface().(record.SourceCut)
		n.covered[c.Stream] = max(n.covered[c.Stream], c.Through)
	}
	if t == refType && v.CanInterface() {
		// B's acceptance of a write of A itself is only ever in B's memory, and what A chose names it (docs/spec/Transactions/24-a-set-with-transactions.md). Whatever else the
		// pair writes for the same slot is named too.
		if r := v.Interface().(record.NormalRef); r.Kind != record.NormalAcceptanceKind && r.Sequence > n.written[r.Stream].Sequence {
			n.written[r.Stream] = r
		}
	}
	if h, ok := authorityOf(v); ok {
		defer func(before record.Hash) { n.of = before }(n.of)
		n.of = h
	}
	for i := range t.NumField() {
		f, name := v.Field(i), t.Field(i).Name
		switch {
		case f.Type() == uuidType && strings.HasSuffix(name, "Generation"):
			var id record.UUID
			for j := range id { // Interface would refuse a field that is not exported
				id[j] = byte(f.Index(j).Uint())
			}
			if id.Valid() {
				n.generations[id] = true
			}
		case f.Kind() != reflect.Uint64:
			n.walk(f)
		case strings.HasSuffix(name, "Epoch"):
			n.epoch = max(n.epoch, f.Uint())
		case name == "IssuedThrough" || (name == "Serial" || name == "Slot") && slices.Contains(slotTypes, t):
			n.count(n.of, f.Uint(), t.Name())
		case name == "Serial" && t == namespaceType:
			n.serial = max(n.serial, f.Uint())
		}
	}
}

// enclosed takes bytes within a value. A frame or an authority names more, and so does the promise in an answer, which has no magic.
func (n *named) enclosed(raw []byte) {
	switch {
	case bytes.HasPrefix(raw, []byte(frameMagic)):
		_, _ = n.frame(raw)
	case bytes.HasPrefix(raw, []byte(objectMagic)):
		_, _ = n.authority(raw)
	default:
		if p, err := record.DecodeTransitionPromise(raw); err == nil {
			n.value(p)
		}
	}
}
