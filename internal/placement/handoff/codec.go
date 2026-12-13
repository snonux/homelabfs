package handoff

import (
	"encoding/binary"
	"fmt"
	"hash/crc32"
	"slices"
)

// Codec limits of the HFSNPLA record (Preferred-owner.md, "Control-root
// attempt record").
const (
	MaxRecordBytes = 1 << 20
	MaxRecords     = 4096
	maxReason      = 128
	maxMembers     = 32
	maxEvidence    = 8192
	maxHosts       = 4096
	headerBytes    = 24
)

var magic = [8]byte{'H', 'F', 'S', 'N', 'P', 'L', 'A', 0}

var castagnoli = crc32.MakeTable(crc32.Castagnoli)

// Encode validates r and returns its exact HFSNPLA bytes: the transition
// record envelope (magic, major 1, minor 0, reserved, total and body
// lengths, CRC-32C over everything before it) around the body.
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
	b = append(b, r.Closure[:]...)
	b = append(b, r.Attempt[:]...)
	b = binary.BigEndian.AppendUint64(b, r.Ordinal)
	b = appendPresent(b, r.Previous != nil)
	if r.Previous != nil {
		b = append(b, r.Previous[:]...)
	}
	b = appendLaunch(b, r.Controller)
	b = append(b, r.Type, byte(r.Phase), byte(r.Hold))
	b = appendBytes(b, []byte(r.Reason))
	b = appendPresent(b, r.Header != nil)
	if r.Header != nil {
		b = appendHeader(b, *r.Header)
	}
	return appendHashes(b, r.Evidence)
}

func appendHeader(b []byte, h Header) []byte {
	b = binary.BigEndian.AppendUint32(b, uint32(len(h.Rounds)))
	for _, r := range h.Rounds {
		b = binary.BigEndian.AppendUint64(b, r.Round)
		b = binary.BigEndian.AppendUint64(b, r.Last)
		b = appendHashes(b, r.Summaries)
		b = binary.BigEndian.AppendUint32(b, uint32(len(r.Counts)))
		for _, c := range r.Counts {
			b = append(b, c.Node[:]...)
			b = binary.BigEndian.AppendUint64(b, c.Requests)
		}
		b = append(b, r.Winner[:]...)
	}
	b = append(b, h.Predecessor[:]...)
	b = binary.BigEndian.AppendUint32(b, uint32(len(h.Members)))
	for _, m := range h.Members {
		b = append(b, m[:]...)
	}
	for _, l := range []Launch{h.Source, h.Partner, h.Target, h.TargetPartner} {
		b = appendLaunch(b, l)
	}
	b = append(b, h.Reservation[:]...)
	for _, v := range []uint64{h.ReservationRevision, h.Epoch, h.Term, h.ReserveBytes, h.ReserveRecords, h.PartnerBytes} {
		b = binary.BigEndian.AppendUint64(b, v)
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

func appendLaunch(b []byte, l Launch) []byte {
	b = append(b, l.Node[:]...)
	return append(b, l.Incarnation[:]...)
}

func appendHashes(b []byte, hs []Hash) []byte {
	b = binary.BigEndian.AppendUint32(b, uint32(len(hs)))
	for _, h := range hs {
		b = append(b, h[:]...)
	}
	return b
}

// Decode parses and validates exact HFSNPLA bytes.
func Decode(data []byte) (Record, error) {
	if len(data) < headerBytes+4 || len(data) > MaxRecordBytes || [8]byte(data[:8]) != magic {
		return Record{}, fmt.Errorf("%w: envelope", ErrCorrupt)
	}
	if binary.BigEndian.Uint16(data[8:]) != 1 || binary.BigEndian.Uint16(data[10:]) != 0 || binary.BigEndian.Uint32(data[12:]) != 0 ||
		int(binary.BigEndian.Uint32(data[16:])) != len(data) || int(binary.BigEndian.Uint32(data[20:])) != len(data)-headerBytes-4 {
		return Record{}, fmt.Errorf("%w: envelope fields", ErrCorrupt)
	}
	if crc32.Checksum(data[:len(data)-4], castagnoli) != binary.BigEndian.Uint32(data[len(data)-4:]) {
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
func (d *decoder) u32() uint32 { return binary.BigEndian.Uint32(d.take(4)) }
func (d *decoder) u64() uint64 { return binary.BigEndian.Uint64(d.take(8)) }

func (d *decoder) uuid() (u UUID) {
	copy(u[:], d.take(16))
	return u
}

func (d *decoder) hash() (h Hash) {
	copy(h[:], d.take(32))
	return h
}

func (d *decoder) launch() Launch { return Launch{Node: d.uuid(), Incarnation: d.uuid()} }

func (d *decoder) present() bool {
	switch d.u8() {
	case 0:
		return false
	case 1:
		return true
	}
	d.err = ErrCorrupt
	return false
}

// count reads a u32 count bounded by limit and by the remaining bytes.
func (d *decoder) count(limit, elem int) int {
	n := int(d.u32())
	if n > limit || n*elem > len(d.b) {
		d.err = ErrCorrupt
		return 0
	}
	return n
}

func (d *decoder) hashes(limit int) []Hash {
	n := d.count(limit, 32)
	var out []Hash
	for range n {
		out = append(out, d.hash())
	}
	return out
}

func (d *decoder) record() Record {
	r := Record{Cluster: d.uuid(), Closure: d.uuid(), Attempt: d.uuid(), Ordinal: d.u64()}
	if d.present() {
		h := d.hash()
		r.Previous = &h
	}
	r.Controller = d.launch()
	r.Type, r.Phase, r.Hold = d.u8(), Phase(d.u8()), Hold(d.u8())
	r.Reason = string(d.take(d.count(maxReason, 1)))
	if d.present() {
		h := d.header()
		r.Header = &h
	}
	r.Evidence = d.hashes(maxEvidence)
	return r
}

func (d *decoder) header() Header {
	var h Header
	n := d.count(3, 1)
	for range n {
		r := Round{Round: d.u64(), Last: d.u64(), Summaries: d.hashes(maxHosts)}
		for range d.count(maxHosts, 24) {
			r.Counts = append(r.Counts, HostCount{Node: d.uuid(), Requests: d.u64()})
		}
		r.Winner = d.uuid()
		h.Rounds = append(h.Rounds, r)
	}
	h.Predecessor = d.hash()
	for range d.count(maxMembers, 16) {
		h.Members = append(h.Members, d.uuid())
	}
	h.Source, h.Partner, h.Target, h.TargetPartner = d.launch(), d.launch(), d.launch(), d.launch()
	h.Reservation = d.hash()
	h.ReservationRevision, h.Epoch, h.Term = d.u64(), d.u64(), d.u64()
	h.ReserveBytes, h.ReserveRecords, h.PartnerBytes = d.u64(), d.u64(), d.u64()
	return h
}

// validate checks the record-level rules of PlacementRecord.
func (r Record) validate() error {
	switch {
	case !r.Cluster.Valid() || !r.Closure.Valid() || !r.Attempt.Valid() || r.Ordinal == 0 || !r.Controller.Node.Valid() || !r.Controller.Incarnation.Valid():
		return fmt.Errorf("%w: identity", ErrCorrupt)
	case (r.Ordinal == 1) != (r.Previous == nil):
		return fmt.Errorf("%w: Previous must be absent exactly at ordinal 1", ErrCorrupt)
	case r.Type < TypeAttempt || r.Type > TypeFinished:
		return fmt.Errorf("%w: type %d", ErrCorrupt, r.Type)
	case (r.Type == TypeAttempt) != (r.Ordinal == 1) || (r.Type == TypeAttempt) != (r.Header != nil):
		return fmt.Errorf("%w: ATTEMPT is exactly ordinal 1 and the only record with a header", ErrCorrupt)
	}
	if err := r.validatePhase(); err != nil {
		return err
	}
	if err := r.validateHold(); err != nil {
		return err
	}
	if err := r.validateEvidence(); err != nil {
		return err
	}
	if r.Header != nil {
		return r.Header.validate()
	}
	return nil
}

func (r Record) validatePhase() error {
	phased := r.Type == TypeIntent || r.Type == TypeComplete || r.Type == TypeHold || r.Type == TypeResume
	if phased != (r.Phase >= Reserve && r.Phase <= Reopen) || !phased && r.Phase != 0 {
		return fmt.Errorf("%w: type %d with phase %d", ErrCorrupt, r.Type, r.Phase)
	}
	return nil
}

func (r Record) validateHold() error {
	if r.Type != TypeHold {
		if r.Hold != Running || r.Reason != "" {
			return fmt.Errorf("%w: hold fields on type %d", ErrCorrupt, r.Type)
		}
		return nil
	}
	if r.Hold < Waiting || r.Hold > Quarantined || r.Reason == "" || !printable(r.Reason) {
		return fmt.Errorf("%w: hold %d %q", ErrCorrupt, r.Hold, r.Reason)
	}
	return nil
}

// printable is printable ASCII of at most maxReason bytes.
func printable(s string) bool {
	if len(s) > maxReason {
		return false
	}
	for i := range len(s) {
		if s[i] < 0x20 || s[i] > 0x7e {
			return false
		}
	}
	return true
}

// validateEvidence: COMPLETE names its evidence, SUPERSEDED exactly the
// superseding attempt's ordinal-1 record, every other type nothing.
func (r Record) validateEvidence() error {
	switch {
	case len(r.Evidence) > maxEvidence || !strictlySorted(r.Evidence):
		return fmt.Errorf("%w: evidence must be strictly sorted and bounded", ErrCorrupt)
	case r.Type == TypeComplete && len(r.Evidence) == 0:
		return fmt.Errorf("%w: COMPLETE without evidence", ErrCorrupt)
	case r.Type == TypeSuperseded && len(r.Evidence) != 1:
		return fmt.Errorf("%w: SUPERSEDED names exactly one record", ErrCorrupt)
	case r.Type != TypeComplete && r.Type != TypeSuperseded && len(r.Evidence) != 0:
		return fmt.Errorf("%w: evidence on type %d", ErrCorrupt, r.Type)
	}
	return nil
}

func strictlySorted(hs []Hash) bool {
	for i := 1; i < len(hs); i++ {
		if compareHash(hs[i-1], hs[i]) >= 0 {
			return false
		}
	}
	return true
}

// validate checks the header rules: three consecutive rounds with one
// winner, the winner is the target, distinct target pair, a bounded sorted
// closure and nonzero counters. Whether each round satisfied the decision
// rule is the policy's (SN15) proof, not the codec's.
func (h Header) validate() error {
	if len(h.Rounds) != 3 {
		return fmt.Errorf("%w: %d rounds, want 3", ErrCorrupt, len(h.Rounds))
	}
	for i, r := range h.Rounds {
		if err := r.validate(); err != nil {
			return err
		}
		if i > 0 && (r.Round != h.Rounds[i-1].Round+1 || r.Last != h.Rounds[i-1].Last+1 || r.Winner != h.Rounds[0].Winner) {
			return fmt.Errorf("%w: rounds are not consecutive with one winner", ErrCorrupt)
		}
	}
	switch {
	case h.Predecessor == (Hash{}) || h.Reservation == (Hash{}):
		return fmt.Errorf("%w: predecessor or reservation", ErrCorrupt)
	case len(h.Members) == 0 || len(h.Members) > maxMembers || !slices.IsSortedFunc(h.Members, compareUUID) || len(slices.Compact(slices.Clone(h.Members))) != len(h.Members):
		return fmt.Errorf("%w: members", ErrCorrupt)
	case slices.ContainsFunc(h.Members, func(u UUID) bool { return !u.Valid() }):
		return fmt.Errorf("%w: member", ErrCorrupt)
	case h.Target.Node != h.Rounds[0].Winner || h.Target.Node == h.Source.Node || h.Target.Node == h.TargetPartner.Node:
		return fmt.Errorf("%w: target pair", ErrCorrupt)
	case h.ReservationRevision == 0 || h.Epoch == 0 || h.Term == 0:
		return fmt.Errorf("%w: counters", ErrCorrupt)
	}
	for _, l := range []Launch{h.Source, h.Partner, h.Target, h.TargetPartner} {
		if !l.Node.Valid() || !l.Incarnation.Valid() {
			return fmt.Errorf("%w: launch", ErrCorrupt)
		}
	}
	return nil
}

func (r Round) validate() error {
	switch {
	case r.Round == 0 || r.Last < 5 || !r.Winner.Valid():
		return fmt.Errorf("%w: round fields", ErrCorrupt)
	case len(r.Summaries) < 3 || len(r.Summaries) > maxHosts || !strictlySorted(r.Summaries):
		return fmt.Errorf("%w: round summaries", ErrCorrupt)
	case len(r.Counts) != len(r.Summaries):
		return fmt.Errorf("%w: one count per summary", ErrCorrupt)
	}
	for i, c := range r.Counts {
		if !c.Node.Valid() || i > 0 && compareUUID(r.Counts[i-1].Node, c.Node) >= 0 {
			return fmt.Errorf("%w: round counts", ErrCorrupt)
		}
	}
	return nil
}
