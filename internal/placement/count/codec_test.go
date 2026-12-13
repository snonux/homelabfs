package count

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"hash/crc32"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

func sampleSummary() Summary {
	prev := hashOf(0xb1)
	s := Summary{
		Header: header(launchB), Serial: 2, Previous: &prev, Continuity: Complete,
		Started: 100, First: 100, Last: 104, Sent: record.Time{Seconds: 105*60 + 1, Nanoseconds: 7},
		Domains: []record.UUID{domainB},
	}
	for id := uint64(100); id <= 104; id++ {
		s.Buckets = append(s.Buckets, Bucket{ID: id, Volumes: []VolumeCount{{volA, 0}, {volB, 0}}, Digest: sha256.Sum256(nil)})
	}
	s.Buckets[1] = Bucket{ID: 101, Identities: 3, Volumes: []VolumeCount{{volA, 2}, {volB, 2}}, Digest: hashOf(0xd1)}
	return s
}

// literal builds the expected frame field by field from the Normal-format
// table, independently of the codec.
func literal(s Summary) []byte {
	u := func(b []byte, x record.UUID) []byte { return append(b, x[:]...) }
	l := func(b []byte, x record.Launch) []byte { return u(u(b, x.Node), x.Incarnation) }
	h := s.Header
	body := append([]byte{}, h.Authority[:]...)
	body = l(l(u(body, h.Closure), h.Sender), h.Receiver)
	body = u(body, h.Session)
	body = binary.BigEndian.AppendUint64(body, s.Serial)
	body = append(body, 1)
	body = append(body, s.Previous[:]...)
	body = append(body, s.Continuity, 0) // Predecessor absent
	for _, v := range []uint64{s.Started, s.First, s.Last} {
		body = binary.BigEndian.AppendUint64(body, v)
	}
	body = binary.BigEndian.AppendUint64(body, uint64(s.Sent.Seconds))
	body = binary.BigEndian.AppendUint32(body, s.Sent.Nanoseconds)
	body = binary.BigEndian.AppendUint32(body, uint32(len(s.Domains)))
	for _, d := range s.Domains {
		body = u(body, d)
	}
	body = binary.BigEndian.AppendUint32(body, 5)
	for _, b := range s.Buckets {
		body = binary.BigEndian.AppendUint64(body, b.ID)
		body = append(body, b.Flags)
		body = binary.BigEndian.AppendUint32(body, b.Identities)
		body = binary.BigEndian.AppendUint32(body, uint32(len(b.Volumes)))
		for _, v := range b.Volumes {
			body = binary.BigEndian.AppendUint32(u(body, v.Volume), v.Requests)
		}
		body = append(body, b.Digest[:]...)
	}
	frame := []byte("HFSNCTL\x00")
	frame = binary.BigEndian.AppendUint16(frame, 3)
	frame = binary.BigEndian.AppendUint16(frame, 0)
	frame = binary.BigEndian.AppendUint16(frame, 20)
	frame = binary.BigEndian.AppendUint16(frame, 0)
	frame = binary.BigEndian.AppendUint32(frame, uint32(28+len(body)))
	frame = binary.BigEndian.AppendUint32(frame, uint32(len(body)))
	frame = append(frame, body...)
	return binary.BigEndian.AppendUint32(frame, crc32.Checksum(frame, crc32.MakeTable(crc32.Castagnoli)))
}

func TestSummaryCodecMatchesIndependentLiteral(t *testing.T) {
	s := sampleSummary()
	got, err := EncodeSummary(s)
	if err != nil {
		t.Fatal(err)
	}
	if want := literal(s); !bytes.Equal(got, want) {
		t.Fatalf("encoding disagrees with the field table\n got %x\nwant %x", got, want)
	}
	back, err := DecodeSummary(got)
	if err != nil {
		t.Fatal(err)
	}
	again, err := EncodeSummary(back)
	if err != nil || !bytes.Equal(again, got) {
		t.Fatalf("roundtrip changed bytes: %v", err)
	}
}

// The control header must be byte-identical to the one the record package's
// HFSNCTL codec writes for kinds 1-10.
func TestSummaryHeaderMatchesRecordControlHeader(t *testing.T) {
	s := sampleSummary()
	stream := record.OriginStream{Cluster: uid(1), Volume: uid(2), Generation: uid(3), Configuration: uid(4), Epoch: 7, Origin: uid(5), Journal: uid(6)}
	o := record.Launch{Node: uid(5), Incarnation: uid(8)}
	s.Header.Sender = o
	durable := record.NormalControl{Header: s.Header, Payload: record.Durable{Stream: stream, Through: 3, Last: record.NormalRef{Stream: stream, Sequence: 3, Creator: o, Kind: record.NormalChoiceKind, SHA256: hashOf(0xf1)}}}
	ref, err := record.EncodeControl(durable)
	if err != nil {
		t.Fatal(err)
	}
	got, err := EncodeSummary(s)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(ref[8:12], got[8:12]) || !bytes.Equal(ref[24:24+controlHeaderBytes], got[24:24+controlHeaderBytes]) {
		t.Fatalf("header bytes differ\nrecord %x\ncount  %x", ref[:24+controlHeaderBytes], got[:24+controlHeaderBytes])
	}
	if _, err := record.DecodeControl(got); err == nil {
		t.Fatal("record codec accepted placement kind 20; the local codec is then redundant")
	}
}

var launchOther = launchB2

var invalidSummaries = map[string]func(*Summary){
	"zero serial":            func(s *Summary) { s.Serial = 0 },
	"previous at serial 1":   func(s *Summary) { s.Serial = 1 },
	"missing previous":       func(s *Summary) { s.Previous = nil },
	"continuity 0":           func(s *Summary) { s.Continuity = 0 },
	"continuity 4":           func(s *Summary) { s.Continuity = 4 },
	"predecessor w/o cont":   func(s *Summary) { s.Predecessor = &launchOther },
	"continued w/o pred":     func(s *Summary) { s.Continuity = Continued },
	"window span":            func(s *Summary) { s.Last = 105 },
	"first zero":             func(s *Summary) { s.First = 0 },
	"started zero":           func(s *Summary) { s.Started = 0 },
	"complete before start":  func(s *Summary) { s.Started = 101 },
	"incomplete w/o cause":   func(s *Summary) { s.Continuity = Incomplete },
	"complete with flag":     func(s *Summary) { s.Buckets[0].Flags = FlagClock },
	"flag 128":               func(s *Summary) { s.Continuity = Incomplete; s.Buckets[0].Flags = 128 },
	"nanos":                  func(s *Summary) { s.Sent.Nanoseconds = 1e9 },
	"unsorted domains":       func(s *Summary) { s.Domains = []record.UUID{domainC, domainB} },
	"zero domain":            func(s *Summary) { s.Domains = []record.UUID{{}} },
	"17 domains":             func(s *Summary) { s.Domains = make17() },
	"bucket id gap":          func(s *Summary) { s.Buckets[2].ID = 109 },
	"four buckets":           func(s *Summary) { s.Buckets = s.Buckets[:4] },
	"no volumes":             func(s *Summary) { s.Buckets[0].Volumes = nil },
	"unsorted volumes":       func(s *Summary) { s.Buckets[0].Volumes = []VolumeCount{{volB, 0}, {volA, 0}} },
	"volume sets differ":     func(s *Summary) { s.Buckets[0].Volumes = []VolumeCount{{volA, 0}} },
	"identities below max":   func(s *Summary) { s.Buckets[1].Identities = 1 },
	"identities above sum":   func(s *Summary) { s.Buckets[1].Identities = 5 },
	"same nodes":             func(s *Summary) { s.Header.Receiver = record.Launch{Node: launchB.Node, Incarnation: uid(0x77)} },
	"in-process session":     func(s *Summary) { s.Header.Receiver = s.Header.Sender },
	"zero session":           func(s *Summary) { s.Header.Session = record.UUID{} },
	"zero closure":           func(s *Summary) { s.Header.Closure = record.UUID{} },
	"continued same launch":  func(s *Summary) { s.Continuity = Continued; l := launchB; s.Predecessor = &l },
	"continued other node":   func(s *Summary) { s.Continuity = Continued; l := launchC; s.Predecessor = &l },
	"continued, no previous": func(s *Summary) { s.Continuity = Continued; s.Predecessor = &launchOther; s.Previous = nil },
}

// validSummaries are positive controls for the exceptions the rules allow.
var validSummaries = map[string]func(*Summary){
	"in-process collector": func(s *Summary) { s.Header = header(launchA) },
	"flagged bucket breaks inequality": func(s *Summary) {
		s.Continuity = Incomplete
		s.Buckets[1].Flags = FlagSaturated
		s.Buckets[1].Identities = 9
	},
	"incomplete by start": func(s *Summary) { s.Continuity = Incomplete; s.Started = 102 },
	"continued": func(s *Summary) {
		s.Header.Sender = launchB2
		s.Continuity = Continued
		l := launchB
		s.Predecessor = &l
	},
	"first summary": func(s *Summary) { s.Serial = 1; s.Previous = nil },
}

func TestEncodeSummaryRejectsInvalid(t *testing.T) {
	for name, mutate := range invalidSummaries {
		s := sampleSummary()
		mutate(&s)
		if _, err := EncodeSummary(s); err == nil {
			t.Errorf("%s: encoded", name)
		}
	}
	for name, mutate := range validSummaries {
		s := sampleSummary()
		mutate(&s)
		if _, err := EncodeSummary(s); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func make17() []record.UUID {
	var out []record.UUID
	for i := 1; i <= 17; i++ {
		out = append(out, uid(byte(i)))
	}
	return out
}

func TestDecodeSummaryRejectsMalformedFrames(t *testing.T) {
	good, err := EncodeSummary(sampleSummary())
	if err != nil {
		t.Fatal(err)
	}
	refix := func(b []byte) []byte {
		binary.BigEndian.PutUint32(b[len(b)-4:], crc32.Checksum(b[:len(b)-4], crc32.MakeTable(crc32.Castagnoli)))
		return b
	}
	mut := func(f func([]byte) []byte) []byte { return f(append([]byte{}, good...)) }
	cases := map[string][]byte{
		"empty":     nil,
		"torn":      good[:len(good)-1],
		"trailing":  append(append([]byte{}, good...), 0),
		"crc":       mut(func(b []byte) []byte { b[len(b)-1] ^= 1; return b }),
		"magic":     mut(func(b []byte) []byte { b[0] = 'X'; return refix(b) }),
		"record":    mut(func(b []byte) []byte { copy(b, "HFSNREC\x00"); return refix(b) }),
		"major":     mut(func(b []byte) []byte { b[9] = 2; return refix(b) }),
		"minor":     mut(func(b []byte) []byte { b[11] = 1; return refix(b) }),
		"kind 21":   mut(func(b []byte) []byte { b[13] = 21; return refix(b) }),
		"reserved":  mut(func(b []byte) []byte { b[15] = 1; return refix(b) }),
		"length":    mut(func(b []byte) []byte { b[19]++; return refix(b) }),
		"pointer 2": mut(func(b []byte) []byte { b[24+controlHeaderBytes+8] = 2; return refix(b) }),
		"domains count": mut(func(b []byte) []byte {
			off := 24 + controlHeaderBytes + 8 + 33 + 2 + 24 + 12
			binary.BigEndian.PutUint32(b[off:], 2)
			return refix(b)
		}),
	}
	for name, frame := range cases {
		if _, err := DecodeSummary(frame); err == nil {
			t.Errorf("%s: decoded", name)
		}
	}
}

func TestCheckMembers(t *testing.T) {
	s := sampleSummary()
	if err := CheckMembers(s, members); err != nil {
		t.Fatal(err)
	}
	if err := CheckMembers(s, []record.UUID{volA}); err == nil {
		t.Fatal("member mismatch accepted")
	}
	if err := CheckMembers(s, []record.UUID{volA, volB, uid(0x23)}); err == nil {
		t.Fatal("missing zero volume accepted")
	}
}

func FuzzDecodeSummary(f *testing.F) {
	good, err := EncodeSummary(sampleSummary())
	if err != nil {
		f.Fatal(err)
	}
	f.Add(good)
	f.Add(good[:40])
	c := newCounter(f, launchB, 100, Config{})
	chargeOne(f, c, domainB, 1, 100, volA, volB)
	frame, _ := summarize(f, c, launchB, 104)
	f.Add(frame)
	f.Fuzz(func(t *testing.T, data []byte) {
		s, err := DecodeSummary(data)
		if err != nil {
			return
		}
		again, err := EncodeSummary(s)
		if err != nil {
			t.Fatalf("decoded summary does not re-encode: %v", err)
		}
		if !bytes.Equal(again, data) {
			t.Fatalf("non-canonical bytes accepted\n in %x\nout %x", data, again)
		}
	})
}
