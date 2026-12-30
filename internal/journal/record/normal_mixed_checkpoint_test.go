package record

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"reflect"
	"testing"
)

func mixedFixture() MixedClosureCheckpoint {
	m := closureFixture()
	return MixedClosureCheckpoint{Manifest: m, Mixed: MixedChain{
		Version: 1, Place: m.Cut, History: fixtureUUIDHash(0x11),
		Highest: []AuthoritySerial{{Authority: m.Authority, Serial: m.Cut.Slot.Serial}},
	}}
}

// A 5c checkpoint is HFSNOBJ 3.5 kind 2. A 3.0 reader refuses it as a version.
func TestMixedClosureCheckpointRoundTrip(t *testing.T) {
	want := mixedFixture()
	raw, err := EncodeMixedClosureCheckpoint(want)
	if err != nil {
		t.Fatal(err)
	}
	if string(raw[:8]) != "HFSNOBJ\x00" || binary.BigEndian.Uint16(raw[8:]) != 3 || binary.BigEndian.Uint16(raw[10:]) != 5 ||
		binary.BigEndian.Uint16(raw[12:]) != ClosureCheckpointObject {
		t.Fatalf("envelope %x", raw[:16])
	}
	if _, err := DecodeClosureCheckpoint(raw); err == nil {
		t.Fatal("3.0 decode took a 3.5 checkpoint")
	}
	got, err := DecodeMixedClosureCheckpoint(raw)
	if err != nil {
		t.Fatal(err)
	}
	again, err := EncodeMixedClosureCheckpoint(got)
	if err != nil || !bytes.Equal(again, raw) {
		t.Fatalf("round trip: %v", err)
	}
	d, err := MixedClosureCheckpointDigest(got)
	if err != nil || d != Hash(sha256.Sum256(raw[24:len(raw)-4])) {
		t.Fatalf("digest: %v", err)
	}
}

func startFixture() MixedClosureCheckpoint {
	c := mixedFixture()
	c.Mixed.Version = 2
	operations, err := OperationsOf(c.Mixed.Identities)
	if err != nil {
		panic(err)
	}
	c.Mixed.Start = &MixedStart{Generation: 4,
		Alive:  []MixedAlive{{Authority: c.Manifest.Authority, Nodes: []UUID{{1}, {2}}}},
		Images: []MixedImage{{Volume: UUID{1}, SHA256: Hash{1}}, {Volume: UUID{2}, SHA256: Hash{2}}}, Operations: operations}
	return c
}

// Version 2 adds what a recovery starts from; the bytes of version 1 stay as they were.
func TestMixedClosureCheckpointWithAStart(t *testing.T) {
	want := startFixture()
	raw, err := EncodeMixedClosureCheckpoint(want)
	if err != nil {
		t.Fatal(err)
	}
	got, err := DecodeMixedClosureCheckpoint(raw)
	if err != nil {
		t.Fatal(err)
	}
	if again, err := EncodeMixedClosureCheckpoint(got); err != nil || !bytes.Equal(again, raw) || got.Mixed.Start == nil || got.Mixed.Start.Generation != 4 {
		t.Fatalf("round trip: %v", err)
	}
	for name, edit := range map[string]func(*MixedChain){
		"version 1 with a start":    func(m *MixedChain) { m.Version = 1 },
		"version 2 without a start": func(m *MixedChain) { m.Start = nil },
		"version 3 without a place": func(m *MixedChain) { m.Version = 3 },
		"version 2 with a place":    func(m *MixedChain) { m.Inside = &MixedInside{} },
		"version 4":                 func(m *MixedChain) { m.Version, m.Inside = 4, &MixedInside{} },
		"no images":                 func(m *MixedChain) { m.Start.Images = nil },
		"images out of order":       func(m *MixedChain) { m.Start.Images[0], m.Start.Images[1] = m.Start.Images[1], m.Start.Images[0] },
		"a volume twice":            func(m *MixedChain) { m.Start.Images[1].Volume = m.Start.Images[0].Volume },
		"nobody known alive":        func(m *MixedChain) { m.Start.Alive = nil },
		"evidence without an answer": func(m *MixedChain) {
			m.Start.Evidence = []MixedEvidence{{Claim: []byte{1}, Result: []byte{1}}}
		},
	} {
		c := startFixture()
		edit(&c.Mixed)
		if _, err := EncodeMixedClosureCheckpoint(c); err == nil {
			t.Errorf("%s: encoded", name)
		}
	}
}

// Version 3 adds what a start inside an authority needs; the bytes of version 2 stay as they were.
func TestMixedClosureCheckpointInsideAnAuthority(t *testing.T) {
	want := startFixture()
	before, err := EncodeMixedClosureCheckpoint(want)
	if err != nil {
		t.Fatal(err)
	}
	want.Mixed.Version, want.Mixed.Inside = 3, &MixedInside{Baseline: Hash{9}, Opened: []MixedOpened{{Operation: UUID{3}, Frame: want.Manifest.Cut.Certificate}}}
	raw, err := EncodeMixedClosureCheckpoint(want)
	if err != nil {
		t.Fatal(err)
	}
	got, err := DecodeMixedClosureCheckpoint(raw)
	if err != nil || !reflect.DeepEqual(got.Mixed.Inside, want.Mixed.Inside) {
		t.Fatalf("round trip: %+v %v", got.Mixed.Inside, err)
	}
	if want.Mixed.Version, want.Mixed.Inside = 2, nil; len(raw) <= len(before) {
		t.Fatal("version 3 is not longer than version 2")
	}
	want.Mixed.Version = 3
	if _, err := EncodeMixedClosureCheckpoint(want); err == nil {
		t.Fatal("version 3 without what it is for")
	}
}
