package fencebroker

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"hash/crc32"

	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// Broker record frame (Takeover.md "Broker state machine (SN19)"):
// magic:bytes[8] || version:u16 (=1) || payload_length:u32 || payload ||
// crc32c:u32, the CRC over everything before it.
const (
	frameVersion = 1
	framePrefix  = 14
	maxRecord    = 1 << 20
)

var (
	magicState   = [8]byte{'H', 'F', 'S', 'F', 'O', 'P', '1', 0}
	magicGuard   = [8]byte{'H', 'F', 'S', 'F', 'G', 'D', '1', 0}
	magicAudit   = [8]byte{'H', 'F', 'S', 'F', 'A', 'U', '1', 0}
	magicOrdinal = [8]byte{'H', 'F', 'S', 'F', 'O', 'R', '1', 0}
	castagnoli   = crc32.MakeTable(crc32.Castagnoli)
)

func frame(magic [8]byte, payload []byte) []byte {
	b := make([]byte, 0, framePrefix+len(payload)+4)
	b = append(b, magic[:]...)
	b = binary.BigEndian.AppendUint16(b, frameVersion)
	b = binary.BigEndian.AppendUint32(b, uint32(len(payload)))
	b = append(b, payload...)
	return binary.BigEndian.AppendUint32(b, crc32.Checksum(b, castagnoli))
}

func unframe(magic [8]byte, b []byte) ([]byte, error) {
	if len(b) < framePrefix+4 || len(b) > maxRecord || !bytes.Equal(b[:8], magic[:]) ||
		binary.BigEndian.Uint16(b[8:10]) != frameVersion {
		return nil, fmt.Errorf("%w: frame header", ErrCorrupt)
	}
	n := binary.BigEndian.Uint32(b[10:14])
	if uint64(n) != uint64(len(b)-framePrefix-4) {
		return nil, fmt.Errorf("%w: frame length", ErrCorrupt)
	}
	body := b[:len(b)-4]
	if crc32.Checksum(body, castagnoli) != binary.BigEndian.Uint32(b[len(b)-4:]) {
		return nil, fmt.Errorf("%w: frame crc", ErrCorrupt)
	}
	return body[framePrefix:], nil
}

type writer struct{ b []byte }

func (w *writer) u8(v uint8)         { w.b = append(w.b, v) }
func (w *writer) u16(v uint16)       { w.b = binary.BigEndian.AppendUint16(w.b, v) }
func (w *writer) u32(v uint32)       { w.b = binary.BigEndian.AppendUint32(w.b, v) }
func (w *writer) u64(v uint64)       { w.b = binary.BigEndian.AppendUint64(w.b, v) }
func (w *writer) uuid(v record.UUID) { w.b = append(w.b, v[:]...) }
func (w *writer) hash(v record.Hash) { w.b = append(w.b, v[:]...) }
func (w *writer) blob(v []byte)      { w.u32(uint32(len(v))); w.b = append(w.b, v...) }
func (w *writer) time(t record.Time) { w.u64(uint64(t.Seconds)); w.u32(t.Nanoseconds) }
func (w *writer) launch(l codec.NodeLaunch) {
	w.uuid(l.Node)
	w.uuid(l.Incarnation)
	w.uuid(l.Launch)
}
func (w *writer) artifact(a record.Artifact) {
	w.u16(a.Kind)
	w.uuid(a.ID)
	w.u64(a.Length)
	w.hash(a.SHA256)
}

// reader consumes fields; the first failure sticks.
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

func (r *reader) u8() uint8             { return r.take(1)[0] }
func (r *reader) u16() uint16           { return binary.BigEndian.Uint16(r.take(2)) }
func (r *reader) u32() uint32           { return binary.BigEndian.Uint32(r.take(4)) }
func (r *reader) u64() uint64           { return binary.BigEndian.Uint64(r.take(8)) }
func (r *reader) uuid() (u record.UUID) { copy(u[:], r.take(16)); return u }
func (r *reader) hash() (h record.Hash) { copy(h[:], r.take(32)); return h }
func (r *reader) time() record.Time {
	return record.Time{Seconds: int64(r.u64()), Nanoseconds: r.u32()}
}
func (r *reader) launch() codec.NodeLaunch {
	return codec.NodeLaunch{Node: r.uuid(), Incarnation: r.uuid(), Launch: r.uuid()}
}
func (r *reader) artifact() record.Artifact {
	return record.Artifact{Kind: r.u16(), ID: r.uuid(), Length: r.u64(), SHA256: r.hash()}
}

// count reads an array or blob length bounded by limit and the remaining
// bytes at minElem bytes per element.
func (r *reader) count(limit, minElem int) int {
	u := uint64(r.u32())
	if r.bad || u > uint64(limit) || u*uint64(minElem) > uint64(len(r.b)) {
		r.bad = true
		return 0
	}
	return int(u)
}

func (r *reader) blob(limit int) []byte { return bytes.Clone(r.take(r.count(limit, 1))) }

func (r *reader) done() bool { return !r.bad && len(r.b) == 0 }

func validTime(t record.Time) bool { return t.Nanoseconds < 1_000_000_000 }

func validLaunch(l codec.NodeLaunch) bool {
	return l.Node.Valid() && l.Incarnation.Valid() && l.Launch.Valid()
}
