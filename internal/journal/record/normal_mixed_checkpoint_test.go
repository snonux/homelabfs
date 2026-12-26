package record

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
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
