package storage

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"sort"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/index"
)

// The durable L0 of a redo (storage step S6b, task m65;
// docs/design/Storage-core-S6b-plan.md section 2). One optional index
// bucket, redo, per floored epoch P whose suffix is being redone:
//
//   - key "\x00header": version, P, the SHA-256 of record P, the suffix end
//     mark, the entry count and the SHA-256 of every L0 entry;
//   - one L0 entry per object x the suffix plan changes (16-byte object
//     key): present with the payload length, or absent;
//   - acceptance records ("\x01", object, block): clause, pass, epoch;
//   - "\x02pass": the pass counter; "\x03count": the acceptance count.
//
// Every value carries the index's CRC. This file holds the codec, the
// suffix plan type and the reader of the plan's table, as pure functions.

var (
	redoHeaderKey = []byte("\x00header")
	redoPassKey   = []byte("\x02pass")
	redoCountKey  = []byte("\x03count")
)

const (
	redoVersion   = 1
	redoHeaderLen = 4 + 8 + 32 + 8 + 32 + 32 + 8 + 32
	acceptKeyLen  = 1 + 16 + 8
)

// Acceptance clauses (rule 2): T, every kept byte below L0, Lpass and
// cut_i; D, discarded later (only D bytes, or a mix, records D).
const (
	ClauseT = 'T'
	ClauseD = 'D'
)

// RedoEnd is the suffix end mark: the last selected frame after the kept
// record's mark and the chain digest at it.
type RedoEnd struct {
	Sequence uint64
	Frame    [32]byte
	Chain    [32]byte
}

// PlanTruncate is one applied Truncate of an object: its op index in the
// suffix and its size.
type PlanTruncate struct {
	Op   int
	Size uint64
}

// PlanObject is what the suffix plan knows of one object x in X: its
// applied Truncates, and the op index of its Create and its Reclaim (-1:
// none).
type PlanObject struct {
	Truncates       []PlanTruncate
	Create, Reclaim int
}

// RedoPlan is the suffix plan (plan section 1): built by apply from the
// selected frames after the kept record's mark with the redo's duplicate
// rule, so it lists only applied ops.
type RedoPlan struct {
	// Frames is the number of selected frames after the mark.
	Frames int
	// End is the suffix end mark (zero with no suffix).
	End RedoEnd
	// Objects is X: every object whose payload an applied op changes.
	Objects map[fsapi.ObjectID]*PlanObject
}

// L0Entry is L0(x): the payload length, or absent.
type L0Entry struct {
	Present bool
	Length  uint64
}

// redoHeader is the decoded header record.
type redoHeader struct {
	Epoch   uint64
	Record  [32]byte
	End     RedoEnd
	Count   uint64
	Entries [32]byte
}

// acceptance is one decoded acceptance record.
type acceptance struct {
	Clause byte
	Pass   uint32
	Epoch  uint64
}

// redoState is the redo bucket as found by a start.
type redoState struct {
	present  bool
	header   *redoHeader
	entries  map[[16]byte]L0Entry
	accepts  map[[16 + 8]byte]acceptance
	pass     uint32
	count    uint64
	hasPass  bool
	hasCount bool
}

var errRedoCorrupt = errors.New("redo L0 record corrupt")

func encodeHeader(h redoHeader) []byte {
	b := binary.BigEndian.AppendUint32(nil, redoVersion)
	b = binary.BigEndian.AppendUint64(b, h.Epoch)
	b = append(b, h.Record[:]...)
	b = binary.BigEndian.AppendUint64(b, h.End.Sequence)
	b = append(b, h.End.Frame[:]...)
	b = append(b, h.End.Chain[:]...)
	b = binary.BigEndian.AppendUint64(b, h.Count)
	return append(b, h.Entries[:]...)
}

func decodeHeader(b []byte) (h redoHeader, err error) {
	if len(b) != redoHeaderLen || binary.BigEndian.Uint32(b) != redoVersion {
		return h, fmt.Errorf("%w: header of %d bytes", errRedoCorrupt, len(b))
	}
	b = b[4:]
	h.Epoch = binary.BigEndian.Uint64(b)
	copy(h.Record[:], b[8:40])
	h.End.Sequence = binary.BigEndian.Uint64(b[40:])
	copy(h.End.Frame[:], b[48:80])
	copy(h.End.Chain[:], b[80:112])
	h.Count = binary.BigEndian.Uint64(b[112:])
	copy(h.Entries[:], b[120:152])
	return h, nil
}

func encodeL0(e L0Entry) []byte {
	flag := byte(0)
	if e.Present {
		flag = 1
	}
	return binary.BigEndian.AppendUint64([]byte{flag}, e.Length)
}

func decodeL0(b []byte) (L0Entry, error) {
	if len(b) != 9 || b[0] > 1 || b[0] == 0 && binary.BigEndian.Uint64(b[1:]) != 0 {
		return L0Entry{}, fmt.Errorf("%w: L0 entry", errRedoCorrupt)
	}
	return L0Entry{Present: b[0] == 1, Length: binary.BigEndian.Uint64(b[1:])}, nil
}

func encodeAccept(a acceptance) []byte {
	b := binary.BigEndian.AppendUint32([]byte{a.Clause}, a.Pass)
	return binary.BigEndian.AppendUint64(b, a.Epoch)
}

func decodeAccept(b []byte) (acceptance, error) {
	if len(b) != 13 || b[0] != ClauseT && b[0] != ClauseD {
		return acceptance{}, fmt.Errorf("%w: acceptance record", errRedoCorrupt)
	}
	return acceptance{Clause: b[0], Pass: binary.BigEndian.Uint32(b[1:]), Epoch: binary.BigEndian.Uint64(b[5:])}, nil
}

func acceptKey(id fsapi.ObjectID, block uint64) []byte {
	k := append([]byte{1}, id.Allocation[:]...)
	return binary.BigEndian.AppendUint64(k, block)
}

// entriesDigest is the SHA-256 of every L0 entry, sorted by key.
func entriesDigest(entries map[[16]byte]L0Entry) [32]byte {
	keys := make([][16]byte, 0, len(entries))
	for k := range entries {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return bytes.Compare(keys[i][:], keys[j][:]) < 0 })
	h := sha256.New()
	for _, k := range keys {
		h.Write(k[:])
		h.Write(encodeL0(entries[k]))
	}
	var out [32]byte
	copy(out[:], h.Sum(nil))
	return out
}

// loadRedo reads the redo bucket. A record that fails its CRC, or a value
// or key of a wrong shape, is errRedoCorrupt.
func loadRedo(r index.Reader) (st redoState, err error) {
	st.entries = map[[16]byte]L0Entry{}
	st.accepts = map[[16 + 8]byte]acceptance{}
	err = r.Scan(index.Redo, nil, nil, maxInt, func(k, v []byte) error {
		st.present = true
		switch {
		case bytes.Equal(k, redoHeaderKey):
			h, e := decodeHeader(v)
			st.header = &h
			return e
		case bytes.Equal(k, redoPassKey):
			if len(v) != 4 {
				return fmt.Errorf("%w: pass counter", errRedoCorrupt)
			}
			st.pass, st.hasPass = binary.BigEndian.Uint32(v), true
		case bytes.Equal(k, redoCountKey):
			if len(v) != 8 {
				return fmt.Errorf("%w: acceptance count", errRedoCorrupt)
			}
			st.count, st.hasCount = binary.BigEndian.Uint64(v), true
		case len(k) == 16:
			e, err := decodeL0(v)
			st.entries[[16]byte(k)] = e
			return err
		case len(k) == acceptKeyLen && k[0] == 1:
			a, err := decodeAccept(v)
			st.accepts[[24]byte(k[1:])] = a
			return err
		default:
			return fmt.Errorf("%w: key %x", errRedoCorrupt, k)
		}
		return nil
	})
	if errors.Is(err, index.ErrCorrupt) {
		err = fmt.Errorf("%w: %v", errRedoCorrupt, err)
	}
	return st, err
}

// checkGuard is the guard-state table of plan section 2 (U1 and the
// corrupt rows), for a kept record of epoch, floored or not, with frames
// selected frames after its mark.
func checkGuard(g guardState, epoch uint64, floored bool, frames int) error {
	if !floored {
		if g.open {
			return refuse("guard corrupt: s6b-open present while checkpoint %d names no floor", epoch)
		}
		return nil
	}
	switch {
	case g.open && g.epochKey && g.openEpoch == epoch && g.epochValue == epoch:
	case !g.open && !g.epochKey:
		if frames > 0 {
			return refuse("U1: floored epoch %d has a suffix of %d frames that an older binary left; finish it under that binary to a clean stop, or discard the workspace", epoch, frames)
		}
	default:
		return refuse("guard corrupt: s6b-open %v (epoch %d), s6b-epoch %v (%d), kept checkpoint %d", g.open, g.openEpoch, g.epochKey, g.epochValue, epoch)
	}
	return nil
}

// checkRedo is the reader table of plan section 2 for the redo bucket: it
// returns whether the bucket must be written (first pass: no bucket) or
// was loaded and checked (a later pass). epoch and record are the kept
// record's; floored is whether it names a floor.
func checkRedo(st redoState, epoch uint64, record [32]byte, floored bool, plan RedoPlan) (first bool, err error) {
	if !floored {
		if st.present {
			return false, refuse("redo bucket present while checkpoint %d names no floor", epoch)
		}
		return false, nil
	}
	if !st.present {
		return true, nil
	}
	h := st.header
	switch {
	case h == nil || !st.hasPass || !st.hasCount:
		return false, refuse("%v: header, pass counter or count missing", errRedoCorrupt)
	case h.Count != uint64(len(st.entries)) || h.Entries != entriesDigest(st.entries):
		return false, refuse("%v: entry count or digest", errRedoCorrupt)
	case h.Epoch != epoch || h.Record != record:
		return false, refuse("redo L0 record is stale (epoch %d, kept %d)", h.Epoch, epoch)
	case h.End != plan.End:
		return false, refuse("redo suffix changed between attempts (end %d, now %d)", h.End.Sequence, plan.End.Sequence)
	case len(st.entries) != len(plan.Objects):
		return false, refuse("redo L0 record incomplete: %d entries, %d objects in the plan", len(st.entries), len(plan.Objects))
	}
	for id, o := range plan.Objects {
		e, ok := st.entries[id.Allocation]
		if !ok {
			return false, refuse("redo L0 record incomplete: object %x has no entry", id.Allocation)
		}
		if !e.Present && o.Create < 0 && o.Reclaim < 0 {
			return false, refuse("redo L0 says object %x had no payload, and the plan neither creates nor reclaims it: a missing payload of a committed object", id.Allocation)
		}
	}
	for k, a := range st.accepts {
		var alloc [16]byte
		copy(alloc[:], k[:16])
		if _, ok := st.entries[alloc]; !ok || a.Epoch != epoch {
			return false, refuse("redo acceptance record corrupt: object %x, epoch %d", alloc, a.Epoch)
		}
	}
	if st.count != uint64(len(st.accepts)) {
		return false, refuse("redo acceptance records lost: count %d, %d records", st.count, len(st.accepts))
	}
	return false, nil
}

// recordDigest is the SHA-256 of the encoded kept record.
func recordDigest(rec index.Checkpoint) ([32]byte, error) {
	raw, err := index.EncodeCheckpoint(rec)
	if err != nil {
		return [32]byte{}, err
	}
	return sha256.Sum256(raw), nil
}
