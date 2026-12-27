package transport

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"hash/crc32"
	"math"
	"reflect"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// Spell out the layout without the codec's structs, including the header
// order, the implicit guarded flags and the last supplementary group.
func reviewWirePrefix(tag byte, h record.ControlHeader, id fsapi.UUID) []byte {
	b := append([]byte("HFSNFWD1"), tag)
	b = append(b, h.Authority[:]...)
	for _, field := range []fsapi.UUID{h.Closure, h.Sender.Node, h.Sender.Incarnation, h.Receiver.Node, h.Receiver.Incarnation, h.Session, id} {
		b = append(b, field[:]...)
	}
	return b
}

func reviewWireBytes(t *testing.T, want any, body []byte) []byte {
	t.Helper()
	raw := binary.BigEndian.AppendUint32(body, crc32.Checksum(body, crc32.MakeTable(crc32.Castagnoli)))
	if got, err := EncodeFrontend(want); err != nil || !bytes.Equal(got, raw) {
		t.Fatalf("%T layout differs from the independent encoding: %v", want, err)
	}
	if got, err := DecodeFrontend(raw); err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("%T fields changed: %+v %v", want, got, err)
	}
	return raw
}

func TestReviewM1WireGuarded(t *testing.T) {
	call := frontendExample()
	call.XID, call.Step = math.MaxUint32, 1
	call.Cred = fsapi.Cred{UID: 0xfedcba98, GID: 0xabcd1234, PID: 0xf0022033,
		Groups: []uint32{1, 0, 4, 1, 5, 9, 2, 6, 5, 3, 5, 8, 9, 7, 9, math.MaxUint32}}
	q := fsapi.Command{Mount: uid(80), Parent: fsapi.ObjectID{Home: uid(80), Allocation: uid(81)},
		Operation: fsapi.Create, Mode: 0o6754, Umask: 0o027, Name: strings.Repeat("x", 254) + "\xff",
		Flags: fsapi.OpenFlags{Access: fsapi.ReadWrite, Create: true, Exclusive: true}}
	call.Command = q
	b := reviewWirePrefix(1, call.Header, call.ID)
	for _, u := range []uint32{call.XID, call.Step, call.Cred.UID, call.Cred.GID, call.Cred.PID} {
		b = binary.BigEndian.AppendUint32(b, u)
	}
	b = append(b, 16)
	for _, group := range call.Cred.Groups {
		b = binary.BigEndian.AppendUint32(b, group)
	}
	b = append(b, 3) // CREATE
	b = append(b, q.Mount[:]...)
	b = append(b, make([]byte, 32)...) // no file ID yet
	b = append(b, q.Parent.Home[:]...)
	b = append(b, q.Parent.Allocation[:]...)
	b = append(b, 3) // read-write
	b = binary.BigEndian.AppendUint16(b, q.Mode)
	b = binary.BigEndian.AppendUint16(b, q.Umask)
	b = append(b, make([]byte, 17)...) // offset, size, durability
	b = append(b, 255, 0, 0, 0, 0)
	raw := reviewWireBytes(t, call, append(b, q.Name...))
	reviewWireCreated(t, call, raw)
}

func reviewWireCreated(t *testing.T, call FrontendCall, raw []byte) {
	t.Helper()
	a := fsapi.Attr{Object: fsapi.ObjectID{Home: call.Command.Mount, Allocation: uid(82)}, Kind: fsapi.Regular,
		UID: call.Cred.UID, GID: call.Cred.GID, Mode: 0o6750, Nlink: 1, Revision: 1<<62 + 3,
		Atime: fsapi.Timestamp{Seconds: -2, Nanoseconds: 999999999}, Mtime: fsapi.Timestamp{Seconds: 1 << 40, Nanoseconds: 31},
		Ctime: fsapi.Timestamp{Seconds: 456, Nanoseconds: 789}}
	h := call.Header
	h.Sender, h.Receiver = h.Receiver, h.Sender
	reply := FrontendReply{Header: h, ID: call.ID, Call: sha256.Sum256(raw), Operation: fsapi.Create, Result: fsapi.Result{Attr: &a}}
	b := reviewWirePrefix(2, h, call.ID)
	b = append(b, reply.Call[:]...)
	b = append(b, 3, 0) // CREATE, OK
	b = binary.BigEndian.AppendUint64(b, 0)
	b = append(b, a.Object.Home[:]...)
	b = append(b, a.Object.Allocation[:]...)
	b = append(b, 1) // regular
	b = binary.BigEndian.AppendUint32(b, a.UID)
	b = binary.BigEndian.AppendUint32(b, a.GID)
	b = binary.BigEndian.AppendUint16(b, a.Mode)
	for _, u := range []uint64{0, a.Nlink, a.Revision} {
		b = binary.BigEndian.AppendUint64(b, u)
	}
	for _, ts := range []fsapi.Timestamp{a.Atime, a.Mtime, a.Ctime} {
		b = binary.BigEndian.AppendUint64(b, uint64(ts.Seconds))
		b = binary.BigEndian.AppendUint32(b, ts.Nanoseconds)
	}
	wire := reviewWireBytes(t, reply, binary.BigEndian.AppendUint32(b, 0))
	if err := CheckFrontendReply(call, reply); err != nil {
		t.Fatal(err)
	}
	o := FrontendObserved{Header: call.Header, ID: call.ID, Reply: sha256.Sum256(wire)}
	reviewWireBytes(t, o, append(reviewWirePrefix(3, o.Header, o.ID), o.Reply[:]...))
	if err := CheckFrontendObserved(reply, o); err != nil {
		t.Fatal(err)
	}
}

func TestReviewM1WireBaseTraffic(t *testing.T) {
	checked, _ := controlFrame(t, NormalControl, Control, record.EarlierDataChecked{Rule: 1})
	stage, _ := controlFrame(t, NormalControl, Bulk, record.StageRequest{Checkpoint: record.Hash{7}, Part: 1, Count: 3})
	cancel, _ := controlFrame(t, NormalControl, Live, record.Cancel{Operation: uid(30)})
	data := stage
	data.Kind = Data
	stream := record.OriginStream{Cluster: uid(31), Volume: uid(32), Generation: uid(33), Configuration: uid(34),
		Epoch: 1, Origin: uid(35), Journal: uid(36)}
	var err error
	data.Body, err = record.EncodeNormal(record.NormalRecord{Stream: stream, Sequence: 1, Operation: uid(37),
		Creator: record.Launch{Node: stream.Origin, Incarnation: uid(38)}, Payload: record.OriginOpen{Segment: uid(39), MaximumBytes: 4096}})
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range []Frame{checked, stage, cancel, data} {
		base, err := EncodeNormalFrame(f, MaxMessage, runtimeCapability)
		if err != nil {
			t.Fatal(err)
		}
		for _, features := range []uint64{7, 15, 67} {
			capability := NormalCapability{3, 3, 3, 3, features}
			got, err := DecodeNormalFrame(base, MaxMessage, capability)
			if err != nil || !reflect.DeepEqual(got, f) {
				t.Fatalf("features %d changed kind %d class %d: %v", features, f.Kind, f.Class, err)
			}
			if encoded, err := EncodeNormalFrame(got, MaxMessage, capability); err != nil || !bytes.Equal(base, encoded) {
				t.Fatalf("features %d changed the existing frame bytes: %v", features, err)
			}
		}
	}
}

func TestReviewM1WireCompletion(t *testing.T) {
	c := frontendExample()
	c.Command = fsapi.Command{Operation: fsapi.Read, Mount: c.Command.Mount,
		Object: c.Command.Object, Offset: math.MaxInt64 - 65536, Size: 65536}
	data := bytes.Repeat([]byte{0, 0x7f, 0x80, 0xff}, 16384)
	reply, err := NewFrontendReply(c, fsapi.Result{Data: data, Count: int64(len(data))})
	if err != nil {
		t.Fatal(err)
	}
	data[0]++
	body, err := EncodeFrontend(reply)
	if err != nil || len(body) != 153+32+1+1+8+103+4+65536+4 {
		t.Fatalf("maximum READ layout %d: %v", len(body), err)
	}
	m, err := DecodeFrontend(body)
	if err != nil {
		t.Fatal(err)
	}
	r := m.(FrontendReply)
	if err := CheckFrontendReply(c, r); err != nil || r.Result.Data[0] != 0 || !bytes.Equal(r.Result.Data[1:], data[1:]) {
		t.Fatalf("maximum READ changed: %v", err)
	}
	o, err := NewFrontendObserved(r)
	if err != nil {
		t.Fatal(err)
	}
	// The receipt goes A to C. Its echo must travel back under C's
	// envelope with the same call ID and reply digest.
	echo := o
	echo.Header = r.Header
	for _, step := range []FrontendObserved{o, echo} {
		reviewWireObserved(t, step)
	}
	if CheckFrontendObserved(r, echo) == nil {
		t.Fatal("echo counted as the caller's receipt")
	}
}

func reviewWireObserved(t *testing.T, o FrontendObserved) {
	t.Helper()
	h := o.Header
	b, err := EncodeFrontend(o)
	if err != nil {
		t.Fatal(err)
	}
	f := Frame{Kind: 23, Class: Control, Connection: uid(60), Session: h.Session, Correlation: o.ID, Binding: h.Closure,
		Source: h.Sender.Node, SourceIncarnation: h.Sender.Incarnation, Destination: h.Receiver.Node,
		DestinationIncarnation: h.Receiver.Incarnation, Body: b}
	capability := NormalCapability{3, 3, 3, 3, 67}
	wire, err := EncodeNormalFrame(f, MaxMessage, capability)
	if err != nil {
		t.Fatal(err)
	}
	frame, err := DecodeNormalFrame(wire, MaxMessage, capability)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := DecodeFrontendFrame(frame); err != nil || got != o {
		t.Fatalf("observation changed: %v %v", got, err)
	}
}
