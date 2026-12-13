package codec

import (
	"bytes"
	"encoding/binary"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// writer appends big-endian fields in wire order.
type writer struct{ b []byte }

func (w *writer) u8(v uint8)         { w.b = append(w.b, v) }
func (w *writer) u16(v uint16)       { w.b = binary.BigEndian.AppendUint16(w.b, v) }
func (w *writer) u32(v uint32)       { w.b = binary.BigEndian.AppendUint32(w.b, v) }
func (w *writer) u64(v uint64)       { w.b = binary.BigEndian.AppendUint64(w.b, v) }
func (w *writer) raw(v []byte)       { w.b = append(w.b, v...) }
func (w *writer) uuid(v record.UUID) { w.raw(v[:]) }
func (w *writer) hash(v record.Hash) { w.raw(v[:]) }
func (w *writer) count(n int)        { w.u32(uint32(n)) }
func (w *writer) blob(v []byte)      { w.count(len(v)); w.raw(v) }
func (w *writer) time(t record.Time) { w.u64(uint64(t.Seconds)); w.u32(t.Nanoseconds) }
func (w *writer) uuids(v []record.UUID) {
	w.count(len(v))
	for _, u := range v {
		w.uuid(u)
	}
}

// reader consumes fields; the first failure sticks and later reads return
// zero values.
type reader struct {
	b   []byte
	bad bool
}

func (r *reader) take(n int) []byte {
	if r.bad || n < 0 || n > len(r.b) {
		r.bad = true
		return make([]byte, max(n, 0))
	}
	v := r.b[:n:n]
	r.b = r.b[n:]
	return v
}

func (r *reader) u8() uint8   { return r.take(1)[0] }
func (r *reader) u16() uint16 { return binary.BigEndian.Uint16(r.take(2)) }
func (r *reader) u32() uint32 { return binary.BigEndian.Uint32(r.take(4)) }
func (r *reader) u64() uint64 { return binary.BigEndian.Uint64(r.take(8)) }

func (r *reader) uuid() (u record.UUID) { copy(u[:], r.take(16)); return u }
func (r *reader) hash() (h record.Hash) { copy(h[:], r.take(32)); return h }

func (r *reader) time() record.Time {
	return record.Time{Seconds: int64(r.u64()), Nanoseconds: r.u32()}
}

// count reads an array count bounded by limit and by the remaining bytes at
// minElem bytes per element, before any allocation.
func (r *reader) count(limit, minElem int) int {
	u := uint64(r.u32())
	n := int(min(u, uint64(limit)+1))
	if r.bad || n > limit || n*minElem > len(r.b) {
		r.bad = true
		return 0
	}
	return n
}

func (r *reader) blob(limit int) []byte {
	n := r.count(limit, 1)
	if r.bad {
		return nil
	}
	return bytes.Clone(r.take(n))
}

func (r *reader) uuids(limit int) []record.UUID {
	n := r.count(limit, 16)
	if n == 0 {
		return nil
	}
	v := make([]record.UUID, n)
	for i := range v {
		v[i] = r.uuid()
	}
	return v
}

// done reports whether every byte was consumed without a failure.
func (r *reader) done() bool { return !r.bad && len(r.b) == 0 }
