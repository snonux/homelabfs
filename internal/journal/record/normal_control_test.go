package record

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"hash/crc32"
	"testing"
)

// controlFixture is one consistent O->A exchange under normalFixture's authority.
type controlFixture struct {
	g                       NormalGrant
	oa, ao                  ControlHeader
	grant, result, accepted NormalRef
	selected, visible       SelectedRef
	capability              [24]byte
}

func newControlFixture(t testing.TB) controlFixture {
	t.Helper()
	g := normalFixture(t)
	f := controlFixture{g: g}
	f.oa = ControlHeader{Authority: g.Slot.Authority, Closure: g.Authority.Closure, Sender: g.OriginLaunch, Receiver: g.Authority.Sequencer, Session: fixtureUUID(0xc0)}
	f.ao = ControlHeader{Authority: g.Slot.Authority, Closure: g.Authority.Closure, Sender: g.Authority.Sequencer, Receiver: g.OriginLaunch, Session: fixtureUUID(0xc0)}
	a := g.Origin
	a.Origin, a.Journal = g.Authority.Sequencer.Node, fixtureUUID(0xb0)
	f.grant = NormalRef{Stream: a, Sequence: 1, Creator: g.Authority.Sequencer, Kind: NormalGrantKind, SHA256: sha256.Sum256([]byte("grant"))}
	f.result = NormalRef{Stream: g.Origin, Sequence: 4, Creator: g.OriginLaunch, Kind: NormalResultKind, SHA256: sha256.Sum256([]byte("result"))}
	f.accepted = NormalRef{Stream: a, Sequence: 3, Creator: g.Authority.Sequencer, Kind: NormalAcceptanceKind, SHA256: sha256.Sum256([]byte("accept"))}
	cert := NormalRef{Stream: a, Sequence: 2, Creator: g.Authority.Sequencer, Kind: NormalSelectionKind, SHA256: sha256.Sum256([]byte("selection"))}
	f.selected = SelectedRef{Slot: g.Slot, Certificate: cert}
	f.visible = f.selected
	copy(f.capability[:], "HFSNCAP\x00\x00\x03\x00\x03\x00\x03\x00\x03\x00\x00\x00\x00\x00\x00\x00\x03")
	return f
}

func (f controlFixture) request() Request {
	d := fixtureDocument()
	internal := *d.Internal
	internal.Intent.SelectedMetadata = nil
	d.Internal = &internal
	return Request{Operation: f.g.Operation, Origin: f.g.Origin, Document: d, Credentials: f.g.Credentials}
}

// foreignResult is a result ref in a third node's stream, not O's.
func (f controlFixture) foreignResult() NormalRef {
	r := f.result
	r.Stream.Origin, r.Creator = fixtureUUID(0x88), Launch{fixtureUUID(0x88), fixtureUUID(0x89)}
	return r
}

// otherAuthority is the A->O header under a different installed authority.
func (f controlFixture) otherAuthority() ControlHeader {
	h := f.ao
	h.Authority = sha256.Sum256([]byte("other authority"))
	return h
}

// staleGrant is a grant ref created by an earlier incarnation of A's node.
func (f controlFixture) staleGrant() NormalRef {
	g := f.grant
	g.Creator.Incarnation = fixtureUUID(0x56)
	return g
}

// foreignCreator is a ref whose creator node is not its stream origin.
func (f controlFixture) foreignCreator() NormalRef {
	r := f.result
	r.Creator = f.g.Authority.Sequencer
	return r
}

func (f controlFixture) crossHomeCreate() Request {
	q := f.request()
	internal := *q.Document.Internal
	object := fixtureObject()
	object.Home = fixtureUUID(0x99)
	internal.Intent = Intent{Kind: 1, Arguments: Create{Parent: fixtureParent(), Name: "x", Object: object, RequestedMode: 0644}}
	q.Document.Internal = &internal
	return q
}

func (f controlFixture) manifest() SessionManifest {
	return SessionManifest{Capability: f.capability, Roles: 1 | 16, Selected: &f.selected, Visible: &f.visible, Unresolved: []NormalRef{f.grant}, Retained: []NormalRef{}, CreditMessages: 4, CreditBytes: MaxFrame, CreditOperations: 1}
}

func (f controlFixture) read() ReadRequest {
	name := "file"
	return ReadRequest{Read: fixtureUUID(0xd0), Volume: f.g.Origin.Volume, View: fixtureUUID(0x88), Credentials: f.g.Credentials, Kind: 1, Object: fixtureParent(), Name: &name, AtLeast: &f.selected}
}

// kindRead is a valid request of a kind that uses no optional field.
func (f controlFixture) kindRead(kind uint16) ReadRequest {
	v := f.read()
	v.Kind, v.Name = kind, nil
	return v
}

func (f controlFixture) all() []NormalControl {
	terminal := ResultObservation{Grant: f.grant, State: 3, Result: &f.result}
	attr := fixtureMetadata(4, 1, 1000, 0644, 5, 1)
	object := fixtureObject()
	return []NormalControl{
		{f.oa, f.manifest()},
		{f.oa, SessionReady{Local: sha256.Sum256([]byte("l")), Peer: sha256.Sum256([]byte("p"))}},
		{f.oa, f.request()},
		{f.ao, RequestReply{Operation: f.g.Operation, State: 3, Grant: &f.grant, Observation: &terminal, Result: &f.g.Result}},
		{f.oa, Cancel{Operation: f.g.Operation}},
		{f.ao, CancelReply{Operation: f.g.Operation, State: 2, Grant: &f.grant}},
		{f.oa, Durable{Stream: f.g.Origin, Through: 4, Last: f.result}},
		{f.ao, Published{Grant: f.grant, Selected: f.selected, Result: f.result, Visible: f.visible, Generation: 1}},
		{f.oa, f.read()},
		{f.ao, ReadReply{Read: fixtureUUID(0xd0), Cut: f.selected, Generation: 1, Object: &object, Attr: &attr}},
	}
}

func TestControlRoundTripEveryKind(t *testing.T) {
	f := newControlFixture(t)
	for i, c := range f.all() {
		b, err := EncodeControl(c)
		if err != nil {
			t.Fatalf("kind %d: %v", i+1, err)
		}
		if !bytes.Equal(b[:8], []byte("HFSNCTL\x00")) || binary.BigEndian.Uint16(b[12:]) != uint16(i+1) {
			t.Fatalf("kind %d: wrong envelope", i+1)
		}
		back, err := DecodeControl(b)
		if err != nil {
			t.Fatalf("kind %d decode: %v", i+1, err)
		}
		again, err := EncodeControl(back)
		if err != nil || !bytes.Equal(b, again) {
			t.Fatalf("kind %d noncanonical roundtrip: %v", i+1, err)
		}
		if _, err := DecodeNormal(b); err == nil {
			t.Fatalf("kind %d: record reader accepted control bytes", i+1)
		}
	}
	open, err := EncodeNormal(normalRecord(f.g, true, 1, OriginOpen{Segment: fixtureUUID(1), MaximumBytes: 1024}))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := DecodeControl(open); err == nil {
		t.Fatal("control reader accepted record bytes")
	}
	if _, err := EncodeControl(NormalControl{f.oa, f.g}); err == nil {
		t.Fatal("record payload encoded as control")
	}
	public := f.request()
	public.Document = RequestDocument{Class: 1, Original: &OriginalRequest{Version: 1, ID: fixtureRequestID(), Operation: 1, Source: Endpoint{Volume: f.g.Origin.Volume, View: fixtureUUID(1), Components: []string{"a"}}, Destination: Endpoint{Volume: f.g.Origin.Volume, View: fixtureUUID(1), Components: []string{"b"}}, Replacement: 1}}
	if _, err := EncodeControl(NormalControl{f.oa, public}); err != nil {
		t.Fatal("class 1 request must encode so A can answer UNSUPPORTED:", err)
	}
	sameHome := f.crossHomeCreate()
	create := sameHome.Document.Internal.Intent.Arguments.(Create)
	create.Object = fixtureObject()
	sameHome.Document.Internal.Intent.Arguments = create
	if _, err := EncodeControl(NormalControl{f.oa, sameHome}); err != nil {
		t.Fatal("same-home create request rejected:", err)
	}
	access := f.read()
	access.Kind, access.Name, access.Mask = 5, nil, 4
	if _, err := EncodeControl(NormalControl{f.oa, access}); err != nil {
		t.Fatal("ACCESS request rejected:", err)
	}
}

func TestControlIndependentLiteralDurable(t *testing.T) {
	b := golden(t, "normal3_control_durable")
	h := sha256.Sum256(b)
	if len(b) != 446 || hex.EncodeToString(h[:]) != "38340798280955b502a04ac1306f52dddcba3c03ebb24819cfaded118bafc672" {
		t.Fatalf("control literal changed: %d %x", len(b), h)
	}
	s := OriginStream{fixtureUUID(1), fixtureUUID(2), fixtureUUID(3), fixtureUUID(4), 7, fixtureUUID(5), fixtureUUID(6)}
	o, a := Launch{fixtureUUID(5), fixtureUUID(8)}, Launch{fixtureUUID(9), fixtureUUID(10)}
	var authority, frame Hash
	for i := range authority {
		authority[i], frame[i] = 0xa1, 0xf1
	}
	c := NormalControl{ControlHeader{authority, fixtureUUID(11), o, a, fixtureUUID(12)}, Durable{Stream: s, Through: 3, Last: NormalRef{Stream: s, Sequence: 3, Creator: o, Kind: NormalChoiceKind, SHA256: frame}}}
	got, err := EncodeControl(c)
	if err != nil || !bytes.Equal(b, got) {
		t.Fatalf("independent control literal disagrees: %v\n%x", err, got)
	}
	back, err := DecodeControl(b)
	if err != nil {
		t.Fatal(err)
	}
	if got, err = EncodeControl(back); err != nil || !bytes.Equal(b, got) {
		t.Fatalf("literal roundtrip changed: %v", err)
	}
}

func TestControlRejectsAmbiguousBodies(t *testing.T) {
	f := newControlFixture(t)
	pending := ResultObservation{Grant: f.grant, State: 1}
	other := f.grant
	other.Sequence = 9
	badCapability := f.capability
	badCapability[23] = 1
	selfHeader := f.oa
	selfHeader.Receiver = Launch{f.oa.Sender.Node, fixtureUUID(0xc1)}
	withMetadata := f.request()
	withMetadata.Document = fixtureDocument()
	foreignRequest := f.request()
	foreignRequest.Origin.Origin = f.g.Authority.Sequencer.Node
	name := "x"
	m := func(edit func(*SessionManifest)) SessionManifest { v := f.manifest(); edit(&v); return v }
	r := func(edit func(*ReadRequest)) ReadRequest { v := f.read(); edit(&v); return v }
	newer := f.selected
	newer.Slot.Serial = 2
	newer.Certificate.Sequence = 5
	older := f.selected
	for _, test := range []struct {
		name string
		c    NormalControl
	}{
		{"self session", NormalControl{selfHeader, Cancel{Operation: f.g.Operation}}},
		{"representation capability", NormalControl{f.oa, m(func(v *SessionManifest) { v.Capability = badCapability })}},
		{"no roles", NormalControl{f.oa, m(func(v *SessionManifest) { v.Roles = 0 })}},
		{"unknown role", NormalControl{f.oa, m(func(v *SessionManifest) { v.Roles = 32 })}},
		{"visible past selected", NormalControl{f.oa, m(func(v *SessionManifest) { v.Visible = &newer })}},
		{"unresolved not grant", NormalControl{f.oa, m(func(v *SessionManifest) { v.Unresolved = []NormalRef{f.result} })}},
		{"retained not acceptance", NormalControl{f.oa, m(func(v *SessionManifest) { v.Retained = []NormalRef{f.grant} })}},
		{"unsorted missing", NormalControl{f.oa, m(func(v *SessionManifest) { v.Missing = []NormalRef{other, f.grant} })}},
		{"credit messages", NormalControl{f.oa, m(func(v *SessionManifest) { v.CreditMessages = 1025 })}},
		{"credit bytes", NormalControl{f.oa, m(func(v *SessionManifest) { v.CreditBytes = 64<<20 + 1 })}},
		{"same ready hashes", NormalControl{f.oa, SessionReady{}}},
		{"request selected metadata", NormalControl{f.oa, withMetadata}},
		{"request foreign origin", NormalControl{f.oa, foreignRequest}},
		{"queued with code", NormalControl{f.ao, RequestReply{Operation: f.g.Operation, State: 1, Code: 2}}},
		{"denied without code", NormalControl{f.ao, RequestReply{Operation: f.g.Operation, State: 2}}},
		{"queued with grant", NormalControl{f.ao, RequestReply{Operation: f.g.Operation, State: 1, Grant: &f.grant}}},
		{"bound without observation", NormalControl{f.ao, RequestReply{Operation: f.g.Operation, State: 3, Grant: &f.grant}}},
		{"bound other observation", NormalControl{f.ao, RequestReply{Operation: f.g.Operation, State: 3, Grant: &other, Observation: &pending}}},
		{"pending with result", NormalControl{f.ao, RequestReply{Operation: f.g.Operation, State: 3, Grant: &f.grant, Observation: &pending, Result: &f.g.Result}}},
		{"unknown reply state", NormalControl{f.ao, RequestReply{Operation: f.g.Operation, State: 8}}},
		{"withdrawn with grant", NormalControl{f.ao, CancelReply{Operation: f.g.Operation, State: 1, Grant: &f.grant}}},
		{"granted without grant", NormalControl{f.ao, CancelReply{Operation: f.g.Operation, State: 2}}},
		{"durable other last", NormalControl{f.oa, Durable{Stream: f.g.Origin, Through: 3, Last: f.result}}},
		{"durable foreign sender", NormalControl{f.ao, Durable{Stream: f.g.Origin, Through: 4, Last: f.result}}},
		{"published from origin", NormalControl{f.oa, Published{Grant: f.grant, Selected: f.selected, Result: f.result, Visible: f.visible, Generation: 1}}},
		{"published visible older", NormalControl{f.ao, Published{Grant: f.grant, Selected: newer, Result: f.result, Visible: older, Generation: 1}}},
		{"published result kind", NormalControl{f.ao, Published{Grant: f.grant, Selected: f.selected, Result: f.grant, Visible: f.visible, Generation: 1}}},
		{"lookup without name", NormalControl{f.oa, r(func(v *ReadRequest) { v.Name = nil })}},
		{"getattr with name", NormalControl{f.oa, r(func(v *ReadRequest) { v.Kind = 2 })}},
		{"read with mask", NormalControl{f.oa, r(func(v *ReadRequest) { v.Kind, v.Name, v.Length, v.Mask = 4, nil, 1, 1 })}},
		{"empty read", NormalControl{f.oa, r(func(v *ReadRequest) { v.Kind, v.Name = 4, nil })}},
		{"read too long", NormalControl{f.oa, r(func(v *ReadRequest) { v.Kind, v.Name, v.Length = 4, nil, 1<<20+1 })}},
		{"bad name", NormalControl{f.oa, r(func(v *ReadRequest) { dot := ".."; v.Name = &dot })}},
		{"unknown read kind", NormalControl{f.oa, r(func(v *ReadRequest) { v.Kind = 7 })}},
		{"readdir offset", NormalControl{f.oa, r(func(v *ReadRequest) { v.Kind, v.Name, v.Offset = 3, nil, 1 })}},
		{"error reply data", NormalControl{f.ao, ReadReply{Read: fixtureUUID(0xd0), Cut: f.selected, Generation: 1, Code: 2, Data: []byte{1}}}},
		{"published result outside receiver stream", NormalControl{f.ao, Published{Grant: f.grant, Selected: f.selected, Result: f.foreignResult(), Visible: f.visible, Generation: 1}}},
		{"published slot under other authority", NormalControl{f.otherAuthority(), Published{Grant: f.grant, Selected: f.selected, Result: f.result, Visible: f.visible, Generation: 1}}},
		{"published grant from other incarnation", NormalControl{f.ao, Published{Grant: f.staleGrant(), Selected: f.selected, Result: f.result, Visible: f.visible, Generation: 1}}},
		{"granted with result ref", NormalControl{f.ao, CancelReply{Operation: f.g.Operation, State: 2, Grant: &f.result}}},
		{"durable foreign creator", NormalControl{f.oa, Durable{Stream: f.g.Origin, Through: 4, Last: f.foreignCreator()}}},
		{"request cross-home create", NormalControl{f.oa, f.crossHomeCreate()}},
		{"access with offset", NormalControl{f.oa, r(func(v *ReadRequest) { v.Kind, v.Name, v.Mask, v.Offset = 5, nil, 4, 1 })}},
		{"access with name", NormalControl{f.oa, r(func(v *ReadRequest) { v.Kind, v.Mask = 5, 4 })}},
		{"readlink with cookie", NormalControl{f.oa, r(func(v *ReadRequest) { v.Kind, v.Name, v.Cookie = 6, nil, 1 })}},
		{"getattr with length", NormalControl{f.oa, r(func(v *ReadRequest) { v.Kind, v.Name, v.Length = 2, nil, 1 })}},
		{"unsorted entries", NormalControl{f.ao, ReadReply{Read: fixtureUUID(0xd0), Cut: f.selected, Generation: 1, Entries: []ReadEntry{{Name: name, Object: fixtureObject(), EntryRevision: 1, Kind: 1, Cookie: 2}, {Name: "y", Object: fixtureObject(), EntryRevision: 1, Kind: 1, Cookie: 2}}}}},
	} {
		t.Run(test.name, func(t *testing.T) {
			if _, err := EncodeControl(test.c); err == nil {
				t.Fatal("ambiguous control body accepted")
			}
		})
	}
}

func TestControlBoundedMalformedFrames(t *testing.T) {
	f := newControlFixture(t)
	b, err := EncodeControl(NormalControl{f.oa, Cancel{Operation: f.g.Operation}})
	if err != nil {
		t.Fatal(err)
	}
	for n := 0; n < len(b); n++ {
		if _, err := DecodeControl(b[:n]); err == nil {
			t.Fatalf("truncation %d accepted", n)
		}
	}
	for _, test := range []struct {
		name   string
		mutate func([]byte)
	}{
		{"record magic", func(b []byte) { copy(b, "HFSNREC\x00") }},
		{"major", func(b []byte) { binary.BigEndian.PutUint16(b[8:], 1) }},
		{"minor", func(b []byte) { binary.BigEndian.PutUint16(b[10:], 1) }},
		{"kind zero", func(b []byte) { binary.BigEndian.PutUint16(b[12:], 0) }},
		{"kind eleven", func(b []byte) { binary.BigEndian.PutUint16(b[12:], 11) }},
		{"other kind", func(b []byte) { binary.BigEndian.PutUint16(b[12:], ControlReadyKind) }},
		{"reserved", func(b []byte) { b[15] = 1 }},
		{"zero session", func(b []byte) { clear(b[24+112 : 24+128]) }},
	} {
		t.Run(test.name, func(t *testing.T) {
			bad := bytes.Clone(b)
			test.mutate(bad)
			binary.BigEndian.PutUint32(bad[len(bad)-4:], crc32.Checksum(bad[:len(bad)-4], crc32.MakeTable(crc32.Castagnoli)))
			if _, err := DecodeControl(bad); err == nil {
				t.Fatal("valid-CRC malformed control accepted")
			}
		})
	}
	bad := bytes.Clone(b)
	bad[40] ^= 1
	if _, err := DecodeControl(bad); err == nil {
		t.Fatal("bad CRC accepted")
	}
	if _, err := DecodeControl(append(bytes.Clone(b), 0)); err == nil {
		t.Fatal("trailing byte accepted")
	}
}

func TestCheckSessionReadyBindsBothManifests(t *testing.T) {
	f := newControlFixture(t)
	local, err := EncodeControl(NormalControl{f.oa, f.manifest()})
	if err != nil {
		t.Fatal(err)
	}
	peerManifest := f.manifest()
	peerManifest.Roles = 2 | 4
	peer, err := EncodeControl(NormalControl{f.ao, peerManifest})
	if err != nil {
		t.Fatal(err)
	}
	ready := NormalControl{f.oa, SessionReady{Local: sha256.Sum256(local), Peer: sha256.Sum256(peer)}}
	if err := CheckSessionReady(ready, local, peer); err != nil {
		t.Fatal(err)
	}
	if err := CheckSessionReady(ready, peer, local); err == nil {
		t.Fatal("swapped manifests accepted")
	}
	missing := f.manifest()
	missing.Missing = []NormalRef{f.grant}
	withMissing, _ := EncodeControl(NormalControl{f.oa, missing})
	if err := CheckSessionReady(NormalControl{f.oa, SessionReady{sha256.Sum256(withMissing), sha256.Sum256(peer)}}, withMissing, peer); err == nil {
		t.Fatal("READY with own missing dependencies accepted")
	}
	poor := peerManifest
	poor.CreditBytes = MaxFrame - 1
	poorPeer, _ := EncodeControl(NormalControl{f.ao, poor})
	if err := CheckSessionReady(NormalControl{f.oa, SessionReady{sha256.Sum256(local), sha256.Sum256(poorPeer)}}, local, poorPeer); err == nil {
		t.Fatal("READY below one grant cycle of credit accepted")
	}
	otherSession := f.ao
	otherSession.Session = fixtureUUID(0xc2)
	stale, _ := EncodeControl(NormalControl{otherSession, peerManifest})
	if err := CheckSessionReady(NormalControl{f.oa, SessionReady{sha256.Sum256(local), sha256.Sum256(stale)}}, local, stale); err == nil {
		t.Fatal("manifest from another session accepted")
	}
	foreignReady := f.oa
	foreignReady.Session = fixtureUUID(0xc3)
	if err := CheckSessionReady(NormalControl{foreignReady, ready.Payload}, local, peer); err == nil {
		t.Fatal("READY header differs from its local manifest header")
	}
}

func TestCheckReadReplyPerKind(t *testing.T) {
	f := newControlFixture(t)
	req := NormalControl{f.oa, f.read()}
	object, attr := fixtureObject(), fixtureMetadata(4, 1, 1000, 0644, 5, 1)
	ok := ReadReply{Read: fixtureUUID(0xd0), Cut: f.selected, Generation: 1, Object: &object, Attr: &attr}
	if err := CheckReadReply(req, NormalControl{f.ao, ok}); err != nil {
		t.Fatal(err)
	}
	failed := ReadReply{Read: fixtureUUID(0xd0), Cut: f.selected, Generation: 1, Code: 2}
	if err := CheckReadReply(req, NormalControl{f.ao, failed}); err != nil {
		t.Fatal(err)
	}
	older := f.selected
	newer := f.selected
	newer.Slot.Serial, newer.Certificate.Sequence = 2, 5
	atLeast := f.read()
	atLeast.AtLeast = &newer
	for _, test := range []struct {
		name     string
		req, rep NormalControl
	}{
		{"other read id", req, NormalControl{f.ao, ReadReply{Read: fixtureUUID(0xd1), Cut: f.selected, Generation: 1, Object: &object, Attr: &attr}}},
		{"same direction", req, NormalControl{f.oa, ok}},
		{"older than requested", NormalControl{f.oa, atLeast}, NormalControl{f.ao, ReadReply{Read: fixtureUUID(0xd0), Cut: older, Generation: 1, Object: &object, Attr: &attr}}},
		{"lookup without attr", req, NormalControl{f.ao, ReadReply{Read: fixtureUUID(0xd0), Cut: f.selected, Generation: 1, Object: &object}}},
		{"getattr without attr", NormalControl{f.oa, f.kindRead(2)}, NormalControl{f.ao, ReadReply{Read: fixtureUUID(0xd0), Cut: f.selected, Generation: 1}}},
		{"readlink without data", NormalControl{f.oa, f.kindRead(6)}, NormalControl{f.ao, ReadReply{Read: fixtureUUID(0xd0), Cut: f.selected, Generation: 1}}},
		{"lookup with data", req, NormalControl{f.ao, ReadReply{Read: fixtureUUID(0xd0), Cut: f.selected, Generation: 1, Object: &object, Attr: &attr, Data: []byte{1}}}},
	} {
		t.Run(test.name, func(t *testing.T) {
			if err := CheckReadReply(test.req, test.rep); err == nil {
				t.Fatal("mismatched read reply accepted")
			}
		})
	}
	read := f.read()
	read.Kind, read.Name, read.Length = 4, nil, 2
	data := ReadReply{Read: fixtureUUID(0xd0), Cut: f.selected, Generation: 1, Data: []byte{1, 2}, EOF: true}
	if err := CheckReadReply(NormalControl{f.oa, read}, NormalControl{f.ao, data}); err != nil {
		t.Fatal(err)
	}
	data.Data = []byte{1, 2, 3}
	if err := CheckReadReply(NormalControl{f.oa, read}, NormalControl{f.ao, data}); err == nil {
		t.Fatal("READ reply longer than requested accepted")
	}
	dir := f.read()
	dir.Kind, dir.Name, dir.Cookie = 3, nil, 5
	attr = fixtureMetadata(4, 2, 1000, 0755, 0, 2)
	entries := ReadReply{Read: fixtureUUID(0xd0), Cut: f.selected, Generation: 1, Attr: &attr, Entries: []ReadEntry{{Name: "a", Object: object, EntryRevision: 1, Kind: 1, Cookie: 5}}}
	if err := CheckReadReply(NormalControl{f.oa, dir}, NormalControl{f.ao, entries}); err == nil {
		t.Fatal("READDIR entry at or before the request cookie accepted")
	}
	entries.Entries[0].Cookie = 6
	if err := CheckReadReply(NormalControl{f.oa, dir}, NormalControl{f.ao, entries}); err != nil {
		t.Fatal(err)
	}
	entries.Attr = nil
	if err := CheckReadReply(NormalControl{f.oa, dir}, NormalControl{f.ao, entries}); err == nil {
		t.Fatal("READDIR without the directory attributes accepted")
	}
}

func FuzzDecodeControl(f *testing.F) {
	for _, c := range append(controlsBefore(f), steps(f)...) {
		b, err := EncodeControl(c)
		if err != nil {
			f.Fatal(err)
		}
		f.Add(b)
	}
	f.Add(golden(f, "normal3_control_durable"))
	f.Add(golden(f, "normal3_open"))
	f.Fuzz(func(t *testing.T, data []byte) {
		c, err := DecodeControl(data)
		if err != nil {
			return
		}
		again, err := EncodeControl(c)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(again, data) {
			t.Fatal("noncanonical control roundtrip")
		}
		if _, err := DecodeNormal(data); err == nil {
			t.Fatal("bytes valid in both namespaces")
		}
	})
}
