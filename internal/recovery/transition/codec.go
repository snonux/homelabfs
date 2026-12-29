package transition

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// Codec limits of the HFSNTRX record.
const (
	MaxRecordBytes = 1 << 20
	MaxRecords     = 4096
	maxReason      = 128
	maxMembers     = 32
	maxEvidence    = 4096
	maxLocator     = 1024
	headerBytes    = 24
)

var magic = [8]byte{'H', 'F', 'S', 'N', 'T', 'R', 'X', 0}

// ErrCorrupt reports a record or log that violates the codec or log rules.
var ErrCorrupt = errors.New("transition: corrupt controller record")

// AttemptHeader is the header of ordinal 1 of an attempts log.
type AttemptHeader struct {
	Trigger      Trigger
	Members      []record.UUID
	Predecessors []record.Hash
	Supersedes   []record.UUID
}

// Evidence is a digest and locator, never a fact.
type Evidence struct {
	Class   uint8
	Digest  record.Hash
	Locator []byte
}

// Record is one TransitionRecord.
type Record struct {
	Cluster    record.UUID
	Attempt    record.UUID
	Ordinal    uint64
	Previous   *record.Hash
	Controller record.Launch
	Type       uint8
	Step       uint16
	Instance   *record.UUID
	Hold       Hold
	Reason     string
	Header     *AttemptHeader
	Evidence   []Evidence
}

var castagnoli = crc32.MakeTable(crc32.Castagnoli)

// Encode validates r and returns its exact HFSNTRX bytes.
func Encode(r Record) ([]byte, error) {
	if err := r.validate(); err != nil {
		return nil, err
	}
	body := encodeBody(r)
	total := headerBytes + len(body) + 4
	if total > MaxRecordBytes {
		return nil, fmt.Errorf("%w: record of %d bytes", ErrCorrupt, total)
	}
	b := make([]byte, 0, total)
	b = append(b, magic[:]...)
	b = binary.BigEndian.AppendUint16(b, 1)
	b = binary.BigEndian.AppendUint16(b, 0)
	b = binary.BigEndian.AppendUint32(b, 0)
	b = binary.BigEndian.AppendUint32(b, uint32(total))
	b = binary.BigEndian.AppendUint32(b, uint32(len(body)))
	b = append(b, body...)
	return binary.BigEndian.AppendUint32(b, crc32.Checksum(b, castagnoli)), nil
}

func encodeBody(r Record) []byte {
	var b []byte
	b = append(b, r.Cluster[:]...)
	b = append(b, r.Attempt[:]...)
	b = binary.BigEndian.AppendUint64(b, r.Ordinal)
	b = appendPresent(b, r.Previous != nil)
	if r.Previous != nil {
		b = append(b, r.Previous[:]...)
	}
	b = append(b, r.Controller.Node[:]...)
	b = append(b, r.Controller.Incarnation[:]...)
	b = append(b, r.Type)
	b = binary.BigEndian.AppendUint16(b, r.Step)
	b = appendPresent(b, r.Instance != nil)
	if r.Instance != nil {
		b = append(b, r.Instance[:]...)
	}
	b = append(b, byte(r.Hold))
	b = appendBytes(b, []byte(r.Reason))
	b = appendPresent(b, r.Header != nil)
	if h := r.Header; h != nil {
		b = append(b, byte(h.Trigger))
		b = appendUUIDs(b, h.Members)
		b = binary.BigEndian.AppendUint32(b, uint32(len(h.Predecessors)))
		for _, p := range h.Predecessors {
			b = append(b, p[:]...)
		}
		b = appendUUIDs(b, h.Supersedes)
	}
	b = binary.BigEndian.AppendUint32(b, uint32(len(r.Evidence)))
	for _, e := range r.Evidence {
		b = append(b, e.Class)
		b = append(b, e.Digest[:]...)
		b = appendBytes(b, e.Locator)
	}
	return b
}

func appendPresent(b []byte, ok bool) []byte {
	if ok {
		return append(b, 1)
	}
	return append(b, 0)
}

func appendBytes(b, v []byte) []byte {
	b = binary.BigEndian.AppendUint32(b, uint32(len(v)))
	return append(b, v...)
}

func appendUUIDs(b []byte, ids []record.UUID) []byte {
	b = binary.BigEndian.AppendUint32(b, uint32(len(ids)))
	for _, id := range ids {
		b = append(b, id[:]...)
	}
	return b
}

// Decode verifies the frame and body of one record and validates it.
func Decode(data []byte) (Record, error) {
	if len(data) < headerBytes+4 || len(data) > MaxRecordBytes || !bytes.Equal(data[:8], magic[:]) {
		return Record{}, fmt.Errorf("%w: frame", ErrCorrupt)
	}
	be := binary.BigEndian
	if be.Uint16(data[8:]) != 1 || be.Uint16(data[10:]) != 0 || be.Uint32(data[12:]) != 0 {
		return Record{}, fmt.Errorf("%w: version or reserved", ErrCorrupt)
	}
	total, body := be.Uint32(data[16:]), be.Uint32(data[20:])
	if uint64(total) != uint64(len(data)) || uint64(body)+headerBytes+4 != uint64(total) {
		return Record{}, fmt.Errorf("%w: lengths", ErrCorrupt)
	}
	if crc32.Checksum(data[:len(data)-4], castagnoli) != be.Uint32(data[len(data)-4:]) {
		return Record{}, fmt.Errorf("%w: crc", ErrCorrupt)
	}
	d := decoder{b: data[headerBytes : len(data)-4]}
	r := d.record()
	if d.err != nil || len(d.b) != 0 {
		return Record{}, fmt.Errorf("%w: body", ErrCorrupt)
	}
	if err := r.validate(); err != nil {
		return Record{}, err
	}
	return r, nil
}

type decoder struct {
	b   []byte
	err error
}

func (d *decoder) take(n int) []byte {
	if d.err != nil || n < 0 || n > len(d.b) {
		d.err = ErrCorrupt
		return make([]byte, max(n, 0))
	}
	v := d.b[:n]
	d.b = d.b[n:]
	return v
}

func (d *decoder) u8() uint8   { return d.take(1)[0] }
func (d *decoder) u16() uint16 { return binary.BigEndian.Uint16(d.take(2)) }
func (d *decoder) u32() uint32 { return binary.BigEndian.Uint32(d.take(4)) }
func (d *decoder) u64() uint64 { return binary.BigEndian.Uint64(d.take(8)) }
func (d *decoder) uuid() (u record.UUID) {
	copy(u[:], d.take(16))
	return u
}
func (d *decoder) hash() (h record.Hash) {
	copy(h[:], d.take(32))
	return h
}

// present reads a pointer flag; anything but 0 or 1 is corrupt.
func (d *decoder) present() bool {
	v := d.u8()
	if v > 1 {
		d.err = ErrCorrupt
	}
	return v == 1
}

// count reads an array count bounded by limit before any allocation.
func (d *decoder) count(limit, elem int) int {
	n := d.u32()
	if uint64(n) > uint64(limit) || uint64(n)*uint64(elem) > uint64(len(d.b)) {
		d.err = ErrCorrupt
		return 0
	}
	return int(n)
}

func (d *decoder) bytes(limit int) []byte {
	return bytes.Clone(d.take(d.count(limit, 1)))
}

func (d *decoder) uuids(limit int) []record.UUID {
	n := d.count(limit, 16)
	out := make([]record.UUID, 0, n)
	for range n {
		out = append(out, d.uuid())
	}
	return out
}

func (d *decoder) record() Record {
	var r Record
	r.Cluster, r.Attempt, r.Ordinal = d.uuid(), d.uuid(), d.u64()
	if d.present() {
		h := d.hash()
		r.Previous = &h
	}
	r.Controller = record.Launch{Node: d.uuid(), Incarnation: d.uuid()}
	r.Type, r.Step = d.u8(), d.u16()
	if d.present() {
		u := d.uuid()
		r.Instance = &u
	}
	r.Hold = Hold(d.u8())
	r.Reason = string(d.bytes(maxReason))
	if d.present() {
		h := AttemptHeader{Trigger: Trigger(d.u8()), Members: d.uuids(maxMembers)}
		n := d.count(maxMembers, 32)
		for range n {
			h.Predecessors = append(h.Predecessors, d.hash())
		}
		h.Supersedes = d.uuids(maxMembers)
		r.Header = &h
	}
	n := d.count(maxEvidence, 37)
	for range n {
		r.Evidence = append(r.Evidence, Evidence{Class: d.u8(), Digest: d.hash(), Locator: d.bytes(maxLocator)})
	}
	return r
}

// validate checks every record-level rule. Log-level rules (ordinal chain,
// which types a log holds, Instance against the step's participant flag in
// an attempts log) are the store's.
func (r Record) validate() error {
	bad := func(what string) error { return fmt.Errorf("%w: %s", ErrCorrupt, what) }
	if !r.Cluster.Valid() || !r.Attempt.Valid() || !r.Controller.Node.Valid() || !r.Controller.Incarnation.Valid() {
		return bad("identity")
	}
	if r.Ordinal == 0 || (r.Ordinal == 1) != (r.Previous == nil) {
		return bad("ordinal or previous")
	}
	if r.Type < TypeAttempt || r.Type > TypeFinished {
		return bad("type")
	}
	if err := r.validateStep(); err != nil {
		return err
	}
	if err := r.validateHold(); err != nil {
		return err
	}
	if (r.Type == TypeAttempt) != (r.Header != nil) || (r.Type == TypeAttempt && r.Ordinal != 1) {
		return bad("attempt header")
	}
	if r.Header != nil {
		if err := r.Header.validate(); err != nil {
			return err
		}
	}
	if r.Type == TypeIntent {
		return r.validateBytes()
	}
	return validateEvidence(r.Evidence)
}

// validateBytes: an INTENT names the bytes that its step sends, and has no evidence.
func (r Record) validateBytes() error {
	if len(r.Evidence) > maxEvidence || r.Step == 0 && len(r.Evidence) != 0 {
		return fmt.Errorf("%w: bytes of an intent", ErrCorrupt)
	}
	for i, e := range r.Evidence {
		if e.Class != ClassBytes || len(e.Locator) != 0 || i > 0 && compareEvidence(r.Evidence[i-1], e) >= 0 {
			return fmt.Errorf("%w: bytes of an intent", ErrCorrupt)
		}
	}
	return nil
}

func (r Record) validateStep() error {
	switch r.Type {
	case TypeAttempt, TypeSuperseded, TypeFinished:
		if r.Step != 0 || r.Instance != nil {
			return fmt.Errorf("%w: step on a step-less type", ErrCorrupt)
		}
		return nil
	}
	if r.Step == 0 {
		// Only a volumes-log INTENT uses step 0.
		if r.Type != TypeIntent || r.Instance != nil {
			return fmt.Errorf("%w: step 0", ErrCorrupt)
		}
		return nil
	}
	s, ok := StepByCode(r.Step)
	if !ok {
		return fmt.Errorf("%w: unknown step %d", ErrCorrupt, r.Step)
	}
	// I7 is the one per-participant step that may run without an instance.
	optional := s.Code == codeI7
	if (s.Participant != (r.Instance != nil) && !optional) || (r.Instance != nil && !r.Instance.Valid()) {
		return fmt.Errorf("%w: instance of %s", ErrCorrupt, s.ID)
	}
	return nil
}

func (r Record) validateHold() error {
	if r.Type != TypeHold {
		if r.Hold != Running || r.Reason != "" {
			return fmt.Errorf("%w: hold on a non-HOLD record", ErrCorrupt)
		}
		return nil
	}
	if r.Hold < Waiting || r.Hold > Quarantined || !printable(r.Reason) {
		return fmt.Errorf("%w: hold", ErrCorrupt)
	}
	return nil
}

func printable(s string) bool {
	if s == "" || len(s) > maxReason {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] > 0x7e {
			return false
		}
	}
	return true
}

func (h AttemptHeader) validate() error {
	if h.Trigger < TriggerSequencer || h.Trigger > TriggerAdmit || len(h.Members) == 0 || len(h.Members) > maxMembers ||
		len(h.Predecessors) == 0 || len(h.Predecessors) > maxMembers || len(h.Supersedes) > maxMembers {
		return fmt.Errorf("%w: attempt header", ErrCorrupt)
	}
	if !sortedUUIDs(h.Members) || !sortedUUIDs(h.Supersedes) {
		return fmt.Errorf("%w: attempt header sets", ErrCorrupt)
	}
	for i := range h.Predecessors {
		if i > 0 && bytes.Compare(h.Predecessors[i-1][:], h.Predecessors[i][:]) >= 0 {
			return fmt.Errorf("%w: predecessor set", ErrCorrupt)
		}
	}
	return nil
}

func sortedUUIDs(ids []record.UUID) bool {
	for i, id := range ids {
		if !id.Valid() || (i > 0 && bytes.Compare(ids[i-1][:], id[:]) >= 0) {
			return false
		}
	}
	return true
}

func validateEvidence(ev []Evidence) error {
	if len(ev) > maxEvidence {
		return fmt.Errorf("%w: evidence count", ErrCorrupt)
	}
	for i, e := range ev {
		if e.Class < ClassFrame || e.Class > ClassAcknowledge || len(e.Locator) > maxLocator || !locatorShape(e) {
			return fmt.Errorf("%w: evidence", ErrCorrupt)
		}
		if i > 0 && compareEvidence(ev[i-1], e) >= 0 {
			return fmt.Errorf("%w: evidence order", ErrCorrupt)
		}
	}
	return nil
}

// locatorShape checks the locator column of the RC02 evidence table: a
// NormalRef (nonempty), none for authority and exclusion digests, the
// 16-byte broker nonce, an etcd key (at least one byte) then revision u64,
// and the acknowledging 32-byte Launch.
func locatorShape(e Evidence) bool {
	switch n := len(e.Locator); e.Class {
	case ClassFrame:
		return n > 0
	case ClassAuthority, ClassExclusion:
		return n == 0
	case ClassFence:
		return n == 16
	case ClassEtcd:
		return n >= 9
	default:
		return n == 32
	}
}

func compareEvidence(a, b Evidence) int {
	if a.Class != b.Class {
		return int(a.Class) - int(b.Class)
	}
	return bytes.Compare(a.Digest[:], b.Digest[:])
}

// SortEvidence returns a sorted copy (class then digest).
func SortEvidence(ev []Evidence) []Evidence {
	out := slices.Clone(ev)
	slices.SortFunc(out, compareEvidence)
	return out
}
