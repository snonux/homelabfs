package snapshot

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// refSize is the encoded NormalRef size, cutSize the encoded NormalCut size.
const (
	refSize = record.NormalRefSize
	cutSize = 16 + 32 + 32 + 8 + refSize
)

var errShort = errors.New("snapshot: truncated field")

func bad(format string, args ...any) error {
	return fmt.Errorf("snapshot: "+format, args...)
}

// enc appends HFSNREC-encoded fields; the first error sticks.
type enc struct {
	b   []byte
	err error
}

func (e *enc) fail(err error) {
	if e.err == nil {
		e.err = err
	}
}
func (e *enc) u8(v uint8)   { e.b = append(e.b, v) }
func (e *enc) u16(v uint16) { e.b = binary.BigEndian.AppendUint16(e.b, v) }
func (e *enc) u32(v uint32) { e.b = binary.BigEndian.AppendUint32(e.b, v) }
func (e *enc) u64(v uint64) { e.b = binary.BigEndian.AppendUint64(e.b, v) }
func (e *enc) raw(b []byte) { e.b = append(e.b, b...) }
func (e *enc) hash(h record.Hash) {
	e.raw(h[:])
}
func (e *enc) uuid(u record.UUID) {
	if u == (record.UUID{}) {
		e.fail(bad("zero UUID"))
	}
	e.raw(u[:])
}
func (e *enc) present(ok bool) {
	if ok {
		e.u8(1)
	} else {
		e.u8(0)
	}
}
func (e *enc) str(s string, check func(string) error) {
	if err := check(s); err != nil {
		e.fail(err)
	}
	e.u32(uint32(len(s)))
	e.raw([]byte(s))
}
func (e *enc) ref(r record.NormalRef, kinds []uint16) {
	b, err := encodeRef(r, kinds)
	e.fail(err)
	e.raw(b)
}
func (e *enc) count(n, max int) {
	if n > max {
		e.fail(bad("array count %d above %d", n, max))
	}
	e.u32(uint32(n))
}

// dec reads HFSNREC-encoded fields; the first error sticks.
type dec struct {
	b   []byte
	off int
	err error
}

func (d *dec) fail(err error) {
	if d.err == nil {
		d.err = err
	}
}
func (d *dec) take(n int) []byte {
	if d.err != nil {
		return make([]byte, n)
	}
	if n < 0 || n > len(d.b)-d.off {
		d.fail(errShort)
		return make([]byte, max(n, 0))
	}
	out := d.b[d.off : d.off+n]
	d.off += n
	return out
}
func (d *dec) u8() uint8   { return d.take(1)[0] }
func (d *dec) u16() uint16 { return binary.BigEndian.Uint16(d.take(2)) }
func (d *dec) u32() uint32 { return binary.BigEndian.Uint32(d.take(4)) }
func (d *dec) u64() uint64 { return binary.BigEndian.Uint64(d.take(8)) }
func (d *dec) hash() (h record.Hash) {
	copy(h[:], d.take(32))
	return h
}
func (d *dec) uuid() (u record.UUID) {
	copy(u[:], d.take(16))
	return u
}
func (d *dec) present() bool {
	switch d.u8() {
	case 0:
		return false
	case 1:
		return true
	default:
		d.fail(bad("optional presence byte"))
		return false
	}
}
func (d *dec) str() string {
	n := d.u32()
	if int64(n) > int64(len(d.b)-d.off) {
		d.fail(errShort)
		return ""
	}
	return string(d.take(int(n)))
}
func (d *dec) ref(kinds []uint16) record.NormalRef {
	r, err := decodeRef(d.take(refSize), kinds)
	d.fail(err)
	return r
}

// count reads an array count bounded by max and by the remaining bytes.
func (d *dec) count(max, minSize int) int {
	n := d.u32()
	if n > uint32(max) || int64(n)*int64(minSize) > int64(len(d.b)-d.off) {
		d.fail(bad("array count"))
		return 0
	}
	return int(n)
}
func (d *dec) end() error {
	if d.err == nil && d.off != len(d.b) {
		return bad("trailing payload bytes")
	}
	return d.err
}

// encodeRef encodes r. With kinds nil the ref must name a kind the HFSNREC
// union already knows, and the bytes are record.EncodeNormalRef's; otherwise
// its kind must be one of kinds (the snapshot kinds the union does not know
// yet), with the same field rules.
func encodeRef(r record.NormalRef, kinds []uint16) ([]byte, error) {
	if kinds == nil {
		return record.EncodeNormalRef(r)
	}
	if !slices.Contains(kinds, r.Kind) {
		return nil, bad("ref kind %d, want one of %v", r.Kind, kinds)
	}
	if r.Sequence == 0 || r.Stream.Epoch == 0 || r.Creator.Node != r.Stream.Origin {
		return nil, bad("ref sequence/epoch/creator")
	}
	e := &enc{}
	s := r.Stream
	for _, u := range []record.UUID{s.Cluster, s.Volume, s.Generation, s.Configuration} {
		e.uuid(u)
	}
	e.u64(s.Epoch)
	e.uuid(s.Origin)
	e.uuid(s.Journal)
	e.u64(r.Sequence)
	e.uuid(r.Creator.Node)
	e.uuid(r.Creator.Incarnation)
	e.u16(r.Kind)
	e.hash(r.SHA256)
	return e.b, e.err
}

func decodeRef(b []byte, kinds []uint16) (record.NormalRef, error) {
	if kinds == nil {
		return record.DecodeNormalRef(b)
	}
	d := &dec{b: b}
	var r record.NormalRef
	r.Stream.Cluster, r.Stream.Volume, r.Stream.Generation, r.Stream.Configuration = d.uuid(), d.uuid(), d.uuid(), d.uuid()
	r.Stream.Epoch = d.u64()
	r.Stream.Origin, r.Stream.Journal = d.uuid(), d.uuid()
	r.Sequence = d.u64()
	r.Creator.Node, r.Creator.Incarnation = d.uuid(), d.uuid()
	r.Kind = d.u16()
	r.SHA256 = d.hash()
	if err := d.end(); err != nil {
		return record.NormalRef{}, err
	}
	// Re-encoding applies the same field rules as encoding.
	if _, err := encodeRef(r, kinds); err != nil {
		return record.NormalRef{}, err
	}
	return r, nil
}

// encodeCut encodes a NormalCut exactly as the HFSNREC union does.
func encodeCut(c record.NormalCut) ([]byte, error) {
	sel := c.Selected
	if sel.Slot.Serial == 0 || sel.Certificate.Kind != record.NormalSelectionKind || sel.Certificate.Creator != sel.Slot.Sequencer {
		return nil, bad("cut slot/certificate")
	}
	e := &enc{}
	e.uuid(c.Volume)
	e.hash(sel.Slot.Authority)
	e.uuid(sel.Slot.Sequencer.Node)
	e.uuid(sel.Slot.Sequencer.Incarnation)
	e.u64(sel.Slot.Serial)
	e.ref(sel.Certificate, nil)
	return e.b, e.err
}

func decodeCut(b []byte) (record.NormalCut, error) {
	d := &dec{b: b}
	var c record.NormalCut
	c.Volume = d.uuid()
	c.Selected.Slot.Authority = d.hash()
	c.Selected.Slot.Sequencer.Node, c.Selected.Slot.Sequencer.Incarnation = d.uuid(), d.uuid()
	c.Selected.Slot.Serial = d.u64()
	c.Selected.Certificate = d.ref(nil)
	if err := d.end(); err != nil {
		return record.NormalCut{}, err
	}
	if _, err := encodeCut(c); err != nil {
		return record.NormalCut{}, err
	}
	return c, nil
}

func encodeStream(e *enc, s record.OriginStream) {
	if s.Epoch == 0 {
		e.fail(bad("stream epoch 0"))
	}
	for _, u := range []record.UUID{s.Cluster, s.Volume, s.Generation, s.Configuration} {
		e.uuid(u)
	}
	e.u64(s.Epoch)
	e.uuid(s.Origin)
	e.uuid(s.Journal)
}

func decodeStream(d *dec) record.OriginStream {
	var s record.OriginStream
	s.Cluster, s.Volume, s.Generation, s.Configuration = d.uuid(), d.uuid(), d.uuid(), d.uuid()
	s.Epoch = d.u64()
	s.Origin, s.Journal = d.uuid(), d.uuid()
	return s
}

// sortedUnique fails unless keys are strictly ascending (the wire sort rule).
func sortedUnique(what string, keys [][]byte) error {
	for i := 1; i < len(keys); i++ {
		if bytes.Compare(keys[i-1], keys[i]) >= 0 {
			return bad("%s: duplicate or unsorted set key", what)
		}
	}
	return nil
}

func streamKey(s record.OriginStream) []byte {
	e := &enc{}
	encodeStream(e, s)
	return e.b
}

func refKey(r record.NormalRef) []byte {
	return append(streamKey(r.Stream), binary.BigEndian.AppendUint64(nil, r.Sequence)...)
}

// SortFloors orders floors by the wire sort key (the encoded stream).
func SortFloors(fs []Floor) {
	slices.SortFunc(fs, func(a, b Floor) int { return bytes.Compare(streamKey(a.Stream), streamKey(b.Stream)) })
}

// SortCuts orders cuts by the wire sort key (the volume).
func SortCuts(cs []record.NormalCut) {
	slices.SortFunc(cs, func(a, b record.NormalCut) int { return bytes.Compare(a.Volume[:], b.Volume[:]) })
}

// SortRefs orders refs by the wire sort key (stream, then sequence).
func SortRefs(rs []record.NormalRef) {
	slices.SortFunc(rs, func(a, b record.NormalRef) int { return bytes.Compare(refKey(a), refKey(b)) })
}
