package emergency

import (
	"encoding/binary"
	"fmt"
)

// Pointer constants: `ASCII HFS2PTR then NUL || target:ObjectRef || crc32c`,
// CRC over the magic and ref, 50 bytes total (Emergency-format.md l.875-881).
const (
	PointerMagic  = "HFS2PTR\x00"
	PointerLength = len(PointerMagic) + ObjectRefLength + 4
)

// pointerTarget lists the kinds a pointer may name: kind 19 (checkpoint
// CURRENT), kind 4 (host control pointer) and kind 21 (external frontier
// pointer, l.671).
func pointerTarget(k Kind) bool {
	return k == KindPublication || k == KindControl || k == KindRegistryFrontier
}

// EncodePointer returns the 50-byte pointer to target.
func EncodePointer(target ObjectRef) ([]byte, error) {
	if err := target.Validate(); err != nil {
		return nil, err
	}
	if !pointerTarget(target.Kind) {
		return nil, fmt.Errorf("%w: pointer target kind %d", ErrKindMismatch, target.Kind)
	}
	b := append([]byte(PointerMagic), target.Encode()...)
	return binary.BigEndian.AppendUint32(b, crc32c(b)), nil
}

// DecodePointer decodes exactly one pointer and requires the target kind
// the caller reads it as. A pointer is a crash-consistent name only: the
// target is resolved and fully validated, and the frontier compared,
// before it counts.
func DecodePointer(b []byte, want Kind) (ObjectRef, error) {
	if !pointerTarget(want) {
		return ObjectRef{}, fmt.Errorf("%w: pointer target kind %d", ErrKindMismatch, want)
	}
	if len(b) != PointerLength {
		return ObjectRef{}, fmt.Errorf("%w: pointer of %d bytes", ErrLength, len(b))
	}
	if string(b[:len(PointerMagic)]) != PointerMagic {
		return ObjectRef{}, ErrMagic
	}
	if crc32c(b[:PointerLength-4]) != binary.BigEndian.Uint32(b[PointerLength-4:]) {
		return ObjectRef{}, ErrCRC
	}
	ref, err := DecodeObjectRef(b[len(PointerMagic) : PointerLength-4])
	if err != nil {
		return ObjectRef{}, err
	}
	return ref, ref.Expect(want)
}
