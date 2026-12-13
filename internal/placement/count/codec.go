package count

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// SummaryKind is the HFSNCTL control kind of PlacementSummary.
const SummaryKind uint16 = 20

const (
	controlMagic       = "HFSNCTL\x00"
	controlMajor       = 3
	controlMinor       = 0
	controlHeaderBytes = 128
	envelopeBytes      = 24
	maxFrame           = 8388608
)

// ErrMalformed reports a summary that violates the Normal-format rules.
var ErrMalformed = errors.New("placement summary: malformed")

func malformed(what string) error { return fmt.Errorf("%w: %s", ErrMalformed, what) }

var castagnoli = crc32.MakeTable(crc32.Castagnoli)

// EncodeSummary returns the canonical HFSNCTL 3.0 kind-20 frame (envelope
// through CRC32C). It checks representation only.
func EncodeSummary(s Summary) ([]byte, error) {
	if err := validate(s); err != nil {
		return nil, err
	}
	body := marshal(s)
	b := make([]byte, envelopeBytes, envelopeBytes+len(body)+4)
	copy(b, controlMagic)
	binary.BigEndian.PutUint16(b[8:], controlMajor)
	binary.BigEndian.PutUint16(b[10:], controlMinor)
	binary.BigEndian.PutUint16(b[12:], SummaryKind)
	binary.BigEndian.PutUint32(b[16:], uint32(28+len(body)))
	binary.BigEndian.PutUint32(b[20:], uint32(len(body)))
	b = append(b, body...)
	return binary.BigEndian.AppendUint32(b, crc32.Checksum(b, castagnoli)), nil
}

// DecodeSummary validates one exact frame. It rejects every other magic,
// version and kind, torn and trailing bytes, noncanonical values and rule
// violations. Context rules (installed authority, members, launch, serial,
// round) are the collector's.
func DecodeSummary(data []byte) (Summary, error) {
	if len(data) < 28 {
		return Summary{}, malformed("incomplete envelope")
	}
	if string(data[:8]) != controlMagic || binary.BigEndian.Uint16(data[8:]) != controlMajor || binary.BigEndian.Uint16(data[10:]) != controlMinor {
		return Summary{}, malformed("magic or version")
	}
	if binary.BigEndian.Uint16(data[12:]) != SummaryKind || binary.BigEndian.Uint16(data[14:]) != 0 {
		return Summary{}, malformed("kind or reserved bits")
	}
	n, size := uint64(binary.BigEndian.Uint32(data[16:])), uint64(binary.BigEndian.Uint32(data[20:]))
	if n > maxFrame || n != size+28 || n != uint64(len(data)) {
		return Summary{}, malformed("length")
	}
	if crc32.Checksum(data[:len(data)-4], castagnoli) != binary.BigEndian.Uint32(data[len(data)-4:]) {
		return Summary{}, malformed("CRC32C")
	}
	r := &reader{b: data[envelopeBytes : len(data)-4]}
	s := r.summary()
	if r.err != nil {
		return Summary{}, r.err
	}
	if len(r.b) != 0 {
		return Summary{}, malformed("trailing body bytes")
	}
	if err := validate(s); err != nil {
		return Summary{}, err
	}
	return s, nil
}

// CheckMembers checks that every bucket lists exactly the authority's
// member volumes (zeros included).
func CheckMembers(s Summary, members []record.UUID) error {
	for _, b := range s.Buckets {
		if len(b.Volumes) != len(members) {
			return malformed("bucket volumes are not the member volumes")
		}
		for i, v := range b.Volumes {
			if v.Volume != members[i] {
				return malformed("bucket volumes are not the member volumes")
			}
		}
	}
	return nil
}

func frameHash(frame []byte) record.Hash { return sha256.Sum256(frame) }

func marshal(s Summary) []byte {
	w := &writer{}
	h := s.Header
	w.raw(h.Authority[:])
	w.uuid(h.Closure)
	w.launch(h.Sender)
	w.launch(h.Receiver)
	w.uuid(h.Session)
	w.u64(s.Serial)
	w.present(s.Previous != nil)
	if s.Previous != nil {
		w.raw(s.Previous[:])
	}
	w.u8(s.Continuity)
	w.present(s.Predecessor != nil)
	if s.Predecessor != nil {
		w.launch(*s.Predecessor)
	}
	w.u64(s.Started)
	w.u64(s.First)
	w.u64(s.Last)
	w.u64(uint64(s.Sent.Seconds))
	w.u32(s.Sent.Nanoseconds)
	w.u32(uint32(len(s.Domains)))
	for _, d := range s.Domains {
		w.uuid(d)
	}
	w.u32(uint32(len(s.Buckets)))
	for _, b := range s.Buckets {
		w.u64(b.ID)
		w.u8(b.Flags)
		w.u32(b.Identities)
		w.u32(uint32(len(b.Volumes)))
		for _, v := range b.Volumes {
			w.uuid(v.Volume)
			w.u32(v.Requests)
		}
		w.raw(b.Digest[:])
	}
	return w.b
}

type writer struct{ b []byte }

func (w *writer) raw(p []byte)           { w.b = append(w.b, p...) }
func (w *writer) u8(v uint8)             { w.b = append(w.b, v) }
func (w *writer) u32(v uint32)           { w.b = binary.BigEndian.AppendUint32(w.b, v) }
func (w *writer) u64(v uint64)           { w.b = binary.BigEndian.AppendUint64(w.b, v) }
func (w *writer) uuid(u record.UUID)     { w.raw(u[:]) }
func (w *writer) launch(l record.Launch) { w.uuid(l.Node); w.uuid(l.Incarnation) }
func (w *writer) present(p bool) {
	if p {
		w.u8(1)
		return
	}
	w.u8(0)
}

type reader struct {
	b   []byte
	err error
}

func (r *reader) take(n int) []byte {
	if r.err != nil {
		return nil
	}
	if len(r.b) < n {
		r.err = malformed("truncated body")
		return nil
	}
	p := r.b[:n]
	r.b = r.b[n:]
	return p
}

func (r *reader) u8() uint8 {
	if p := r.take(1); p != nil {
		return p[0]
	}
	return 0
}

func (r *reader) u32() uint32 {
	if p := r.take(4); p != nil {
		return binary.BigEndian.Uint32(p)
	}
	return 0
}

func (r *reader) u64() uint64 {
	if p := r.take(8); p != nil {
		return binary.BigEndian.Uint64(p)
	}
	return 0
}

func (r *reader) uuid() (u record.UUID) {
	copy(u[:], r.take(16))
	return u
}

func (r *reader) hash() (h record.Hash) {
	copy(h[:], r.take(32))
	return h
}

func (r *reader) launch() record.Launch { return record.Launch{Node: r.uuid(), Incarnation: r.uuid()} }

func (r *reader) present() bool {
	switch r.u8() {
	case 0:
		return false
	case 1:
		return true
	}
	if r.err == nil {
		r.err = malformed("presence byte")
	}
	return false
}

// count reads an array count bounded by max and by the remaining bytes at
// minElem bytes per element, before any allocation.
func (r *reader) count(max, minElem int) int {
	n := r.u32()
	if r.err == nil && (uint64(n) > uint64(max) || uint64(n)*uint64(minElem) > uint64(len(r.b))) {
		r.err = malformed("array count")
		return 0
	}
	return int(n)
}

func (r *reader) summary() Summary {
	var s Summary
	s.Header = record.ControlHeader{Authority: r.hash(), Closure: r.uuid(), Sender: r.launch(), Receiver: r.launch(), Session: r.uuid()}
	s.Serial = r.u64()
	if r.present() {
		h := r.hash()
		s.Previous = &h
	}
	s.Continuity = r.u8()
	if r.present() {
		l := r.launch()
		s.Predecessor = &l
	}
	s.Started, s.First, s.Last = r.u64(), r.u64(), r.u64()
	s.Sent = record.Time{Seconds: int64(r.u64()), Nanoseconds: r.u32()}
	for i, n := 0, r.count(MaxDomains, 16); i < n; i++ {
		s.Domains = append(s.Domains, r.uuid())
	}
	for i, n := 0, r.count(WindowBuckets, 8+1+4+4+20+32); i < n; i++ {
		b := Bucket{ID: r.u64(), Flags: r.u8(), Identities: r.u32()}
		for j, m := 0, r.count(MaxVolumes, 20); j < m; j++ {
			b.Volumes = append(b.Volumes, VolumeCount{Volume: r.uuid(), Requests: r.u32()})
		}
		b.Digest = r.hash()
		s.Buckets = append(s.Buckets, b)
	}
	return s
}

func validate(s Summary) error {
	if err := validateHeader(s.Header); err != nil {
		return err
	}
	if err := validateChain(s); err != nil {
		return err
	}
	if s.Started == 0 || s.First == 0 || s.First > ^uint64(0)-(WindowBuckets-1) || s.Last != s.First+WindowBuckets-1 {
		return malformed("window")
	}
	if s.Sent.Nanoseconds >= 1e9 {
		return malformed("sent nanoseconds")
	}
	if len(s.Domains) > MaxDomains || !sortedUUIDs(s.Domains) {
		return malformed("domains")
	}
	clean, err := validateBuckets(s)
	if err != nil {
		return err
	}
	clean = clean && s.First >= s.Started
	if (s.Continuity == Incomplete) == clean {
		return malformed("continuity does not match the flags and Started")
	}
	return nil
}

func validateHeader(h record.ControlHeader) error {
	zero := record.UUID{}
	if h.Closure == zero || h.Session == zero || h.Sender.Node == zero || h.Sender.Incarnation == zero || h.Receiver.Node == zero || h.Receiver.Incarnation == zero {
		return malformed("zero header UUID")
	}
	inProcess := h.Sender == h.Receiver && h.Session == h.Sender.Incarnation
	if h.Sender.Node == h.Receiver.Node && !inProcess {
		return malformed("sender and receiver")
	}
	return nil
}

func validateChain(s Summary) error {
	if s.Serial == 0 || s.Continuity < Complete || s.Continuity > Incomplete {
		return malformed("serial or continuity")
	}
	if (s.Predecessor != nil) != (s.Continuity == Continued) {
		return malformed("predecessor presence")
	}
	if p := s.Predecessor; p != nil && (p.Node != s.Header.Sender.Node || p.Incarnation == s.Header.Sender.Incarnation || p.Incarnation == (record.UUID{})) {
		return malformed("predecessor launch")
	}
	if (s.Previous == nil) != (s.Serial == 1 && s.Continuity != Continued) {
		return malformed("previous presence")
	}
	return nil
}

// validateBuckets checks IDs, flags, volume sets and the inequality of clean
// buckets, and reports whether every flag is zero.
func validateBuckets(s Summary) (bool, error) {
	if len(s.Buckets) != WindowBuckets {
		return false, malformed("bucket count")
	}
	clean := true
	for i, b := range s.Buckets {
		if b.ID != s.First+uint64(i) || b.Flags > 127 {
			return false, malformed("bucket ID or flags")
		}
		if len(b.Volumes) == 0 || len(b.Volumes) > MaxVolumes {
			return false, malformed("bucket volume count")
		}
		var sum, max uint64
		for j, v := range b.Volumes {
			if v.Volume == (record.UUID{}) || (j > 0 && bytes.Compare(b.Volumes[j-1].Volume[:], v.Volume[:]) >= 0) {
				return false, malformed("bucket volumes not a sorted set")
			}
			if i > 0 && (len(s.Buckets[0].Volumes) != len(b.Volumes) || s.Buckets[0].Volumes[j].Volume != v.Volume) {
				return false, malformed("bucket volume sets differ")
			}
			sum += uint64(v.Requests)
			if uint64(v.Requests) > max {
				max = uint64(v.Requests)
			}
		}
		if b.Flags == 0 && (uint64(b.Identities) < max || uint64(b.Identities) > sum) {
			return false, malformed("bucket identities outside per-volume bounds")
		}
		clean = clean && b.Flags == 0
	}
	return clean, nil
}
