package record

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"reflect"
	"testing"
)

// closureGoldenSHA256 pins the committed normal3_closure_checkpoint.hex
// vector independently of the encoder.
const closureGoldenSHA256 = "1b7710459f64829463cb647e6de034ca08303fb9ae4d8cae9e166ea0ddcb6931"

func closureLaunch(b byte) Launch {
	return Launch{Node: fixtureUUID(b), Incarnation: fixtureUUID(b + 0x40)}
}

func closureStream(origin byte) OriginStream {
	return OriginStream{Cluster: fixtureUUID(0xc1), Volume: fixtureUUID(0xf1), Generation: fixtureUUID(0x22), Configuration: fixtureUUID(0x33), Epoch: 1, Origin: fixtureUUID(origin), Journal: fixtureUUID(origin + 0x80)}
}

func closureRef(origin byte, seq uint64, kind uint16) NormalRef {
	return NormalRef{Stream: closureStream(origin), Sequence: seq, Creator: closureLaunch(origin), Kind: kind, SHA256: sha256.Sum256([]byte{origin, byte(seq), byte(kind)})}
}

func closureSelected(serial uint64, seq uint64) SelectedRef {
	return SelectedRef{Slot: OrderedSlot{Authority: fixtureUUIDHash(0xaa), Sequencer: closureLaunch(0x0a), Serial: serial}, Certificate: closureRef(0x0a, seq, NormalSelectionKind)}
}

func fixtureUUIDHash(b byte) Hash {
	var h Hash
	for i := range h {
		h[i] = b
	}
	return h
}

func closureArtifact(name string, b byte) ArtifactRef {
	return ArtifactRef{Name: name, Length: 5 << 20, SHA256: fixtureUUIDHash(b), ChunkSize: ClosureChunkSize, ChunkRoot: fixtureUUIDHash(b + 1)}
}

// closureFixture is the golden manifest: A=0x0a sequencer, C=0x0c in R and
// D=0x0d outside R. K is serial 2 at A:6; slot 1 is C's write, slot 2 D's.
func closureFixture() ClosureCheckpoint {
	a, c, d := byte(0x0a), byte(0x0c), byte(0x0d)
	promise := closureRef(a, 1, NormalPromiseKind)
	k := closureSelected(2, 6)
	last := func(o byte, n uint64, kind uint16) *NormalRef { r := closureRef(o, n, kind); return &r }
	holder := closureLaunch(c)
	return ClosureCheckpoint{
		Checkpoint: fixtureUUID(0x01), Cluster: fixtureUUID(0xc1), Closure: fixtureUUID(0xc2), Authority: fixtureUUIDHash(0xaa), Promise: &promise,
		Cut:     k,
		Volumes: []VolumeCut{{Volume: fixtureUUID(0xf1), Generation: fixtureUUID(0x22), Cut: k}},
		Sources: []SourceCut{
			{Stream: closureStream(a), Anchor: 1, Through: 7, Last: last(a, 7, NormalGrantKind)},
			{Stream: closureStream(c), Anchor: 1, Through: 4, Last: last(c, 4, NormalResultKind)},
			{Stream: closureStream(d), Anchor: 1, Through: 5, Last: last(d, 5, NormalFragmentKind)},
		},
		Slots: []SlotMapping{
			{Serial: 1, Selection: closureRef(a, 3, NormalSelectionKind), Grant: closureRef(a, 2, NormalGrantKind), Fragment: closureRef(c, 2, NormalFragmentKind), Choice: closureRef(c, 3, NormalChoiceKind), Result: last(c, 4, NormalResultKind)},
			{Serial: 2, Selection: closureRef(a, 6, NormalSelectionKind), Grant: closureRef(a, 4, NormalGrantKind), Fragment: closureRef(d, 2, NormalFragmentKind), Choice: closureRef(d, 3, NormalChoiceKind)},
		},
		IssuedThrough: 3,
		Unresolved:    []NormalRef{closureRef(a, 7, NormalGrantKind)},
		Results:       []ResultObservation{{Grant: closureRef(a, 7, NormalGrantKind), State: 1}},
		Graph:         []RecoveryNode{{Frame: closureRef(a, 7, NormalGrantKind), Dependencies: []NormalRef{closureRef(d, 2, NormalFragmentKind)}}},
		Baseline:      closureArtifact("baseline", 0xb0),
		Catalog:       fixtureUUIDHash(0xc0), Payload: fixtureUUIDHash(0xd0), Ledgers: fixtureUUIDHash(0xe0),
		Archive: []ArchiveRef{
			{Stream: closureStream(a), FirstIndex: 0, LastIndex: 0, First: 1, Last: 7, Artifact: closureArtifact("archive-a-0", 0x10)},
			{Stream: closureStream(d), FirstIndex: 0, LastIndex: 0, First: 1, Last: 5, Artifact: closureArtifact("archive-d-0", 0x20)},
		},
		Pins:     []RetentionPin{{Category: CategoryResult, Stream: closureStream(c), From: 4, Holder: &holder, Reference: fixtureUUIDHash(0x44)}},
		Evidence: []byte("rc22 golden"),
	}
}

func TestClosureCheckpointGolden(t *testing.T) {
	want := golden(t, "normal3_closure_checkpoint")
	sum := sha256.Sum256(want)
	if hex.EncodeToString(sum[:]) != closureGoldenSHA256 {
		t.Fatalf("literal fixture hash %x", sum)
	}
	got, err := EncodeClosureCheckpoint(closureFixture())
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("encoding mismatch\nwant %x\ngot  %x", want, got)
	}
	back, err := DecodeClosureCheckpoint(want)
	if err != nil {
		t.Fatal(err)
	}
	again, err := EncodeClosureCheckpoint(back)
	if err != nil || !bytes.Equal(again, want) || !reflect.DeepEqual(back.Slots, closureFixture().Slots) || !reflect.DeepEqual(back.Sources, closureFixture().Sources) {
		t.Fatalf("decode round trip: %v", err)
	}
	digest, err := ClosureCheckpointDigest(back)
	if err != nil || digest != sha256.Sum256(want[24:len(want)-4]) {
		t.Fatalf("digest is not SHA-256 of the payload: %v", err)
	}
}

// TestClosureCheckpointLiteralEnvelope checks the object envelope bytes by
// hand: HFSNOBJ NUL, 3.0, kind 2, lengths, then the checkpoint UUID.
func TestClosureCheckpointLiteralEnvelope(t *testing.T) {
	b := golden(t, "normal3_closure_checkpoint")
	if string(b[:8]) != "HFSNOBJ\x00" || binary.BigEndian.Uint16(b[8:]) != 3 || binary.BigEndian.Uint16(b[10:]) != 0 ||
		binary.BigEndian.Uint16(b[12:]) != 2 || binary.BigEndian.Uint16(b[14:]) != 0 {
		t.Fatalf("envelope %x", b[:16])
	}
	if int(binary.BigEndian.Uint32(b[16:])) != len(b) || int(binary.BigEndian.Uint32(b[20:])) != len(b)-28 {
		t.Fatal("envelope lengths")
	}
	if !bytes.Equal(b[24:40], bytes.Repeat([]byte{0x01}, 16)) || !bytes.Equal(b[40:56], bytes.Repeat([]byte{0xc1}, 16)) {
		t.Fatal("payload does not start with Checkpoint, Cluster")
	}
}

func TestClosureCheckpointObjectKindsAreDistinct(t *testing.T) {
	b, err := EncodeClosureCheckpoint(closureFixture())
	if err != nil {
		t.Fatal(err)
	}
	var e *Error
	if _, err := DecodeNormalAuthority(b); !errors.As(err, &e) || e.Kind != Unsupported {
		t.Fatalf("authority decoder accepted a closure checkpoint: %v", err)
	}
	if _, err := DecodeNormal(b); err == nil {
		t.Fatal("record decoder accepted an object")
	}
	flipped := bytes.Clone(b)
	flipped[30] ^= 1
	if _, err := DecodeClosureCheckpoint(flipped); err == nil {
		t.Fatal("CRC flip accepted")
	}
}

func TestClosureCheckpointRejectsMalformed(t *testing.T) {
	cases := map[string]func(*ClosureCheckpoint){
		"unsorted sources":     func(m *ClosureCheckpoint) { m.Sources[0], m.Sources[1] = m.Sources[1], m.Sources[0] },
		"duplicate source":     func(m *ClosureCheckpoint) { m.Sources[1] = m.Sources[0] },
		"duplicate slot":       func(m *ClosureCheckpoint) { m.Slots[1].Serial = 1 },
		"unsorted slots":       func(m *ClosureCheckpoint) { m.Slots[0], m.Slots[1] = m.Slots[1], m.Slots[0] },
		"anchor past through":  func(m *ClosureCheckpoint) { m.Sources[0].Anchor = 9 },
		"last without through": func(m *ClosureCheckpoint) { m.Sources[0].Through = 0 },
		"through without last": func(m *ClosureCheckpoint) { m.Sources[0].Last = nil },
		"last at other seq":    func(m *ClosureCheckpoint) { m.Sources[0].Through = 6 },
		"last in other stream": func(m *ClosureCheckpoint) { l := closureRef(0x0c, 7, NormalGrantKind); m.Sources[0].Last = &l },
		"chunk size":           func(m *ClosureCheckpoint) { m.Baseline.ChunkSize = 1 << 20 },
		"artifact name":        func(m *ClosureCheckpoint) { m.Baseline.Name = "Base_line" },
		"archive range":        func(m *ClosureCheckpoint) { m.Archive[0].First = 8 },
		"archive index range":  func(m *ClosureCheckpoint) { m.Archive[0].FirstIndex = 1 },
		"archive overlap":      func(m *ClosureCheckpoint) { m.Archive[1] = m.Archive[0] },
		"archive sequence overlap": func(m *ClosureCheckpoint) {
			m.Archive[1] = m.Archive[0]
			m.Archive[1].FirstIndex, m.Archive[1].LastIndex, m.Archive[1].First = 1, 1, 7
		},
		"artifact name underscore": func(m *ClosureCheckpoint) { m.Baseline.Name = "base_line" },
		"untyped decision":         func(m *ClosureCheckpoint) { m.Decisions = []NormalRef{closureRef(0x0a, 2, NormalGrantKind)} },
		"selection as decision":    func(m *ClosureCheckpoint) { m.Decisions = []NormalRef{closureRef(0x0a, 3, NormalSelectionKind)} },
		"slot grant kind":          func(m *ClosureCheckpoint) { m.Slots[0].Grant.Kind = NormalChoiceKind },
		"promise kind":             func(m *ClosureCheckpoint) { p := closureRef(0x0a, 1, NormalGrantKind); m.Promise = &p },
		"slot selection kind":      func(m *ClosureCheckpoint) { m.Slots[0].Selection.Kind = NormalGrantKind },
		"slot fragment kind":       func(m *ClosureCheckpoint) { m.Slots[0].Fragment.Kind = NormalChoiceKind },
		"slot result kind":         func(m *ClosureCheckpoint) { m.Slots[0].Result.Kind = NormalChoiceKind },
		"duplicate pin":            func(m *ClosureCheckpoint) { m.Pins = append(m.Pins, m.Pins[0]) },
		"duplicate volume":         func(m *ClosureCheckpoint) { m.Volumes = append(m.Volumes, m.Volumes[0]) },
		"pin category":             func(m *ClosureCheckpoint) { m.Pins[0].Category = 12 },
		"unsorted unresolved": func(m *ClosureCheckpoint) {
			m.Unresolved = []NormalRef{closureRef(0x0a, 7, NormalGrantKind), closureRef(0x0a, 2, NormalGrantKind)}
		},
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			m := closureFixture()
			mutate(&m)
			if _, err := EncodeClosureCheckpoint(m); err == nil {
				t.Fatal("encoder accepted")
			}
		})
	}
	// The decoder applies the same rules to bytes that bypass the encoder.
	good, err := EncodeClosureCheckpoint(closureFixture())
	if err != nil {
		t.Fatal(err)
	}
	m := closureFixture()
	m.Sources[0].Anchor = 9
	payload, err := marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	bad, err := normalEnvelope("HFSNOBJ\x00", ClosureCheckpointObject, payload)
	if err != nil || len(bad) != len(good) {
		t.Fatal(err)
	}
	if _, err := DecodeClosureCheckpoint(bad); err == nil {
		t.Fatal("decoder accepted anchor past through")
	}
}

// SN24: Decisions and slot grants may name typed transaction phase grants
// (kinds 40-53); the object round-trips with them. Their meaning is checked
// by the closure verifier through VerifyTxnGraph, not by the codec.
func TestClosureCheckpointAdmitsTypedTransactionRefs(t *testing.T) {
	m := closureFixture()
	m.Decisions = []NormalRef{closureRef(0x0a, 2, TxnDecisionKind), closureRef(0x0a, 3, TxnPreparedKind)}
	sortBySetKey(m.Decisions)
	m.Slots[0].Grant.Kind = TxnClaimKind
	raw, err := EncodeClosureCheckpoint(m)
	if err != nil {
		t.Fatal(err)
	}
	got, err := DecodeClosureCheckpoint(raw)
	if err != nil || len(got.Decisions) != 2 || got.Slots[0].Grant.Kind != TxnClaimKind {
		t.Fatalf("round trip: %v %+v", err, got.Decisions)
	}
}
