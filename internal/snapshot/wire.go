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
func (e *enc) ref(r record.NormalRef, kinds []uint16) {
	b, err := encodeRef(r, kinds)
	e.fail(err)
	e.raw(b)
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
func (d *dec) u64() uint64 { return binary.BigEndian.Uint64(d.take(8)) }
func (d *dec) hash() (h record.Hash) {
	copy(h[:], d.take(32))
	return h
}
func (d *dec) uuid() (u record.UUID) {
	copy(u[:], d.take(16))
	return u
}
func (d *dec) ref(kinds []uint16) record.NormalRef {
	r, err := decodeRef(d.take(refSize), kinds)
	d.fail(err)
	return r
}

func (d *dec) end() error {
	if d.err == nil && d.off != len(d.b) {
		return bad("trailing payload bytes")
	}
	return d.err
}

// encodeRef encodes r as the HFSNREC union does; with kinds set, r must name
// one of them.
func encodeRef(r record.NormalRef, kinds []uint16) ([]byte, error) {
	if kinds != nil && !slices.Contains(kinds, r.Kind) {
		return nil, bad("ref kind %d, want one of %v", r.Kind, kinds)
	}
	return record.EncodeNormalRef(r)
}

func decodeRef(b []byte, kinds []uint16) (record.NormalRef, error) {
	r, err := record.DecodeNormalRef(b)
	if err == nil && kinds != nil && !slices.Contains(kinds, r.Kind) {
		return record.NormalRef{}, bad("ref kind %d, want one of %v", r.Kind, kinds)
	}
	return r, err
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
