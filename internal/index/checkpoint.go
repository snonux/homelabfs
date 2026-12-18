package index

import (
	"encoding/binary"
	"fmt"
	"hash/crc32"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// The checkpoint record, version 1 (design 4.1), stored in Meta under
// StateKey. At storage step S4 it is written by the committer and reread
// (C5) but trusted for nothing: the index is still rebuilt at every start.
//
// Layout, big-endian: version u16 = 1; epoch u64; the marks through, then
// applied (a frame reference), floor and next_floor; the totals; clean;
// the four set digests; the last completed background pass; CRC32C
// (Castagnoli) over every byte before it. A mark or the applied reference
// is one presence byte (0 or 1) and, when present, its fields; a present
// one with stream kind 0 is refused, so "none" has one encoding.

// StateKey is the key of the checkpoint record in Meta.
var StateKey = []byte("state")

// CheckpointVersion is the only record version this code reads.
const CheckpointVersion = 1

// Wide is an exact 128-bit byte total (as storage.Bytes).
type Wide struct{ Hi, Lo uint64 }

// Mark is a journal frame with the history digest, selected-prefix digest
// and slot count at it. The zero Mark is none.
type Mark struct {
	Frame           FrameRef
	History, Prefix [32]byte
	Slots           uint64
}

// Totals are the counts of the checkpoint record: live objects, retired
// allocations, live and removed names, all and active pins, receipts,
// orphans, logical bytes and orphan bytes.
type Totals struct {
	Objects, Retired, Names, Removed, Pins, ActivePins, Receipts, Orphans uint64
	LogicalBytes, OrphanBytes                                             Wide
}

// Checkpoint is the record. Clean is set only by the checkpoint Close writes.
type Checkpoint struct {
	Epoch                     uint64
	Through, Floor, NextFloor Mark
	Applied                   FrameRef
	Totals                    Totals
	Clean                     bool
	Digests                   Digests
	LastPass                  fsapi.Timestamp
}

func zeroFrame(f FrameRef) bool {
	return f.Reporter == nil && f.ReporterIncarnation == nil && f == (FrameRef{})
}

func zeroMark(m Mark) bool {
	return zeroFrame(m.Frame) && m.History == [32]byte{} && m.Prefix == [32]byte{} && m.Slots == 0
}

func (e *enc) mark(m Mark) {
	e.flag(!zeroMark(m))
	if !zeroMark(m) {
		e.frameRef(m.Frame)
		e.hash(m.History)
		e.hash(m.Prefix)
		e.u64(m.Slots)
	}
}

func (d *dec) mark() Mark {
	if !d.flag() {
		return Mark{}
	}
	m := Mark{Frame: d.frameRef(), History: d.hash(), Prefix: d.hash(), Slots: d.u64()}
	if m.Frame.StreamKind == 0 {
		d.fail("present mark without a frame")
	}
	return m
}

func (e *enc) optFrame(f FrameRef) {
	e.flag(!zeroFrame(f))
	if !zeroFrame(f) {
		e.frameRef(f)
	}
}

func (d *dec) optFrame() FrameRef {
	if !d.flag() {
		return FrameRef{}
	}
	f := d.frameRef()
	if f.StreamKind == 0 {
		d.fail("present frame reference of kind 0")
	}
	return f
}

func (e *enc) totals(t Totals) {
	for _, n := range []uint64{t.Objects, t.Retired, t.Names, t.Removed, t.Pins, t.ActivePins, t.Receipts, t.Orphans,
		t.LogicalBytes.Hi, t.LogicalBytes.Lo, t.OrphanBytes.Hi, t.OrphanBytes.Lo} {
		e.u64(n)
	}
}

func (d *dec) totals() Totals {
	return Totals{Objects: d.u64(), Retired: d.u64(), Names: d.u64(), Removed: d.u64(), Pins: d.u64(), ActivePins: d.u64(),
		Receipts: d.u64(), Orphans: d.u64(), LogicalBytes: Wide{d.u64(), d.u64()}, OrphanBytes: Wide{d.u64(), d.u64()}}
}

// checkEncodable refuses a mark or applied reference that is not zero but
// has no frame (stream kind 0): DecodeCheckpoint could not read it back.
func checkEncodable(c Checkpoint) error {
	for name, m := range map[string]Mark{"through": c.Through, "floor": c.Floor, "next_floor": c.NextFloor} {
		if !zeroMark(m) && m.Frame.StreamKind == 0 {
			return fmt.Errorf("%w: checkpoint %s mark without a frame", ErrInvalid, name)
		}
	}
	if !zeroFrame(c.Applied) && c.Applied.StreamKind == 0 {
		return fmt.Errorf("%w: checkpoint applied reference of stream kind 0", ErrInvalid)
	}
	return nil
}

// EncodeCheckpoint encodes a record of version 1. It refuses (ErrInvalid)
// a record it could not decode again, and writes nothing then.
func EncodeCheckpoint(c Checkpoint) ([]byte, error) {
	if err := checkEncodable(c); err != nil {
		return nil, err
	}
	e := &enc{}
	e.u16(CheckpointVersion)
	e.u64(c.Epoch)
	e.mark(c.Through)
	e.optFrame(c.Applied)
	e.mark(c.Floor)
	e.mark(c.NextFloor)
	e.totals(c.Totals)
	e.flag(c.Clean)
	for _, g := range c.Digests {
		e.hash(g)
	}
	e.ts(c.LastPass)
	e.u32(crc32.Checksum(e.b, castagnoli))
	return e.b, nil
}

// DecodeCheckpoint checks the CRC, then the version (ErrVersion for any but
// 1), then decodes; any structural fault is ErrCorrupt.
func DecodeCheckpoint(v []byte) (Checkpoint, error) {
	if len(v) < 2+4 {
		return Checkpoint{}, fmt.Errorf("%w: checkpoint record of %d bytes", ErrCorrupt, len(v))
	}
	body := v[:len(v)-4]
	if binary.BigEndian.Uint32(v[len(v)-4:]) != crc32.Checksum(body, castagnoli) {
		return Checkpoint{}, fmt.Errorf("%w: checkpoint record CRC", ErrCorrupt)
	}
	if ver := binary.BigEndian.Uint16(body); ver != CheckpointVersion {
		return Checkpoint{}, fmt.Errorf("%w: checkpoint record version %d", ErrVersion, ver)
	}
	d := &dec{b: body[2:]}
	c := Checkpoint{Epoch: d.u64(), Through: d.mark(), Applied: d.optFrame(), Floor: d.mark(), NextFloor: d.mark(), Totals: d.totals(), Clean: d.flag()}
	for g := range c.Digests {
		c.Digests[g] = Digest(d.hash())
	}
	c.LastPass = d.ts()
	if err := d.done(); err != nil {
		return Checkpoint{}, err
	}
	return c, nil
}
