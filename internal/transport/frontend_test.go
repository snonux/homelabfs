package transport

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"math"
	"reflect"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
)

func frontendExample() FrontendCall {
	h := record.ControlHeader{Authority: record.Hash{1}, Closure: uid(4), Session: uid(9),
		Sender: record.Launch{Node: uid(2), Incarnation: uid(12)}, Receiver: record.Launch{Node: uid(3), Incarnation: uid(13)}}
	q := fsapi.Command{Operation: fsapi.Write, Mount: uid(5), Object: fsapi.ObjectID{Home: uid(5), Allocation: uid(6)}, Offset: 7, Data: []byte{0, 255, 1}}
	return FrontendCall{Header: h, ID: uid(15), XID: 45, Step: 8, Cred: fsapi.Cred{UID: 5, GID: 6, Groups: []uint32{20, 9, 20}, PID: 1}, Command: q}
}

func frontendExchange(t *testing.T, c FrontendCall, result fsapi.Result) (FrontendReply, FrontendObserved) {
	t.Helper()
	r, err := NewFrontendReply(c, result)
	if err != nil || CheckFrontendReply(c, r) != nil {
		t.Fatalf("reply for %d: %v", c.Command.Operation, err)
	}
	o, err := NewFrontendObserved(r)
	if err != nil || CheckFrontendObserved(r, o) != nil {
		t.Fatalf("observation: %v", err)
	}
	for _, m := range []any{c, r, o} {
		raw, err := EncodeFrontend(m)
		if err != nil {
			t.Fatal(err)
		}
		got, err := DecodeFrontend(raw)
		clear(raw)
		if err != nil || !reflect.DeepEqual(got, m) {
			t.Fatalf("owned %T roundtrip for %d: %v", m, c.Command.Operation, err)
		}
	}
	return r, o
}

func TestFrontendShapes(t *testing.T) {
	c := frontendExample()
	file := c.Command.Object
	attr := fsapi.Attr{Object: file, Kind: fsapi.Regular, Mode: 0600, Nlink: 1, Revision: 1, Size: 10}
	parent := fsapi.ObjectID{Home: file.Home, Allocation: uid(8)}
	create := fsapi.OpenFlags{Access: fsapi.ReadOnly, Create: true, Exclusive: true}
	for _, x := range []struct {
		q fsapi.Command
		r fsapi.Result
	}{
		{c.Command, fsapi.Result{Attr: &attr, Count: 3}},
		{fsapi.Command{Operation: fsapi.Getattr, Object: file}, fsapi.Result{Attr: &attr}},
		{fsapi.Command{Operation: fsapi.Lookup, Parent: parent, Name: "x\xff", Unreferenced: true}, fsapi.Result{Attr: &attr}},
		{fsapi.Command{Operation: fsapi.Create, Parent: parent, Name: "x", Flags: create, Mode: 0644}, fsapi.Result{Attr: &attr}},
		{fsapi.Command{Operation: fsapi.Read, Object: file, Size: frontendRead}, fsapi.Result{Data: []byte{1, 0, 3}, Count: 3}},
		{fsapi.Command{Operation: fsapi.Sync, Object: file, Durability: fsapi.FileDurability}, fsapi.Result{}},
		{fsapi.Command{Operation: fsapi.Sync, Object: parent, Durability: fsapi.DirectoryDurability}, fsapi.Result{}},
	} {
		c.Command = x.q
		c.Command.Mount = file.Home
		frontendExchange(t, c, x.r)
		frontendExchange(t, c, fsapi.Result{Code: fsapi.IO})
	}
}

func TestFrontendBinding(t *testing.T) {
	c := frontendExample()
	attr := fsapi.Attr{Object: c.Command.Object, Kind: fsapi.Regular, Revision: 7, Size: 10}
	r, o := frontendExchange(t, c, fsapi.Result{Attr: &attr, Count: 3})
	attr.Revision++
	if r.Result.Attr.Revision != 7 {
		t.Fatal("reply borrowed attributes")
	}
	for i, change := range []func(*FrontendCall){
		func(q *FrontendCall) { q.Header.Authority[0]++ },
		func(q *FrontendCall) { q.Header.Sender.Incarnation = uid(88) },
		func(q *FrontendCall) { q.Header.Session = uid(77) },
		func(q *FrontendCall) { q.ID = uid(99) },
		func(q *FrontendCall) { q.XID++ },
		func(q *FrontendCall) { q.Step-- },
		func(q *FrontendCall) { q.Cred.Groups = []uint32{20, 9} },
		func(q *FrontendCall) { q.Cred.UID++ },
		func(q *FrontendCall) { q.Command.Data = []byte{1, 255, 1} },
		func(q *FrontendCall) { q.Command.Offset-- },
	} {
		q := c
		change(&q)
		if CheckFrontendReply(q, r) == nil {
			t.Errorf("reply accepted for changed call %d", i)
		}
	}
	r.Result.Attr.Revision++
	if CheckFrontendObserved(r, o) == nil {
		t.Fatal("observation accepted for a different reply")
	}
	for _, bad := range []fsapi.Result{
		{Count: 2, Attr: &attr}, {Attr: &attr, Count: 3, Handle: 3}, {Code: fsapi.IO, Attr: &attr}, {Count: 3}, {Code: 255},
	} {
		if _, err := NewFrontendReply(c, bad); err == nil {
			t.Errorf("write accepted %+v", bad)
		}
	}
}

func TestFrontendRefusals(t *testing.T) {
	for i, change := range []func(*FrontendCall){
		func(q *FrontendCall) { q.Header.Authority = record.Hash{} },
		func(q *FrontendCall) { q.Header.Receiver = q.Header.Sender },
		func(q *FrontendCall) { q.ID = uid(0) },
		func(q *FrontendCall) { q.XID = 0 },
		func(q *FrontendCall) { q.Step = 0 },
		func(q *FrontendCall) { q.Step = 9 },
		func(q *FrontendCall) { q.Cred.Groups = make([]uint32, 17) },
		func(q *FrontendCall) { q.Command.Data = make([]byte, frontendWrite+1) },
		func(q *FrontendCall) { q.Command.Object.Home = uid(7) },
		func(q *FrontendCall) { q.Command.Offset = math.MaxInt64 },
		func(q *FrontendCall) { q.Command.Handle = 6 },
		func(q *FrontendCall) {
			q.Command = fsapi.Command{Operation: fsapi.Open, Mount: uid(5), Object: q.Command.Object}
		},
		func(q *FrontendCall) {
			q.Command = fsapi.Command{Operation: fsapi.Lookup, Mount: uid(5), Parent: q.Command.Object, Name: "held"}
		},
		func(q *FrontendCall) {
			q.Command = fsapi.Command{Operation: fsapi.Create, Mount: uid(5), Parent: q.Command.Object, Name: "file", Flags: fsapi.OpenFlags{Access: fsapi.ReadOnly, Create: true}}
		},
	} {
		q := frontendExample()
		change(&q)
		if _, err := EncodeFrontend(q); err == nil {
			t.Errorf("accepted case %d", i)
		}
	}
}

func TestFrontendStrictBytes(t *testing.T) {
	c := frontendExample()
	r, o := frontendExchange(t, c, fsapi.Result{Code: fsapi.Busy})
	for _, m := range []any{c, r, o} {
		raw, err := EncodeFrontend(m)
		if err != nil {
			t.Fatal(err)
		}
		for i := range raw {
			if _, err := DecodeFrontend(raw[:i]); err == nil {
				t.Fatalf("short %T at %d", m, i)
			}
		}
		raw[11] ^= 1
		if _, err := DecodeFrontend(raw); err == nil {
			t.Fatalf("damaged %T", m)
		}
		raw[11] ^= 1
		b := append(bytes.Clone(raw[:len(raw)-4]), 0)
		b = binary.BigEndian.AppendUint32(b, crc32.Checksum(b, crc32.MakeTable(crc32.Castagnoli)))
		if _, err := DecodeFrontend(b); err == nil {
			t.Fatalf("trailing byte %T", m)
		}
	}
}

func TestFrontendNoncanonical(t *testing.T) {
	raw, err := EncodeFrontend(frontendExample())
	if err != nil {
		t.Fatal(err)
	}
	start := len(frontendMagic) + binary.Size(frontendPrefix{})
	var body frontendCallBody
	n, err := binary.Decode(raw[start:], binary.BigEndian, &body)
	if err != nil {
		t.Fatal(err)
	}
	for i, change := range []func(*frontendCallBody){
		func(p *frontendCallBody) { p.DataBytes = math.MaxUint32 },
		func(p *frontendCallBody) { p.GroupCount = 17 },
		func(p *frontendCallBody) { p.Groups[15] = 1 },
		func(p *frontendCallBody) { p.Step = 9 },
		func(p *frontendCallBody) { p.Access = fsapi.WriteOnly },
		func(p *frontendCallBody) { p.NameBytes, p.DataBytes = 1, 2 },
	} {
		changed := body
		change(&changed)
		b := bytes.Clone(raw[:len(raw)-4])
		if _, err := binary.Encode(b[start:start+n], binary.BigEndian, changed); err != nil {
			t.Fatal(err)
		}
		b = binary.BigEndian.AppendUint32(b, crc32.Checksum(b, crc32.MakeTable(crc32.Castagnoli)))
		if _, err := DecodeFrontend(b); err == nil {
			t.Errorf("decoded invalid body %d with valid checksum", i)
		}
	}
}

func TestFrontendEnvelope(t *testing.T) {
	c := frontendExample()
	h := c.Header
	body, err := EncodeFrontend(c)
	if err != nil {
		t.Fatal(err)
	}
	f := Frame{Kind: Frontend, Class: Control, Session: h.Session, Connection: uid(19), Correlation: c.ID, Binding: h.Closure, Body: body,
		Source: h.Sender.Node, SourceIncarnation: h.Sender.Incarnation, Destination: h.Receiver.Node, DestinationIncarnation: h.Receiver.Incarnation}
	capability := NormalCapability{3, 3, 3, 3, 67}
	wire, err := EncodeNormalFrame(f, MaxMessage, capability)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = DecodeNormalFrame(wire, MaxMessage, capability); err != nil {
		t.Fatal(err)
	}
	for _, features := range []uint64{1, 3, 7, 15, 18, 34} {
		other := NormalCapability{3, 3, 3, 3, features}
		if _, err := EncodeNormalFrame(f, MaxMessage, other); err == nil {
			t.Errorf("encoded on %d", features)
		}
		if _, err := DecodeNormalFrame(wire, MaxMessage, other); err == nil {
			t.Errorf("decoded on %d", features)
		}
	}
	for _, offset := range []int{13, 14, 16, 48, 64, 80, 96, 112, 128} {
		b := bytes.Clone(wire)
		b[offset] ^= 1
		if _, err := DecodeNormalFrame(b, MaxMessage, capability); err == nil {
			t.Errorf("accepted change at %d", offset)
		}
	}
	for _, v := range append(transactionPayloads(), record.OrderKnown{Order: uid(7)}) {
		m, _ := controlFrame(t, NormalControl, Live, v)
		if _, err := EncodeNormalFrame(m, MaxMessage, capability); err == nil {
			t.Errorf("accepted %T", v)
		}
	}
}

func TestFrontendManifest(t *testing.T) {
	on := NormalCapability{3, 3, 3, 3, FrontendFeatures}
	order := NormalCapability{3, 3, 3, 3, OrderFrontendFeatures}
	for _, offer := range []NormalCapability{runtimeCapability, on, order} {
		descriptor, err := EncodeNormalCapability(offer)
		if err != nil {
			t.Fatal(err)
		}
		m := record.SessionManifest{Capability: [24]byte(descriptor), Roles: 1, CreditMessages: 1, CreditBytes: 1024, CreditOperations: 1}
		f, _ := controlFrame(t, NormalControl, Control, m)
		for _, session := range []NormalCapability{runtimeCapability, on, order} {
			if _, err := EncodeNormalFrame(f, MaxMessage, session); (err == nil) != (offer == session) {
				t.Fatalf("manifest %d on %d: %v", offer.Features, session.Features, err)
			}
		}
	}
}

// Beside the one order a session has its messages, those of transactions and the frontend's, and nothing of a takeover.
func TestFrontendBesideTheOneOrder(t *testing.T) {
	capability := NormalCapability{3, 3, 3, 3, OrderFrontendFeatures}
	raw, err := EncodeFrontend(frontendExample())
	if err != nil {
		t.Fatal(err)
	}
	h := frontendExample().Header
	f := Frame{Kind: Frontend, Class: Control, Session: h.Session, Connection: uid(8), Source: h.Sender.Node, SourceIncarnation: h.Sender.Incarnation,
		Destination: h.Receiver.Node, DestinationIncarnation: h.Receiver.Incarnation, Correlation: frontendExample().ID, Binding: h.Closure, Body: raw}
	for _, c := range []NormalCapability{capability, {3, 3, 3, 3, 15}} {
		if _, err := EncodeNormalFrame(f, MaxMessage, c); (err == nil) != (c == capability) {
			t.Errorf("a call with features %d: %v", c.Features, err)
		}
	}
	for _, v := range append(transactionPayloads(), record.OrderKnown{Order: uid(7)}) {
		m, _ := controlFrame(t, NormalControl, Live, v)
		wire, err := EncodeNormalFrame(m, MaxMessage, capability)
		if err == nil {
			_, err = DecodeNormalFrame(wire, MaxMessage, capability)
		}
		if err != nil {
			t.Errorf("%T: %v", v, err)
		}
	}
	if _, err := EncodeNormalCapability(NormalCapability{3, 3, 3, 3, OrderFrontendFeatures | 16}); err == nil {
		t.Error("with a takeover")
	}
}

// Prove that the endpoint invokes the normal authorizer on this distinct
// tag, including for the final observation.
type frontendDeny struct{ *negotiator }

func (d frontendDeny) Check(_ cluster.Identity, f Frame, _ Direction) error {
	if f.Kind == Frontend {
		m, err := DecodeFrontendFrame(f)
		if _, observed := m.(FrontendObserved); err != nil || observed {
			return errFrontend
		}
	}
	return nil
}

func TestFrontendSession(t *testing.T) {
	for _, deny := range []bool{false, true} {
		x, y := normalConfig(t, 2, FrontendFeatures), normalConfig(t, 3, FrontendFeatures)
		if deny {
			x.Authorizer = frontendDeny{x.Authorizer.(*negotiator)}
		}
		a, b := connect(t, endpoint(t, x), endpoint(t, y), Control)
		c := frontendExample()
		c.Header.Session = a.Info().Session
		r, o := frontendExchange(t, c, fsapi.Result{Code: fsapi.IO})
		ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
		t.Cleanup(cancel)
		for _, step := range []struct {
			from, to *Conn
			body     any
		}{{a, b, c}, {b, a, r}, {a, b, o}} {
			raw, err := EncodeFrontend(step.body)
			if err != nil {
				t.Fatal(err)
			}
			err = step.from.Send(ctx, Frontend, c.Header.Closure, c.ID, raw)
			if _, last := step.body.(FrontendObserved); deny && last {
				if !errors.Is(err, errFrontend) {
					t.Fatal("bypassed authorizer")
				}
				break
			}
			if err != nil {
				t.Fatal(err)
			}
			f, err := step.to.Receive(ctx)
			if err != nil {
				t.Fatal(err)
			}
			got, err := DecodeFrontendFrame(f)
			if err != nil || !reflect.DeepEqual(got, step.body) {
				t.Fatalf("step %T: %v", step.body, err)
			}
		}
	}
}
