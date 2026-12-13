package emergency

import (
	"encoding/binary"
	"fmt"
)

// The EM02 envelope codec (object.go) is 2.0 only. Control objects exist in
// 2.0 and 2.1 (D1: same envelope, minor 1), so they use these minor-scoped
// wrappers. Minor 0 delegates to the EM02 codec unchanged. ObjectRef
// helpers (RefOf, Matches) still decode 2.0 envelopes only.

func objectPrefix(kind Kind, minor uint16, payloadLen int) []byte {
	w := &writer{b: make([]byte, 0, ObjectOverhead+payloadLen)}
	w.raw([]byte(ObjectMagic))
	w.u16(ObjectMajor)
	w.u16(minor)
	w.u16(uint16(kind))
	w.u16(0)
	w.u32(uint32(payloadLen))
	return w.b
}

// encodeObjectMinor wraps payload in the HFS2OBJ envelope of the minor.
func encodeObjectMinor(kind Kind, minor uint16, payload []byte) ([]byte, error) {
	if err := checkMinor(minor); err != nil {
		return nil, err
	}
	if minor == Minor20 {
		return EncodeObject(kind, payload)
	}
	if len(payload) > ObjectMaxLength-ObjectOverhead {
		return nil, fmt.Errorf("%w: payload %d bytes", ErrLength, len(payload))
	}
	b := append(objectPrefix(kind, minor, len(payload)), payload...)
	return binary.BigEndian.AppendUint32(b, crc32c(b)), nil
}

// decodeObjectMinor decodes a complete envelope of exactly the minor and
// kind and returns its payload. Minor 1 applies the same checks as
// DecodeObject: length, magic, version, kind, reserved, length and CRC.
func decodeObjectMinor(b []byte, kind Kind, minor uint16) ([]byte, error) {
	if err := checkMinor(minor); err != nil {
		return nil, err
	}
	if minor == Minor20 {
		return decodeTyped(b, kind)
	}
	if len(b) < ObjectOverhead || len(b) > ObjectMaxLength {
		return nil, fmt.Errorf("%w: %d bytes", ErrLength, len(b))
	}
	if string(b[:8]) != ObjectMagic {
		return nil, ErrMagic
	}
	if major, got := binary.BigEndian.Uint16(b[8:]), binary.BigEndian.Uint16(b[10:]); major != ObjectMajor || got != minor {
		return nil, fmt.Errorf("%w: object %d.%d", ErrVersion, major, got)
	}
	if k := Kind(binary.BigEndian.Uint16(b[12:])); !k.Known() {
		return nil, fmt.Errorf("%w: %d", ErrUnknownKind, k)
	} else if k != kind {
		return nil, fmt.Errorf("%w: got kind %d, want %d", ErrKindMismatch, k, kind)
	}
	if binary.BigEndian.Uint16(b[14:]) != 0 {
		return nil, ErrReserved
	}
	if uint64(binary.BigEndian.Uint32(b[16:])) != uint64(len(b)-ObjectOverhead) {
		return nil, fmt.Errorf("%w: payload_length disagrees with %d bytes", ErrLength, len(b))
	}
	if crc32c(b[:len(b)-4]) != binary.BigEndian.Uint32(b[len(b)-4:]) {
		return nil, ErrCRC
	}
	return b[objectPrefixLen : len(b)-4], nil
}

// encodeTypedObject encodes v with enc and wraps it for the minor.
func encodeTypedObject[T any](kind Kind, v T, minor uint16, enc func(T, uint16) ([]byte, error)) ([]byte, error) {
	payload, err := enc(v, minor)
	if err != nil {
		return nil, err
	}
	return encodeObjectMinor(kind, minor, payload)
}

// decodeTypedObject unwraps an object of the minor and decodes it with dec.
func decodeTypedObject[T any](b []byte, kind Kind, minor uint16, dec func([]byte, uint16) (T, error)) (T, error) {
	payload, err := decodeObjectMinor(b, kind, minor)
	if err != nil {
		var zero T
		return zero, err
	}
	return dec(payload, minor)
}

// finishDecode returns the sticky reader error, unconsumed input or the
// value's own validation.
func finishDecode[T any](r *reader, v T, validate func(T, uint16) error, minor uint16) (T, error) {
	var zero T
	if err := r.finish(); err != nil {
		return zero, err
	}
	if err := validate(v, minor); err != nil {
		return zero, err
	}
	return v, nil
}
