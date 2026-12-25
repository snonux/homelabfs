package transport

import (
	"bytes"
	"encoding/binary"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

var runtimeCapability = NormalCapability{3, 3, 3, 3, 3}

func controlFrame(t *testing.T, kind Kind, class Class, payload any) (Frame, []byte) {
	t.Helper()
	header := record.ControlHeader{Authority: record.Hash{1}, Closure: uid(20), Sender: record.Launch{Node: uid(12), Incarnation: uid(13)}, Receiver: record.Launch{Node: uid(14), Incarnation: uid(15)}, Session: uid(10)}
	body, err := record.EncodeControl(record.NormalControl{Header: header, Payload: payload})
	if err != nil {
		t.Fatal(err)
	}
	return Frame{Kind: kind, Class: class, Session: uid(10), Connection: uid(11), Source: uid(12), SourceIncarnation: uid(13), Destination: uid(14), DestinationIncarnation: uid(15), Correlation: uid(16), Binding: uid(17), Body: body}, body
}

func TestNormalControlCarriage(t *testing.T) {
	f, body := controlFrame(t, NormalControl, Live, record.Cancel{Operation: uid(30)})
	wire, err := EncodeNormalFrame(f, 4096, runtimeCapability)
	if err != nil {
		t.Fatal(err)
	}
	if binary.BigEndian.Uint16(wire[8:]) != 3 || binary.BigEndian.Uint16(wire[12:]) != 22 {
		t.Fatal("control envelope version/tag")
	}
	if _, err := Decode(wire, 4096); err == nil {
		t.Fatal("1.0 decoder accepted tag 22")
	}
	got, err := DecodeNormalFrame(wire, 4096, runtimeCapability)
	if err != nil {
		t.Fatal(err)
	}
	if got.Kind != NormalControl || !bytes.Equal(got.Body, body) {
		t.Fatal("control frame changed")
	}
	if _, err := EncodeNormalFrame(f, 4096, NormalCapability{3, 3, 3, 3, 1}); err == nil {
		t.Fatal("representation-only capability carried control")
	}
	if _, err := DecodeNormalFrame(wire, 4096, NormalCapability{3, 3, 3, 3, 1}); err == nil {
		t.Fatal("representation-only capability decoded control")
	}
	v1 := bytes.Clone(wire)
	binary.BigEndian.PutUint16(v1[8:], 1)
	if _, err := DecodeNormalFrame(v1, 4096, runtimeCapability); err == nil {
		t.Fatal("1.0 envelope with tag 22 accepted")
	}
	manifest, _ := controlFrame(t, NormalControl, Control, record.SessionReady{Local: record.Hash{1}, Peer: record.Hash{2}})
	if _, err := EncodeNormalFrame(manifest, 4096, runtimeCapability); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name   string
		mutate func(*Frame)
	}{
		{"live kind on control class", func(f *Frame) { f.Class = Control }},
		{"live kind on bulk class", func(f *Frame) { f.Class = Bulk }},
		{"other session", func(f *Frame) { f.Session = uid(40) }},
		{"other sender incarnation", func(f *Frame) { f.SourceIncarnation = uid(40) }},
		{"other receiver", func(f *Frame) { f.Destination = uid(40) }},
		{"unbound", func(f *Frame) { f.Binding = uid(0) }},
		{"record body", func(f *Frame) {
			s := record.OriginStream{Cluster: uid(1), Volume: uid(2), Generation: uid(3), Configuration: uid(4), Epoch: 1, Origin: uid(5), Journal: uid(6)}
			f.Body, _ = record.EncodeNormal(record.NormalRecord{Stream: s, Sequence: 1, Operation: uid(7), Creator: record.Launch{Node: uid(5), Incarnation: uid(8)}, Payload: record.OriginOpen{Segment: uid(9), MaximumBytes: 1024}})
		}},
		{"control body as data", func(f *Frame) { f.Kind = Data }},
	} {
		t.Run(test.name, func(t *testing.T) {
			bad := f
			test.mutate(&bad)
			if _, err := EncodeNormalFrame(bad, 4096, runtimeCapability); err == nil {
				t.Fatal("bad control carriage encoded")
			}
		})
	}
	ready, _ := controlFrame(t, NormalControl, Live, record.SessionReady{Local: record.Hash{1}, Peer: record.Hash{2}})
	if _, err := EncodeNormalFrame(ready, 4096, runtimeCapability); err == nil {
		t.Fatal("control-class kind encoded on live class")
	}
	// Decoder independently re-checks the binding of hand-built bytes.
	moved := bytes.Clone(wire)
	other := uid(41)
	copy(moved[16:32], other[:])
	if _, err := DecodeNormalFrame(moved, 4096, runtimeCapability); err == nil {
		t.Fatal("decoder accepted control header for another session")
	}
}

func TestNormalGreetingCarriesRuntimeCapability(t *testing.T) {
	g := NormalGreeting{Revision: 1, Limits: Limits{Message: 4096, Queue: 4, Bytes: 1 << 20, Operations: 2}, Cluster: uid(1), Capability: runtimeCapability}
	body, err := EncodeNormalGreeting(g)
	if err != nil {
		t.Fatal(err)
	}
	if len(body) != 72 || binary.BigEndian.Uint16(body) != 3 || !bytes.Equal(body[48:56], []byte("HFSNCAP\x00")) {
		t.Fatalf("normal greeting layout %x", body)
	}
	back, err := DecodeNormalGreeting(body)
	if err != nil || back != g {
		t.Fatalf("normal greeting roundtrip: %v", err)
	}
	if _, err := decodeGreeting(body[:48]); err == nil {
		t.Fatal("1.0 greeting decoder accepted journal 3.0")
	}
	f := Frame{Kind: Hello, Class: Control, Connection: uid(11), Source: uid(12), SourceIncarnation: uid(13), Destination: uid(14), Correlation: uid(16), Body: body}
	wire, err := EncodeNormalFrame(f, 4096, runtimeCapability)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := DecodeNormalFrame(wire, 4096, runtimeCapability); err != nil || got.Kind != Hello {
		t.Fatalf("normal HELLO roundtrip: %v", err)
	}
	if _, err := EncodeNormalFrame(f, 4096, NormalCapability{3, 3, 3, 3, 1}); err == nil {
		t.Fatal("representation-only capability negotiated a runtime HELLO")
	}
	for _, mutate := range []func([]byte){
		func(b []byte) { binary.BigEndian.PutUint16(b, 1) },
		func(b []byte) { binary.BigEndian.PutUint16(b[2:], 1) },
		func(b []byte) { b[71] = 1 },
		func(b []byte) { b[71] = 5 },  // transactions without control
		func(b []byte) { b[71] = 11 }, // the order without transactions
		func(b []byte) { b[71] = 31 },
		func(b []byte) { b[48] = 'X' },
	} {
		bad := bytes.Clone(body)
		mutate(bad)
		if _, err := DecodeNormalGreeting(bad); err == nil {
			t.Fatalf("bad normal greeting accepted %x", bad)
		}
	}
	small := g
	small.Limits.Message = HeaderSize + helloSize // admits a 1.0 HELLO, not this one
	if _, err := EncodeNormalGreeting(small); err == nil {
		t.Fatal("limits that cannot carry the 216-byte normal HELLO accepted")
	}
	small.Limits.Message = HeaderSize + normalGreetingSize
	if _, err := EncodeNormalGreeting(small); err != nil {
		t.Fatal("exact normal HELLO limit rejected:", err)
	}
	if _, err := DecodeNormalGreeting(append(bytes.Clone(body), 0)); err == nil {
		t.Fatal("trailing greeting byte accepted")
	}
	f.Body = encodeGreeting(greeting{revision: 1, limits: g.Limits, cluster: uid(1)})
	if _, err := EncodeNormalFrame(f, 4096, runtimeCapability); err == nil {
		t.Fatal("1.0 greeting body carried in a normal HELLO")
	}
}
