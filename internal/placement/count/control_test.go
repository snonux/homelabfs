package count

import (
	"bytes"
	"encoding/binary"
	"hash/crc32"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// The control codec carries a summary's exact frame: it reads the header,
// keeps the body opaque and encodes the same bytes again.
func TestSummaryIsAControlBody(t *testing.T) {
	c := newCounter(t, launchB, 100, Config{})
	chargeOne(t, c, domainB, 1, 102, volA)
	frame, s := summarize(t, c, launchB, 104)
	got, err := record.DecodeControl(frame)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := got.Payload.(record.PlacementSummary); !ok || got.Header != s.Header || record.ControlPlacementSummaryKind != SummaryKind {
		t.Fatalf("decoded %T, header %+v", got.Payload, got.Header)
	}
	again, err := record.EncodeControl(got)
	if err != nil || !bytes.Equal(again, frame) {
		t.Fatalf("encoded differently: %v", err)
	}
	before := bytes.Clone(got.Payload.(record.PlacementSummary))
	clear(frame)
	if !bytes.Equal(got.Payload.(record.PlacementSummary), before) {
		t.Fatal("the payload aliases the frame")
	}
	// A's own summary is taken in process and never travels.
	own, _ := summarize(t, newCounter(t, launchA, 100, Config{}), launchA, 104)
	if _, err := record.DecodeControl(own); err == nil {
		t.Fatal("an in-process summary decoded as a control body")
	}
	if _, err := record.EncodeControl(record.NormalControl{Header: s.Header, Payload: record.PlacementSummary(nil)}); err == nil {
		t.Fatal("an empty summary encoded")
	}
}

// The kinds between the known ones stay unknown.
func TestNeighbourControlKindsStayUnknown(t *testing.T) {
	frame, _ := summarize(t, newCounter(t, launchB, 100, Config{}), launchB, 104)
	for _, kind := range []uint16{12, 19, 21, 22} {
		b := bytes.Clone(frame)
		binary.BigEndian.PutUint16(b[12:], kind)
		binary.BigEndian.PutUint32(b[len(b)-4:], crc32.Checksum(b[:len(b)-4], castagnoli))
		if _, err := record.DecodeControl(b); err == nil {
			t.Fatalf("kind %d decoded", kind)
		}
	}
}
