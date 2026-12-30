package codec

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"hash/crc32"
)

const envelopePrefix = 36

var (
	magic    = []byte("HFSFNC1\x00")
	castagno = crc32.MakeTable(crc32.Castagnoli)
)

// majorFor maps a kind and form to its single accepted major version.
func majorFor(kind, form uint8) uint16 {
	if kind == KindAllowlist || kind == KindRecordedStop {
		return 1
	}
	return uint16(form)
}

// knownTuple reports whether (kind, major, minor, form) is pinned.
func knownTuple(kind uint8, major, minor uint16, form uint8) bool {
	switch kind {
	case KindRequest, KindAttestation:
		return minor == 0 && (form == Form1 || form == Form2) && major == uint16(form)
	case KindAllowlist:
		return major == 1 && minor == 0 && form == 0
	case KindRecordedStop:
		return major == 1 && minor == 0 && (form == recordedForm || form == hostBootForm)
	}
	return false
}

func appendEnvelope(b []byte, kind, form uint8, payload []byte) []byte {
	w := &writer{b: b}
	start := len(b)
	w.raw(magic)
	w.u16(majorFor(kind, form))
	w.u16(0)
	w.u8(kind)
	w.u8(form)
	w.u16(0)
	w.uuid(Mechanism)
	w.blob(payload)
	w.u32(crc32.Checksum(w.b[start:], castagno))
	return w.b
}

// parseEnvelope checks one envelope at the start of data and returns its
// payload and total length. Trailing bytes are the caller's to judge.
func parseEnvelope(data []byte, kind, form uint8) ([]byte, int, error) {
	if len(data) < envelopePrefix+4 {
		return nil, 0, fmt.Errorf("%w: short envelope", ErrMalformed)
	}
	total := uint64(envelopePrefix) + uint64(binary.BigEndian.Uint32(data[32:36])) + 4
	if total > uint64(len(data)) || total > MaxArtifact {
		return nil, 0, fmt.Errorf("%w: payload length", ErrMalformed)
	}
	n := int(total)
	if binary.BigEndian.Uint32(data[n-4:n]) != crc32.Checksum(data[:n-4], castagno) {
		return nil, 0, fmt.Errorf("%w: crc32c", ErrMalformed)
	}
	if err := checkHeader(data, kind, form); err != nil {
		return nil, 0, err
	}
	return data[envelopePrefix : n-4], n, nil
}

func checkHeader(data []byte, kind, form uint8) error {
	if !bytes.Equal(data[:8], magic) || binary.BigEndian.Uint16(data[14:16]) != 0 {
		return fmt.Errorf("%w: magic or reserved", ErrMalformed)
	}
	major, minor := binary.BigEndian.Uint16(data[8:10]), binary.BigEndian.Uint16(data[10:12])
	gotKind, gotForm := data[12], data[13]
	if !knownTuple(gotKind, major, minor, gotForm) || gotKind != kind {
		return fmt.Errorf("%w: kind %d version %d.%d form %d", ErrUnknownVersion, gotKind, major, minor, gotForm)
	}
	if gotForm != form {
		return fmt.Errorf("%w: form %d, reader pinned to %d", ErrWrongForm, gotForm, form)
	}
	if !bytes.Equal(data[16:32], Mechanism[:]) {
		return fmt.Errorf("%w: %x", ErrUnknownMechanism, data[16:32])
	}
	return nil
}

// checkForm refuses a form no reader knows.
func checkForm(form uint8) error {
	if form != Form1 && form != Form2 {
		return fmt.Errorf("%w: form %d", ErrUnknownVersion, form)
	}
	return nil
}
