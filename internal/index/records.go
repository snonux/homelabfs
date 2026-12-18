package index

import (
	"encoding/binary"
	"fmt"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// Catalog, ledger and derived buckets of layout V2 (design 4.1; storage
// step S4b, docs/design/Storage-core-S4-plan.md 2.2). Keys hold the 16-byte
// allocation of an object of this volume (every object, name parent and
// pinned object of a store has the volume as its home); values hold full
// 32-byte object IDs wherever a foreign object may appear.
const (
	Objects      = "obj"    // allocation -> ObjectRecord
	Entries      = "ent"    // parent allocation, raw name -> EntryRecord (live names)
	Tombs        = "tomb"   // parent allocation, raw name -> revision (removed names)
	Pins         = "pin"    // pin UUID -> PinRecord
	PinsByObject = "pinobj" // allocation, pin UUID -> empty
	Retired      = "ret"    // allocation -> Descriptor
	Receipts     = "op"     // slot -> ReceiptRecord
	OperationIDs = "opid"   // operation UUID -> slot
	Orphans      = "orph"   // allocation -> empty (decision P4)
)

// PinsByObject lists every pin of an object, active or released, not only
// the active ones the design table names: the service's retirement request
// carries all pins of the object (S4a A4, objectPins), and the reap reads
// them by one seek (S4b decision P17).

// Descriptor binds an allocation to its kind and creation operation (the
// fields of storage.Descriptor).
type Descriptor struct {
	Object   fsapi.ObjectID
	Kind     fsapi.Kind
	Creation fsapi.UUID
}

// Reference is one name of an object (storage.Reference).
type Reference struct {
	Parent   fsapi.ObjectID
	Name     string
	Revision uint64
}

// Parent is a directory's parent relation (storage.Parent).
type Parent struct {
	Revision      uint64
	Object        fsapi.ObjectID
	EntryRevision uint64
}

// ObjectRecord is the value of Objects: the fields of storage.Object.
type ObjectRecord struct {
	Descriptor     Descriptor
	Attr           fsapi.Attr
	Text           []byte
	LedgerRevision uint64
	References     []Reference
	Parent         *Parent
}

// EntryRecord is the value of Entries: a live name.
type EntryRecord struct {
	Revision uint64
	Target   fsapi.ObjectID
}

// FrameRef names one journal frame (the fields of record.FrameRef). The
// zero value, stream kind 0, means none.
type FrameRef struct {
	StreamKind                    uint8
	Reporter, ReporterIncarnation *fsapi.UUID
	Position                      fsapi.Position
	SHA256                        [32]byte
}

// PinRecord is the value of Pins. Release is the frame that released the
// pin (decision P5): nil while the pin is active.
type PinRecord struct {
	Object                  fsapi.ObjectID
	Generation, Incarnation fsapi.UUID
	Active                  bool
	Release                 *FrameRef
}

// ReceiptRecord is the value of Receipts: one applied slot's operation.
type ReceiptRecord struct {
	ID     fsapi.UUID
	SHA256 [32]byte
}

// AllocationKey is the key of Objects, Retired and Orphans.
func AllocationKey(a fsapi.UUID) []byte { return append([]byte(nil), a[:]...) }

// ParseAllocationKey refuses a key that is not 16 bytes.
func ParseAllocationKey(k []byte) (fsapi.UUID, error) {
	var a fsapi.UUID
	if len(k) != len(a) {
		return a, fmt.Errorf("%w: allocation key of %d bytes", ErrCorrupt, len(k))
	}
	copy(a[:], k)
	return a, nil
}

// NameKey is the key of Entries and Tombs: parent allocation, raw name. The
// names of one parent are contiguous and in raw byte order.
func NameKey(parent fsapi.UUID, name string) []byte {
	return append(append(make([]byte, 0, 16+len(name)), parent[:]...), name...)
}

// ParseNameKey splits a name key; the name may not be empty.
func ParseNameKey(k []byte) (fsapi.UUID, string, error) {
	var p fsapi.UUID
	if len(k) <= len(p) {
		return p, "", fmt.Errorf("%w: name key of %d bytes", ErrCorrupt, len(k))
	}
	copy(p[:], k)
	return p, string(k[len(p):]), nil
}

// PairKey is the key of PinsByObject: allocation, pin UUID.
func PairKey(a, b fsapi.UUID) []byte { return append(append(make([]byte, 0, 32), a[:]...), b[:]...) }

// ParsePairKey refuses a key that is not 32 bytes.
func ParsePairKey(k []byte) (fsapi.UUID, fsapi.UUID, error) {
	var a, b fsapi.UUID
	if len(k) != 32 {
		return a, b, fmt.Errorf("%w: pair key of %d bytes", ErrCorrupt, len(k))
	}
	copy(a[:], k[:16])
	copy(b[:], k[16:])
	return a, b, nil
}

// SlotKey is the key of Receipts and the value of OperationIDs.
func SlotKey(slot uint64) []byte { return binary.BigEndian.AppendUint64(nil, slot) }

// ParseSlot refuses a slot that is not 8 bytes.
func ParseSlot(k []byte) (uint64, error) {
	if len(k) != 8 {
		return 0, fmt.Errorf("%w: slot of %d bytes", ErrCorrupt, len(k))
	}
	return binary.BigEndian.Uint64(k), nil
}

// UUIDKey is the key of Pins and OperationIDs.
func UUIDKey(id fsapi.UUID) []byte { return AllocationKey(id) }

// ParseUUIDKey refuses a key that is not 16 bytes.
func ParseUUIDKey(k []byte) (fsapi.UUID, error) { return ParseAllocationKey(k) }
