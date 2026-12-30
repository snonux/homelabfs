package participant

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"

	"git.buetow.org/homelabfs/internal/journal/record"
)

const (
	headerBytes    = 24
	maxRecordBytes = record.MaxStepAnswer // so that every stored answer can be sent
)

var (
	// ErrCorrupt: bytes that no encoder here writes.
	ErrCorrupt = errors.New("participant: corrupt record")
	// ErrNewer: an undamaged record, or the directory, of a newer build. It is not damage: that
	// build reads it, and nobody may remove it.
	ErrNewer = errors.New("participant: record of a newer format")
)

// mostBytes is the bound of one record.
func mostBytes(magic string) int {
	if magic == askMagic || magic == floorMagic {
		return maxAskBytes
	}
	return maxRecordBytes
}

func corrupt(what string) error { return fmt.Errorf("%w: %s", ErrCorrupt, what) }

var castagnoli = crc32.MakeTable(crc32.Castagnoli)

// newestMinor is the version 1.x that this build reads of a kind of record.
func newestMinor(magic string) uint16 {
	if magic == askMagic {
		return askMinorAgain
	}
	return 0
}

// seal frames a body as version 1.0.
func seal(magic string, body []byte) ([]byte, error) { return sealAs(magic, 0, body) }

// sealAs frames a body: magic, version 1.minor, reserved, total and body length,
// the body and a CRC32C over everything before it.
func sealAs(magic string, minor uint16, body []byte) ([]byte, error) {
	total := headerBytes + len(body) + 4
	if total > mostBytes(magic) {
		return nil, corrupt(fmt.Sprintf("record of %d bytes", total))
	}
	b := append(make([]byte, 0, total), magic...)
	b = binary.BigEndian.AppendUint16(binary.BigEndian.AppendUint16(b, 1), minor)
	b = append(b, 0, 0, 0, 0)
	b = binary.BigEndian.AppendUint32(b, uint32(total))
	b = binary.BigEndian.AppendUint32(b, uint32(len(body)))
	b = append(b, body...)
	return binary.BigEndian.AppendUint32(b, crc32.Checksum(b, castagnoli)), nil
}

// unseal checks the frame and returns a reader of the body. Every version
// keeps magic, version and the CRC32C at the end, so that damage to the
// version is not taken for a newer one.
func unseal(magic string, b []byte) (*reader, error) {
	be := binary.BigEndian
	whole := func() bool { return crc32.Checksum(b[:len(b)-4], castagnoli) == be.Uint32(b[len(b)-4:]) }
	switch {
	case len(b) < headerBytes+4 || len(b) > mostBytes(magic) || string(b[:8]) != magic:
		return nil, corrupt("frame")
	case be.Uint32(b[8:]) > 1<<16+uint32(newestMinor(magic)) && whole(): // major and minor
		return nil, fmt.Errorf("%w: version %d.%d", ErrNewer, be.Uint16(b[8:]), be.Uint16(b[10:]))
	case be.Uint16(b[8:]) != 1 || be.Uint16(b[10:]) > newestMinor(magic) || !bytes.Equal(b[12:16], make([]byte, 4)):
		return nil, corrupt("version")
	case uint64(be.Uint32(b[16:])) != uint64(len(b)) || uint64(be.Uint32(b[20:]))+headerBytes+4 != uint64(len(b)):
		return nil, corrupt("length")
	case !whole():
		return nil, corrupt("CRC32C")
	}
	return &reader{b: b[headerBytes : len(b)-4]}, nil
}

func appendLaunch(b []byte, l record.Launch) []byte {
	return append(append(b, l.Node[:]...), l.Incarnation[:]...)
}

func appendBytes(b, v []byte) []byte {
	return append(binary.BigEndian.AppendUint32(b, uint32(len(v))), v...)
}

// reader takes fields off a body. The first bad one sets bad; every later one
// is then zero.
type reader struct {
	b   []byte
	bad bool
}

func (r *reader) take(n int) []byte {
	if r.bad || n > len(r.b) {
		r.bad = true
		return make([]byte, min(n, 32))
	}
	v := r.b[:n]
	r.b = r.b[n:]
	return v
}

func (r *reader) u8() uint8   { return r.take(1)[0] }
func (r *reader) u16() uint16 { return binary.BigEndian.Uint16(r.take(2)) }
func (r *reader) u32() uint32 { return binary.BigEndian.Uint32(r.take(4)) }
func (r *reader) u64() uint64 { return binary.BigEndian.Uint64(r.take(8)) }

func (r *reader) uuid() (u record.UUID) { copy(u[:], r.take(16)); return u }
func (r *reader) hash() (h record.Hash) { copy(h[:], r.take(32)); return h }
func (r *reader) launch() record.Launch {
	return record.Launch{Node: r.uuid(), Incarnation: r.uuid()}
}

// count reads the length of a list of elements that take at least size bytes
// each, so that a wrong length allocates nothing.
func (r *reader) count(size int) int {
	n := uint64(r.u32())
	if r.bad || n*uint64(size) > uint64(len(r.b)) {
		r.bad = true
		return 0
	}
	return int(n)
}

// bytes reads a byte string; an empty one is nil.
func (r *reader) bytes() []byte { return append([]byte(nil), r.take(r.count(1))...) }

func (r *reader) ref() record.NormalRef {
	ref, err := record.DecodeNormalRef(r.take(record.NormalRefSize))
	r.bad = r.bad || err != nil
	return ref
}

// decode is the shared strict decode: v is read from a whole body, and encodes
// again to exactly these bytes.
func decode[T any](magic string, b []byte, read func(*reader) T, encode func(T) ([]byte, error)) (T, error) {
	var zero T
	r, err := unseal(magic, b)
	if err != nil {
		return zero, err
	}
	v := read(r)
	if r.bad || len(r.b) != 0 {
		return zero, corrupt("body")
	}
	again, err := encode(v)
	if err != nil {
		return zero, err
	}
	if !bytes.Equal(again, b) {
		return zero, corrupt("not canonical")
	}
	return v, nil
}
