package olddir

import (
	"bytes"
	"crypto/sha256"
	"reflect"
	"slices"
	"strings"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/rollback"
)

// named collects what the records of a directory name.
type named struct {
	generations         map[record.UUID]bool
	slot, epoch, serial uint64
	losses              map[record.Hash]rollback.StatedLoss // by the hash of the frame
	set                 record.UUID                         // whose records are wanted; zero: of none
	records             map[record.Hash][]byte
	covered             map[record.OriginStream]uint64 // how far a checkpoint has each stream
	carried             bool                           // bytes within the value may be a record: carrier
}

func newNamed() *named {
	return &named{generations: map[record.UUID]bool{}, losses: map[record.Hash]rollback.StatedLoss{}, records: map[record.Hash][]byte{}, covered: map[record.OriginStream]uint64{}}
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

// carrier is value for a record of the control plane, which has frames, authorities and promises as bytes.
func (n *named) carrier(v any) { n.under(v, true) }

func (n *named) under(v any, carried bool) {
	before := n.carried
	n.carried = carried
	n.walk(reflect.ValueOf(v))
	n.carried = before
}

var (
	uuidType      = reflect.TypeFor[record.UUID]()
	namespaceType = reflect.TypeFor[record.NormalNamespace]()
	sourceCutType = reflect.TypeFor[record.SourceCut]()
	// slotTypes have the number of a slot in the field Serial or Slot. The serial of a replica's policy is none.
	slotTypes = []reflect.Type{reflect.TypeFor[record.OrderedSlot](), reflect.TypeFor[record.SlotMapping](), reflect.TypeFor[record.AuthoritySerial](),
		reflect.TypeFor[record.OrderStart](), reflect.TypeFor[record.OrderStartProven](), reflect.TypeFor[record.ReportFloor]()}
)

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
			n.slot = max(n.slot, f.Uint())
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
