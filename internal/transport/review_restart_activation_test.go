package transport

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func TestReviewOrderedReplicaEnvelope(t *testing.T) {
	capability := NormalCapability{3, 3, 3, 3, RestartFeatures}
	f := Frame{Class: Control, Session: uid(1), Connection: uid(2), Source: uid(3), SourceIncarnation: uid(4),
		Destination: uid(5), DestinationIncarnation: uid(6), Correlation: uid(1), Binding: uid(7)}
	hash := bytes.Repeat([]byte{7}, 32)
	seal := append(bytes.Clone(hash), RestartSeal)
	activation := append(bytes.Clone(hash), RestartActivate)
	const limit = 128 << 10
	check := func(kind Kind, body []byte, accept bool) {
		t.Helper()
		f.Kind, f.Body = kind, body
		wire, err := EncodeNormalFrame(f, limit, capability)
		if (err == nil) != accept {
			t.Fatalf("kind %v, %d bytes, want accepted %t: %v", kind, len(body), accept, err)
		}
		if !accept {
			return
		}
		got, err := DecodeNormalFrame(wire, limit, capability)
		if err != nil || got.Kind != f.Kind || got.Correlation != f.Session || got.Binding != f.Binding || !bytes.Equal(got.Body, body) {
			t.Fatalf("round trip of kind %v, %d bytes: %v", kind, len(body), err)
		}
	}
	for _, k := range []Kind{Status, StatusReply} {
		for _, size := range []int{31, 32, 33} {
			check(k, append(bytes.Clone(activation), make([]byte, size)...), size == 32)
		}
		check(k, append(bytes.Clone(hash), 3), false)
	}
	body := append(binary.BigEndian.AppendUint32(bytes.Clone(seal), 1), 2, 3)
	check(Status, body, true)
	check(Status, body[:len(body)-1], false)
	check(StatusReply, body, true)
	body = append(body, make([]byte, (64<<10)-len(body))...)
	check(Status, body, true)
	check(StatusReply, append(body, 0), false)
	f.Correlation = uid(8)
	check(Status, body, false)
}
