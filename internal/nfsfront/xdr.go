package nfsfront

import (
	"encoding/binary"
	"errors"
)

// errGarbage reports arguments that do not decode (RPC GARBAGE_ARGS).
var errGarbage = errors.New("nfsfront: undecodable XDR arguments")

// decoder reads big-endian XDR (RFC 4506) from one owned call body. Every
// read is bounded by the body; a short body fails instead of panicking.
type decoder struct {
	b   []byte
	err error
}

func (d *decoder) take(n int) []byte {
	if d.err != nil || n < 0 || n > len(d.b) {
		d.err = errGarbage
		return nil
	}
	v := d.b[:n]
	d.b = d.b[n:]
	return v
}

func (d *decoder) uint32() uint32 {
	v := d.take(4)
	if v == nil {
		return 0
	}
	return binary.BigEndian.Uint32(v)
}

func (d *decoder) uint64() uint64 {
	v := d.take(8)
	if v == nil {
		return 0
	}
	return binary.BigEndian.Uint64(v)
}

func (d *decoder) bool() bool {
	switch d.uint32() {
	case 0:
		return false
	case 1:
		return true
	default:
		d.err = errGarbage
		return false
	}
}

// opaque reads variable-length opaque data of at most limit bytes and skips
// its padding. The result aliases the call body, which the caller owns.
func (d *decoder) opaque(limit int) []byte {
	n := d.uint32()
	if d.err != nil {
		return nil
	}
	if n > uint32(limit) {
		d.err = errGarbage
		return nil
	}
	v := d.take(int(n))
	d.take(pad(int(n)))
	return v
}

func (d *decoder) fixed(n int) []byte {
	v := d.take(n)
	d.take(pad(n))
	return v
}

func pad(n int) int { return (4 - n%4) % 4 }

// encoder appends big-endian XDR to an owned reply buffer.
type encoder struct{ b []byte }

func (e *encoder) uint32(v uint32) { e.b = binary.BigEndian.AppendUint32(e.b, v) }
func (e *encoder) uint64(v uint64) { e.b = binary.BigEndian.AppendUint64(e.b, v) }
func (e *encoder) bool(v bool) {
	if v {
		e.uint32(1)
	} else {
		e.uint32(0)
	}
}
func (e *encoder) opaque(v []byte) {
	e.uint32(uint32(len(v)))
	e.fixed(v)
}
func (e *encoder) fixed(v []byte) {
	e.b = append(e.b, v...)
	e.b = append(e.b, make([]byte, pad(len(v)))...)
}
