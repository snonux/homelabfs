// Package emergency implements the Emergency-format 2.0 codecs
// (docs/spec/Emergency-format.md): the HFS2OBJ object envelope, ObjectRef,
// bounded shared primitives, Budget and the Approval object. It is a pure
// codec and is not wired into any serving path.
package emergency

import (
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"hash/crc32"
)

// Kind is a standalone emergency object kind (Emergency-format.md
// l.91, 395-403, 638-651).
type Kind uint16

// Known object kinds. Every other value fails closed.
const (
	KindEmergencyAuthority Kind = 1
	KindPlan               Kind = 2
	KindSelection          Kind = 3
	KindControl            Kind = 4
	KindApproval           Kind = 5
	KindGrant              Kind = 6
	KindLossIdentity       Kind = 7
	KindLaunchEvidence     Kind = 8
	KindRevocation         Kind = 9
	KindCheckpoint         Kind = 10
	KindArchive            Kind = 11
	KindSnapshot           Kind = 12
	KindRetrieval          Kind = 13
	KindRetention          Kind = 14
	KindFinalCut           Kind = 15
	KindExitPrepare        Kind = 16
	KindExitCommitted      Kind = 17
	KindReplacement        Kind = 18
	KindPublication        Kind = 19
	KindMigration          Kind = 20
	KindRegistryFrontier   Kind = 21
)

// Known reports whether k is a defined 2.0 object kind.
func (k Kind) Known() bool { return k >= KindEmergencyAuthority && k <= KindRegistryFrontier }

// Envelope constants (Emergency-format.md l.30-37).
const (
	ObjectMagic     = "HFS2OBJ\x00"
	ObjectMajor     = 2
	ObjectMinor     = 0
	objectPrefixLen = 20
	// ObjectOverhead is the 20-byte prefix plus the 4-byte CRC32C.
	ObjectOverhead = objectPrefixLen + 4
	// ObjectMaxLength is the inclusive cap on a complete object.
	ObjectMaxLength = 4 << 20
	// ObjectRefLength is the encoded size of an ObjectRef.
	ObjectRefLength = 2 + 4 + 32
)

var castagnoli = crc32.MakeTable(crc32.Castagnoli)

func crc32c(b []byte) uint32 { return crc32.Checksum(b, castagnoli) }

// Object is a decoded envelope. Payload aliases the decoded input.
type Object struct {
	Kind    Kind
	Payload []byte
}

// EncodeObject wraps payload in the HFS2OBJ envelope with its CRC32C.
func EncodeObject(kind Kind, payload []byte) ([]byte, error) {
	if !kind.Known() {
		return nil, fmt.Errorf("%w: %d", ErrUnknownKind, kind)
	}
	if len(payload) > ObjectMaxLength-ObjectOverhead {
		return nil, fmt.Errorf("%w: payload %d bytes", ErrLength, len(payload))
	}
	w := &writer{b: make([]byte, 0, ObjectOverhead+len(payload))}
	w.raw([]byte(ObjectMagic))
	w.u16(ObjectMajor)
	w.u16(ObjectMinor)
	w.u16(uint16(kind))
	w.u16(0)
	w.u32(uint32(len(payload)))
	w.raw(payload)
	w.u32(crc32c(w.b))
	return w.b, nil
}

// DecodeObject validates the complete envelope: length 24..4 MiB, magic,
// version 2.0, known kind, zero reserved, exact payload length and CRC32C.
// It never modifies b.
func DecodeObject(b []byte) (Object, error) {
	if len(b) < ObjectOverhead || len(b) > ObjectMaxLength {
		return Object{}, fmt.Errorf("%w: %d bytes", ErrLength, len(b))
	}
	if string(b[:8]) != ObjectMagic {
		return Object{}, ErrMagic
	}
	major, minor := binary.BigEndian.Uint16(b[8:]), binary.BigEndian.Uint16(b[10:])
	if major != ObjectMajor || minor != ObjectMinor {
		return Object{}, fmt.Errorf("%w: object %d.%d", ErrVersion, major, minor)
	}
	kind := Kind(binary.BigEndian.Uint16(b[12:]))
	if !kind.Known() {
		return Object{}, fmt.Errorf("%w: %d", ErrUnknownKind, kind)
	}
	if binary.BigEndian.Uint16(b[14:]) != 0 {
		return Object{}, ErrReserved
	}
	if uint64(binary.BigEndian.Uint32(b[16:])) != uint64(len(b)-ObjectOverhead) {
		return Object{}, fmt.Errorf("%w: payload_length disagrees with %d bytes", ErrLength, len(b))
	}
	body := b[:len(b)-4]
	if crc32c(body) != binary.BigEndian.Uint32(b[len(b)-4:]) {
		return Object{}, ErrCRC
	}
	return Object{Kind: kind, Payload: b[objectPrefixLen : len(b)-4]}, nil
}

// decodeTyped decodes an envelope and requires the given kind.
func decodeTyped(b []byte, kind Kind) ([]byte, error) {
	obj, err := DecodeObject(b)
	if err != nil {
		return nil, err
	}
	if obj.Kind != kind {
		return nil, fmt.Errorf("%w: got kind %d, want %d", ErrKindMismatch, obj.Kind, kind)
	}
	return obj.Payload, nil
}

// ObjectRef = kind:u16 || length:u32 || sha256:bytes[32] identifies the
// complete immutable bytes of one object.
type ObjectRef struct {
	Kind   Kind
	Length uint32
	SHA256 [32]byte
}

// RefOf validates the envelope and returns the reference to its exact bytes.
func RefOf(object []byte) (ObjectRef, error) {
	obj, err := DecodeObject(object)
	if err != nil {
		return ObjectRef{}, err
	}
	return ObjectRef{Kind: obj.Kind, Length: uint32(len(object)), SHA256: sha256.Sum256(object)}, nil
}

// Validate enforces a known kind and length 24..4 MiB.
func (r ObjectRef) Validate() error {
	if !r.Kind.Known() {
		return fmt.Errorf("%w: ref kind %d", ErrUnknownKind, r.Kind)
	}
	if r.Length < ObjectOverhead || r.Length > ObjectMaxLength {
		return fmt.Errorf("%w: ref length %d", ErrLength, r.Length)
	}
	return nil
}

// Expect validates r and requires the typed kind of a schema field such as
// ObjectRef(2).
func (r ObjectRef) Expect(kind Kind) error {
	if err := r.Validate(); err != nil {
		return err
	}
	if r.Kind != kind {
		return fmt.Errorf("%w: ref kind %d, want %d", ErrKindMismatch, r.Kind, kind)
	}
	return nil
}

// Matches validates object and requires that r names exactly its bytes.
func (r ObjectRef) Matches(object []byte) error {
	got, err := RefOf(object)
	if err != nil {
		return err
	}
	if got != r {
		return ErrRefMismatch
	}
	return nil
}

// Encode returns the 38-byte encoding.
func (r ObjectRef) Encode() []byte {
	w := &writer{b: make([]byte, 0, ObjectRefLength)}
	w.u16(uint16(r.Kind))
	w.u32(r.Length)
	w.raw(r.SHA256[:])
	return w.b
}

// DecodeObjectRef decodes and validates exactly one ObjectRef.
func DecodeObjectRef(b []byte) (ObjectRef, error) {
	r := &reader{b: b}
	ref := r.objectRef()
	if err := r.finish(); err != nil {
		return ObjectRef{}, err
	}
	return ref, ref.Validate()
}

// CheckObjectRefSet validates each ref and enforces the default ObjectRef
// set order: sorted uniquely by (kind, sha256). The same key with a
// different length is corruption.
func CheckObjectRefSet(refs []ObjectRef) error {
	if len(refs) > MaxArray {
		return fmt.Errorf("%w: %d refs", ErrBound, len(refs))
	}
	keys, full := make([][]byte, len(refs)), make([][]byte, len(refs))
	for i, r := range refs {
		if err := r.Validate(); err != nil {
			return err
		}
		full[i] = r.Encode()
		keys[i] = append(append([]byte(nil), full[i][:2]...), r.SHA256[:]...)
	}
	return checkSet(keys, full)
}
