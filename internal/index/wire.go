package index

import (
	"encoding/binary"
	"fmt"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// enc appends big-endian fields (design 4.1: integers are big-endian).
type enc struct{ b []byte }

func (e *enc) u8(v uint8)          { e.b = append(e.b, v) }
func (e *enc) u16(v uint16)        { e.b = binary.BigEndian.AppendUint16(e.b, v) }
func (e *enc) u32(v uint32)        { e.b = binary.BigEndian.AppendUint32(e.b, v) }
func (e *enc) u64(v uint64)        { e.b = binary.BigEndian.AppendUint64(e.b, v) }
func (e *enc) i64(v int64)         { e.u64(uint64(v)) }
func (e *enc) raw(v []byte)        { e.b = append(e.b, v...) }
func (e *enc) uuid(v fsapi.UUID)   { e.raw(v[:]) }
func (e *enc) hash(v [32]byte)     { e.raw(v[:]) }
func (e *enc) flag(v bool)         { e.u8(boolByte(v)) }
func (e *enc) bytes(v []byte)      { e.u32(uint32(len(v))); e.raw(v) }
func (e *enc) id(v fsapi.ObjectID) { e.uuid(v.Home); e.uuid(v.Allocation) }
func (e *enc) ts(v fsapi.Timestamp) {
	e.i64(v.Seconds)
	e.u32(v.Nanoseconds)
}

func (e *enc) position(p fsapi.Position) {
	e.uuid(p.Volume)
	e.uuid(p.Generation)
	e.uuid(p.Configuration)
	e.u64(p.Epoch)
	e.u64(p.Sequence)
}

func boolByte(v bool) uint8 {
	if v {
		return 1
	}
	return 0
}

// dec reads what enc wrote. The first failure sticks: every later read
// returns zero, and done reports ErrCorrupt. A short value, a flag that is
// not 0 or 1, a length past the end and trailing bytes are all refused, so
// a value decodes only from its one canonical encoding.
type dec struct {
	b   []byte
	err error
}

func (d *dec) fail(format string, args ...any) {
	if d.err == nil {
		d.err = fmt.Errorf("%w: "+format, append([]any{ErrCorrupt}, args...)...)
	}
}

func (d *dec) take(n int) []byte {
	if d.err != nil {
		return make([]byte, n)
	}
	if n < 0 || n > len(d.b) {
		d.fail("value short: need %d bytes, have %d", n, len(d.b))
		return make([]byte, max(n, 0))
	}
	v := d.b[:n:n]
	d.b = d.b[n:]
	return v
}

func (d *dec) u8() uint8   { return d.take(1)[0] }
func (d *dec) u16() uint16 { return binary.BigEndian.Uint16(d.take(2)) }
func (d *dec) u32() uint32 { return binary.BigEndian.Uint32(d.take(4)) }
func (d *dec) u64() uint64 { return binary.BigEndian.Uint64(d.take(8)) }
func (d *dec) i64() int64  { return int64(d.u64()) }

func (d *dec) uuid() (v fsapi.UUID) {
	copy(v[:], d.take(16))
	return v
}

func (d *dec) hash() (v [32]byte) {
	copy(v[:], d.take(32))
	return v
}

func (d *dec) flag() bool {
	switch v := d.u8(); v {
	case 0, 1:
		return v == 1
	default:
		d.fail("flag %d", v)
		return false
	}
}

// bytes reads a length-prefixed field; the length is checked against what
// is left before anything is allocated.
func (d *dec) bytes() []byte {
	n := d.u32()
	if d.err == nil && uint64(n) > uint64(len(d.b)) {
		d.fail("length %d past the end", n)
		return nil
	}
	return append([]byte(nil), d.take(int(n))...)
}

func (d *dec) id() fsapi.ObjectID { return fsapi.ObjectID{Home: d.uuid(), Allocation: d.uuid()} }

func (d *dec) ts() fsapi.Timestamp { return fsapi.Timestamp{Seconds: d.i64(), Nanoseconds: d.u32()} }

func (d *dec) position() fsapi.Position {
	return fsapi.Position{Volume: d.uuid(), Generation: d.uuid(), Configuration: d.uuid(), Epoch: d.u64(), Sequence: d.u64()}
}

// count reads a record count and refuses one that cannot fit in what is
// left at minSize bytes per record, so a damaged count allocates nothing.
func (d *dec) count(minSize int) int {
	n := d.u32()
	if d.err == nil && uint64(n)*uint64(minSize) > uint64(len(d.b)) {
		d.fail("count %d past the end", n)
		return 0
	}
	return int(n)
}

// done returns the first failure, or ErrCorrupt for trailing bytes.
func (d *dec) done() error {
	if d.err == nil && len(d.b) != 0 {
		d.fail("%d trailing bytes", len(d.b))
	}
	return d.err
}
