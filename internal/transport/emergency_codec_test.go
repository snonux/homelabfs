package transport

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"os"
	"reflect"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/compat"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/emergency"
	"git.buetow.org/homelabfs/internal/journal/record"
)

func loadEmergencyGoldens(t testing.TB) map[string][]byte {
	t.Helper()
	f, err := os.Open("testdata/emergency/emergency.golden")
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := f.Close(); err != nil {
			t.Error(err)
		}
	}()
	out := map[string][]byte{}
	s := bufio.NewScanner(f)
	s.Buffer(nil, 1<<20)
	for s.Scan() {
		name, data, ok := strings.Cut(s.Text(), " ")
		b, err := hex.DecodeString(data)
		if !ok || err != nil {
			t.Fatalf("golden line %q", s.Text())
		}
		out[name] = b
	}
	return out
}

func eu(n byte) emergency.UUID { return emergency.UUID(bytes.Repeat([]byte{n}, 16)) }
func fu(n byte) fsapi.UUID     { return fsapi.UUID(bytes.Repeat([]byte{n}, 16)) }
func eh(n byte) [32]byte       { return [32]byte(bytes.Repeat([]byte{n}, 32)) }

func goldenHello(minor uint16, grant bool, maximum uint32) EmergencyHello {
	h := EmergencyHello{Major: 2, Minor: minor, Features: 1, Cluster: eu(1), Run: eu(2),
		Node:    emergency.NodeLaunch{Node: eu(3), Incarnation: eu(4), Launch: eu(5)},
		Control: emergency.ObjectRef{Kind: emergency.KindControl, Length: 100, SHA256: eh(6)},
		Mode:    EmergencyModeEmergency, MaximumMessage: maximum}
	if minor == 1 {
		h.Features = 3
	}
	if grant {
		h.Grant = &emergency.ObjectRef{Kind: emergency.KindGrant, Length: 200, SHA256: eh(7)}
	}
	return h
}

func pos(vol byte, seq uint64) record.Position {
	return record.Position{Volume: fu(vol), Generation: fu(0x20), Configuration: fu(0x21), Epoch: 1, Sequence: seq}
}

func fref(kind uint8, vol byte, seq uint64, hn byte) record.FrameRef {
	f := record.FrameRef{StreamKind: kind, Position: pos(vol, seq), SHA256: record.Hash(eh(hn))}
	if kind == 2 {
		r, i := fu(0x30), fu(0x31)
		f.Reporter, f.ReporterIncarnation = &r, &i
	}
	return f
}

func rref(enc, prot uint8, f record.FrameRef) RecordRef2 {
	return RecordRef2{Encoding: enc, Protection: prot, Frame: f}
}

func goldenNormalRef(seq uint64) RecordRef2 {
	return RecordRef2{Encoding: 3, Protection: 1, Normal: record.NormalRef{
		Stream: record.OriginStream{Cluster: fu(1), Volume: fu(0x40), Generation: fu(0x41), Configuration: fu(0x42),
			Epoch: 1, Origin: fu(0x43), Journal: fu(0x44)},
		Sequence: seq, Creator: record.Launch{Node: fu(0x43), Incarnation: fu(0x45)}, Kind: 4, SHA256: record.Hash(eh(0x46))}}
}

func oref(kind emergency.Kind, length uint32, n byte) emergency.ObjectRef {
	return emergency.ObjectRef{Kind: kind, Length: length, SHA256: eh(n)}
}

func reqV1(number uint64) RequestIDV1 {
	return RequestIDV1{Principal: emergency.Principal{Realm: eu(0x50), Subject: []byte("alice")}, Anchor: eu(0x51), Nonce: eu(0x52), Number: number}
}

func req2(tag uint8, number uint64) *RequestID2 {
	r := &RequestID2{Tag: tag, ID: reqV1(number)}
	switch tag {
	case 2:
		r.Cluster, r.Registry, r.Serial = eu(1), eu(0x53), 1
	case 3:
		r.Cluster, r.Registry, r.Generation, r.Serial = eu(1), eu(0x53), eu(0x54), 2
	}
	return r
}

func goldenTerminal() *TerminalResult2 {
	return &TerminalResult2{Status: 1, Code: 0, Source: &fsapi.ObjectID{Home: fu(0x64), Allocation: fu(0x65)},
		Decision: &DecisionRef2{Coordinator: eu(0x60), Generation: eu(0x20), Configuration: eu(0x21), Epoch: 1,
			Request: *req2(2, 7), Term: 1, Decision: rref(2, 2, fref(1, 0x60, 5, 0x61))},
		Committed:  record.Vector{pos(0x10, 4)},
		Visibility: &record.Visibility{Affinity: record.AffinityRef{Closure: fu(0x62), ManifestVersion: 1, ManifestSHA256: record.Hash(eh(0x63))}, Generation: 1},
		Conflicts:  []emergency.UUID{eu(0x66), eu(0x67)}}
}

func blobFrame(magic string, major, minor uint16) []byte {
	return append([]byte(magic), byte(major>>8), byte(major), byte(minor>>8), byte(minor), 0xee, 0xee, 0xee, 0xee)
}

type messageGolden struct {
	name  string
	minor uint16
	m     EmergencyMessage
}

func messageGoldens() []messageGolden {
	ctl := oref(emergency.KindControl, 100, 6)
	return []messageGolden{
		{"msg-frame-v1", 0, EmergencyMessage{Kind: EmergencyFrame, Blob: blobFrame("HFSJREC\x00", 1, 0)}},
		{"msg-frame-normal3", 1, EmergencyMessage{Kind: EmergencyFrame, Blob: blobFrame("HFSNREC\x00", 3, 1)}},
		{"msg-object-2.0", 0, EmergencyMessage{Kind: EmergencyObject, Blob: blobFrame("HFS2OBJ\x00", 2, 0)}},
		{"msg-request-2.0", 0, EmergencyMessage{Kind: EmergencyRequest,
			Records: []RecordRef2{rref(1, 1, fref(1, 0x10, 3, 0x70)), rref(2, 2, fref(1, 0x10, 4, 0x71)), rref(2, 1, fref(2, 0x10, 4, 0x72))},
			Objects: []emergency.ObjectRef{oref(emergency.KindPlan, 300, 0x73), ctl}}},
		{"msg-request-2.1", 1, EmergencyMessage{Kind: EmergencyRequest,
			Records:       []RecordRef2{rref(2, 2, fref(1, 0x10, 4, 0x71)), goldenNormalRef(9)},
			Objects:       []emergency.ObjectRef{oref(emergency.KindCheckpoint, 400, 0x74)},
			NormalObjects: []NormalObjectRef{{Kind: 1, Length: 500, SHA256: eh(0x75)}, {Kind: 2, Length: 600, SHA256: eh(0x76)}}}},
		{"msg-report-2.0", 0, EmergencyMessage{Kind: EmergencyReport,
			Received: record.Vector{pos(0x10, 4), pos(0x11, 2)}, Durable: record.Vector{pos(0x10, 4)},
			Protected: record.Vector{pos(0x10, 3)}, Applied: record.Vector{pos(0x10, 0)},
			Records: []RecordRef2{rref(2, 2, fref(1, 0x10, 5, 0x77))},
			Objects: []emergency.ObjectRef{oref(emergency.KindCheckpoint, 400, 0x74)}}},
		{"msg-report-2.1", 1, EmergencyMessage{Kind: EmergencyReport, NormalObjects: []NormalObjectRef{{Kind: 2, Length: 600, SHA256: eh(0x76)}}}},
		{"msg-status-terminal", 0, EmergencyMessage{Kind: EmergencyStatus, Status: &StatusBody{Code: StatusTerminal,
			Request: req2(2, 7), Result: goldenTerminal(), Historical: true, Excluded: true, Control: ctl}}},
		{"msg-status-pending", 0, EmergencyMessage{Kind: EmergencyStatus, Status: &StatusBody{Code: StatusPending, Request: req2(1, 3), Control: ctl}}},
		{"msg-status-unsupported", 0, EmergencyMessage{Kind: EmergencyStatus, Status: &StatusBody{Code: StatusUnsupportedVersion, Control: ctl}}},
		{"msg-status-2.1-tag3", 1, EmergencyMessage{Kind: EmergencyStatus, Status: &StatusBody{Code: StatusIndeterminate, Request: req2(3, 4), Historical: true, Control: ctl}}},
	}
}

func TestEmergencyHelloGoldens(t *testing.T) {
	g := loadEmergencyGoldens(t)
	for name, h := range map[string]EmergencyHello{"hello-2.0": goldenHello(0, false, 8388608), "hello-2.1-grant": goldenHello(1, true, 4096)} {
		b, err := EncodeEmergencyHello(h)
		if err != nil || !bytes.Equal(b, g[name]) {
			t.Fatalf("%s: encode %x, %v\nwant %x", name, b, err, g[name])
		}
		got, err := DecodeEmergencyHello(g[name])
		if err != nil || !reflect.DeepEqual(got, h) {
			t.Fatalf("%s: decode %+v, %v", name, got, err)
		}
		if want, _ := compat.Encode(got.Descriptor()); !bytes.Equal(want, g[name][:20]) {
			t.Fatalf("%s: descriptor prefix %x", name, want)
		}
	}
	gr := EmergencyGreeting{Revision: 9, Limits: Limits{Message: 8388756, Queue: 8, Bytes: 16 << 20, Operations: 16}, Cluster: fu(1), Hello: goldenHello(1, true, 4096)}
	b, err := EncodeEmergencyGreeting(gr)
	if err != nil || !bytes.Equal(b, g["greeting-2.1"]) {
		t.Fatalf("greeting: %x, %v", b, err)
	}
	got, err := DecodeEmergencyGreeting(b)
	if err != nil || !reflect.DeepEqual(got, gr) {
		t.Fatalf("greeting decode %+v, %v", got, err)
	}
}

func TestEmergencyMessageGoldens(t *testing.T) {
	g := loadEmergencyGoldens(t)
	for _, c := range messageGoldens() {
		b, err := EncodeEmergencyMessage(c.minor, c.m, MaxEmergencyMessage)
		if err != nil || !bytes.Equal(b, g[c.name]) {
			t.Fatalf("%s: encode %v\n got %x\nwant %x", c.name, err, b, g[c.name])
		}
		got, err := DecodeEmergencyMessage(c.minor, g[c.name], MaxEmergencyMessage)
		if err != nil || !reflect.DeepEqual(got, c.m) {
			t.Fatalf("%s: decode %v\n got %+v\nwant %+v", c.name, err, got, c.m)
		}
	}
	if len(g) != len(messageGoldens())+3 {
		t.Fatalf("golden file has %d vectors", len(g))
	}
}

// TestEmergencyMinorIsExact pins that 2.0 and 2.1 messages are not
// interchangeable: a golden that uses a minor-specific form (v1 or normal3
// refs, objects of one minor, the appended normal-object arrays, request tag
// 3) is refused under the other minor.
func TestEmergencyMinorIsExact(t *testing.T) {
	g := loadEmergencyGoldens(t)
	for _, c := range messageGoldens() {
		other := 1 - c.minor
		_, err := DecodeEmergencyMessage(other, g[c.name], MaxEmergencyMessage)
		portable := c.name == "msg-status-pending" || c.name == "msg-status-unsupported" || c.name == "msg-status-terminal"
		if portable != (err == nil) {
			t.Fatalf("%s under minor %d: %v", c.name, other, err)
		}
	}
}

func mutate(b []byte, at int, v ...byte) []byte {
	b = bytes.Clone(b)
	copy(b[at:], v)
	return b
}

func TestEmergencyHelloNegatives(t *testing.T) {
	g := loadEmergencyGoldens(t)
	h0, h1 := g["hello-2.0"], g["hello-2.1-grant"]
	cases := map[string][]byte{
		"magic":              mutate(h0, 0, 'X'),
		"major 3":            mutate(h0, 9, 3),
		"minor 2":            mutate(h0, 11, 2),
		"2.0 with features3": mutate(h0, 19, 3),
		"2.1 with features1": mutate(h1, 19, 1),
		"unknown feature":    mutate(h0, 12, 0x80),
		"zero cluster":       mutate(h0, 20, make([]byte, 16)...),
		"zero run":           mutate(h0, 36, make([]byte, 16)...),
		"zero launch":        mutate(h0, 84, make([]byte, 16)...),
		"control kind 6":     mutate(h0, 101, 6),
		"control short":      mutate(h0, 102, 0, 0, 0, 1),
		"grant flag 2":       mutate(h0, 138, 2),
		"grant kind 4":       mutate(h1, 140, 4),
		"mode 0":             mutate(h0, 139, 0),
		"mode 3":             mutate(h0, 139, 3),
		"2.1 mode normal":    mutate(h1, 177, 1),
		"maximum 0":          mutate(h0, 140, 0, 0, 0, 0),
		"maximum 8MiB+1":     mutate(h0, 140, 0, 0x80, 0, 1),
		"truncated":          h0[:len(h0)-1],
		"trailing":           append(bytes.Clone(h0), 0),
		"empty":              nil,
	}
	for name, b := range cases {
		if _, err := DecodeEmergencyHello(b); err == nil {
			t.Fatalf("%s accepted", name)
		}
	}
	// Mode 1 (normal) is a valid 2.0 session mode.
	if _, err := DecodeEmergencyHello(mutate(h0, 139, 1)); err != nil {
		t.Fatalf("2.0 mode normal: %v", err)
	}
	bad := goldenHello(0, false, 0)
	if _, err := EncodeEmergencyHello(bad); err == nil {
		t.Fatal("encoded maximum 0")
	}
}

func TestEmergencyGreetingNegatives(t *testing.T) {
	g := loadEmergencyGoldens(t)
	gr := g["greeting-2.1"]
	cases := map[string][]byte{
		"journal major 1":     mutate(gr, 1, 1),
		"journal major 3":     mutate(gr, 1, 3),
		"journal minor 0":     mutate(gr, 3, 0), // must equal the Hello minor
		"zero revision":       mutate(gr, 4, 0, 0, 0, 0, 0, 0, 0, 0),
		"cluster mismatch":    mutate(gr, 32, 9),
		"message below hello": mutate(gr, 12, 0, 0, 0x01, 0x70),
		"hello over limit":    mutate(gr, 12, 0, 0, 0x10, 0x93), // 4243 < 4096+148
		"bad hello":           mutate(gr, 48, 'X'),
		"truncated":           gr[:47],
	}
	for name, b := range cases {
		if _, err := DecodeEmergencyGreeting(b); err == nil {
			t.Fatalf("%s accepted", name)
		}
	}
	// 4244 = 4096 + 148 is the smallest layout limit the Hello admits.
	if _, err := DecodeEmergencyGreeting(mutate(gr, 12, 0, 0, 0x10, 0x94)); err != nil {
		t.Fatalf("exact limit: %v", err)
	}
	// Versioning rule 2 example: both at 8,388,608 is refused.
	h := goldenHello(0, false, MaxEmergencyMessage)
	if _, err := EncodeEmergencyGreeting(EmergencyGreeting{Revision: 1, Limits: Limits{8388608, 8, 16 << 20, 16}, Cluster: fu(1), Hello: h}); err == nil {
		t.Fatal("8 MiB layout with an 8 MiB Hello accepted")
	}
}

func TestEmergencyMessageCap(t *testing.T) {
	d, a := goldenHello(0, false, MaxEmergencyMessage), goldenHello(0, false, 4096)
	big := Limits{8388756, 8, 16 << 20, 16}
	if got, err := EmergencyMessageCap(d, d, big); err != nil || got != MaxEmergencyMessage {
		t.Fatalf("cap = %d, %v", got, err)
	}
	if got, err := EmergencyMessageCap(d, a, big); err != nil || got != 4096 {
		t.Fatalf("acceptor cap = %d, %v", got, err)
	}
	// The componentwise-lowered layout limit binds: 1000 - 148.
	if got, err := EmergencyMessageCap(d, d, Limits{1000, 8, 1 << 20, 16}); err != nil || got != 852 {
		t.Fatalf("lowered cap = %d, %v", got, err)
	}
	if _, err := EmergencyMessageCap(d, d, Limits{148, 8, 1 << 20, 16}); err == nil {
		t.Fatal("E < 1 accepted")
	}
	if _, err := EmergencyMessageCap(d, goldenHello(1, false, 4096), big); err == nil {
		t.Fatal("cap across mismatched versions")
	}
}

type messageNegative struct {
	name  string
	minor uint16
	b     []byte
}

// messageNegatives mutates the goldens; each case names the check it hits.
func messageNegatives(g map[string][]byte) []messageNegative {
	type neg = messageNegative
	req0, req1 := g["msg-request-2.0"], g["msg-request-2.1"]
	st, rep := g["msg-status-terminal"], g["msg-report-2.0"]
	cases := []neg{
		{"length short", 0, mutate(g["msg-frame-v1"], 0, 0, 0, 0, 0x17)},
		{"length long", 0, mutate(g["msg-frame-v1"], 0, 0, 0, 0, 0x19)},
		{"length zero", 0, []byte{0, 0, 0, 0}},
		{"kind 0", 0, mutate(g["msg-frame-v1"], 5, 0)},
		{"kind 6", 0, mutate(g["msg-frame-v1"], 5, 6)},
		{"reserved", 0, mutate(g["msg-frame-v1"], 7, 1)},
		{"frame magic", 0, mutate(g["msg-frame-v1"], 12, 'X')},
		{"frame v1 minor 1", 0, mutate(g["msg-frame-v1"], 23, 1)},
		{"frame normal3 in 2.0", 0, g["msg-frame-normal3"]},
		{"v1 frame in 2.1", 1, g["msg-frame-v1"]},
		{"object 2.1 in 2.0", 0, mutate(g["msg-object-2.0"], 23, 1)},
		{"object HFSNOBJ in 2.0", 0, mutate(g["msg-object-2.0"], 12, 'H', 'F', 'S', 'N', 'O', 'B', 'J', 0, 0, 3, 0, 0)},
		{"blob trailing", 0, append(mutate(g["msg-frame-v1"], 3, 0x19), 0)},
		{"encoding 1 protection 2", 0, mutate(req0, 13, 2)},
		{"encoding 4", 0, mutate(req0, 12, 4)},
		{"stream kind 3", 0, mutate(req0, 14, 3)},
		{"owner stream with reporter", 0, mutate(req0, 15, 1)},
		{"zero sequence", 0, mutate(req0, 80, 0)},
		{"unsorted records", 0, mutate(mutate(req0, 12, 2), 80, 9)},
		{"unsorted objects", 0, mutate(req0, len(req0)-76, 0, 5)},
		{"encoding 2 normal in 2.1", 1, mutate(req1, 13, 1)},
		{"encoding 3 emergency", 1, mutate(req1, 114, 2)},
		{"normal object kind 3", 1, mutate(req1, len(req1)-75, 3)},
		{"normal object short", 1, mutate(req1, len(req1)-36, 0, 0, 0, 27)},
		{"unsorted normal objects", 1, mutate(mutate(req1, len(req1)-75, 2), len(req1)-70, 0x77)},
		{"vector unsorted", 0, mutate(rep, 12, 0x12)},
		{"vector zero epoch", 0, mutate(rep, 67, 0)},
		{"code 9", 0, mutate(st, 9, 9)},
		{"terminal without result", 0, mutate(g["msg-status-pending"], 9, 0)},
		{"pending with result", 0, mutate(st, 9, 1)},
		{"excluded without historical", 1, mutate(g["msg-status-2.1-tag3"], len(g["msg-status-2.1-tag3"])-40, 0, 1)},
		{"request tag 3 in 2.0", 0, g["msg-status-2.1-tag3"]},
		{"request missing for pending", 0, mutate(g["msg-status-unsupported"], 9, 1)},
		{"status control kind 6", 0, mutate(st, len(st)-37, 6)},
		{"over cap", 0, g["msg-request-2.0"]},
	}
	return cases
}

func TestEmergencyMessageNegatives(t *testing.T) {
	g := loadEmergencyGoldens(t)
	for _, c := range messageNegatives(g) {
		limit := uint32(MaxEmergencyMessage)
		if c.name == "over cap" {
			limit = uint32(len(c.b)) - 5
		}
		if _, err := DecodeEmergencyMessage(c.minor, c.b, limit); err == nil {
			t.Fatalf("%s accepted", c.name)
		}
	}
	if _, err := DecodeEmergencyMessage(2, g["msg-status-unsupported"], MaxEmergencyMessage); err == nil {
		t.Fatal("unknown minor accepted")
	}
}

func TestEncodeEmergencyMessageRefusesStrayFields(t *testing.T) {
	ctl := oref(emergency.KindControl, 100, 6)
	cases := []EmergencyMessage{
		{Kind: EmergencyFrame, Blob: blobFrame("HFSJREC\x00", 1, 0), Objects: []emergency.ObjectRef{ctl}},
		{Kind: EmergencyRequest, Blob: []byte("x")},
		{Kind: EmergencyRequest, Received: record.Vector{pos(1, 1)}},
		{Kind: EmergencyStatus},
		{Kind: EmergencyReport, Status: &StatusBody{Code: StatusPending, Request: req2(1, 1), Control: ctl}},
		{Kind: EmergencyRequest, NormalObjects: []NormalObjectRef{{Kind: 1, Length: 500, SHA256: eh(1)}}}, // 2.0 has no normal objects
	}
	for i, m := range cases {
		if _, err := EncodeEmergencyMessage(0, m, MaxEmergencyMessage); err == nil {
			t.Fatalf("case %d encoded", i)
		}
	}
}

func FuzzDecodeEmergencyMessage(f *testing.F) {
	for _, c := range messageGoldens() {
		b, _ := EncodeEmergencyMessage(c.minor, c.m, MaxEmergencyMessage)
		f.Add(c.minor, b)
	}
	f.Fuzz(func(t *testing.T, minor uint16, b []byte) {
		m, err := DecodeEmergencyMessage(minor, b, MaxEmergencyMessage)
		if err != nil {
			return
		}
		again, err := EncodeEmergencyMessage(minor, m, MaxEmergencyMessage)
		if err != nil || !bytes.Equal(again, b) {
			t.Fatalf("round trip: %v\n%x\n%x", err, again, b)
		}
	})
}

func FuzzDecodeEmergencyHello(f *testing.F) {
	g := loadEmergencyGoldens(f)
	f.Add(g["hello-2.0"])
	f.Add(g["hello-2.1-grant"])
	f.Add(g["greeting-2.1"])
	f.Fuzz(func(t *testing.T, b []byte) {
		if h, err := DecodeEmergencyHello(b); err == nil {
			again, err := EncodeEmergencyHello(h)
			if err != nil || !bytes.Equal(again, b) {
				t.Fatalf("hello round trip: %v", err)
			}
		}
		if gr, err := DecodeEmergencyGreeting(b); err == nil {
			again, err := EncodeEmergencyGreeting(gr)
			if err != nil || !bytes.Equal(again, b) {
				t.Fatalf("greeting round trip: %v", err)
			}
		}
	})
}

// rawMessage encodes m without the validating decode, so tests can build
// bytes the codec must refuse.
func rawMessage(minor uint16, m EmergencyMessage) []byte {
	w := &e2w{}
	w.u32(0)
	w.u16(uint16(m.Kind))
	w.u16(0)
	writeMessageBody(w, minor, m)
	binary.BigEndian.PutUint32(w.b, uint32(len(w.b)-4))
	return w.b
}

func statusMsg(s StatusBody) EmergencyMessage {
	s.Control = oref(emergency.KindControl, 100, 6)
	return EmergencyMessage{Kind: EmergencyStatus, Status: &s}
}

func terminalWith(edit func(*TerminalResult2)) EmergencyMessage {
	r := goldenTerminal()
	edit(r)
	return statusMsg(StatusBody{Code: StatusTerminal, Request: req2(2, 7), Result: r, Historical: true})
}

type structNegative struct {
	name  string
	minor uint16
	m     EmergencyMessage
}

// structNegatives covers decoder checks that byte mutation of the goldens
// does not reach (review round 1 surviving mutants).
func structNegatives() []structNegative {
	k := fref(1, 0x10, 4, 0x71)
	other := k
	other.SHA256[0] ^= 1
	dupVol := record.Vector{pos(0x10, 4), pos(0x10, 5)}
	reqZero := func(edit func(*RequestID2)) EmergencyMessage {
		r := req2(2, 7)
		edit(r)
		return statusMsg(StatusBody{Code: StatusPending, Request: r})
	}
	return []structNegative{
		{"record key with two protections", 0, EmergencyMessage{Kind: EmergencyRequest, Records: []RecordRef2{rref(2, 1, k), rref(2, 2, k)}}},
		{"record key with unequal hashes", 0, EmergencyMessage{Kind: EmergencyRequest, Records: []RecordRef2{rref(2, 2, k), rref(2, 2, other)}}},
		{"duplicate normal record", 1, EmergencyMessage{Kind: EmergencyRequest, Records: []RecordRef2{goldenNormalRef(9), goldenNormalRef(9)}}},
		{"duplicate normal object", 1, EmergencyMessage{Kind: EmergencyRequest, NormalObjects: []NormalObjectRef{{Kind: 1, Length: 500, SHA256: eh(1)}, {Kind: 1, Length: 500, SHA256: eh(1)}}}},
		{"normal object length 28", 1, EmergencyMessage{Kind: EmergencyRequest, NormalObjects: []NormalObjectRef{{Kind: 1, Length: 28, SHA256: eh(1)}}}},
		{"normal object over MaxFrame", 1, EmergencyMessage{Kind: EmergencyRequest, NormalObjects: []NormalObjectRef{{Kind: 2, Length: record.MaxFrame + 1, SHA256: eh(1)}}}},
		{"vector duplicate volume", 0, EmergencyMessage{Kind: EmergencyReport, Received: dupVol}},
		{"conflicts unsorted", 0, terminalWith(func(r *TerminalResult2) { r.Conflicts = []emergency.UUID{eu(0x67), eu(0x66)} })},
		{"conflicts duplicate", 0, terminalWith(func(r *TerminalResult2) { r.Conflicts = []emergency.UUID{eu(0x66), eu(0x66)} })},
		{"terminal code 16", 0, terminalWith(func(r *TerminalResult2) { r.Code = 16 })},
		{"terminal status 4", 0, terminalWith(func(r *TerminalResult2) { r.Status = 4 })},
		{"decision term zero", 0, terminalWith(func(r *TerminalResult2) { r.Decision.Term = 0 })},
		{"visibility version zero", 0, terminalWith(func(r *TerminalResult2) { r.Visibility.Affinity.ManifestVersion = 0 })},
		{"visibility generation zero", 0, terminalWith(func(r *TerminalResult2) { r.Visibility.Generation = 0 })},
		{"tag 2 serial zero", 0, reqZero(func(r *RequestID2) { r.Serial = 0 })},
		{"tag 3 serial zero", 1, reqZero(func(r *RequestID2) { *r = *req2(3, 4); r.Serial = 0 })},
		{"request number zero", 0, reqZero(func(r *RequestID2) { r.ID.Number = 0 })},
		{"indeterminate without request", 0, statusMsg(StatusBody{Code: StatusIndeterminate})},
		{"retired id without request", 0, statusMsg(StatusBody{Code: StatusRetiredID})},
		{"id conflict without request", 0, statusMsg(StatusBody{Code: StatusIDConflict})},
	}
}

func TestEmergencyStructNegatives(t *testing.T) {
	for _, c := range structNegatives() {
		if _, err := DecodeEmergencyMessage(c.minor, rawMessage(c.minor, c.m), MaxEmergencyMessage); err == nil {
			t.Fatalf("%s accepted", c.name)
		}
		if _, err := EncodeEmergencyMessage(c.minor, c.m, MaxEmergencyMessage); err == nil {
			t.Fatalf("%s encoded", c.name)
		}
	}
	// Codes 5-8 may omit the request (EM08 decision 5).
	for _, code := range []EmergencyCode{StatusUnsupportedVersion, StatusUnsupportedNamespace, StatusUnavailableAuthority, StatusResourceLimit} {
		if _, err := EncodeEmergencyMessage(0, statusMsg(StatusBody{Code: code}), MaxEmergencyMessage); err != nil {
			t.Fatalf("code %d without request: %v", code, err)
		}
	}
}

// TestEmergencyCountRefusedBeforeAllocation pins that an array count the
// remaining bytes cannot hold is refused as a count, before any element is
// read or allocated.
func TestEmergencyCountRefusedBeforeAllocation(t *testing.T) {
	body := binary.BigEndian.AppendUint32(nil, maxEmergencyArray) // 4096 refs, no bytes
	b := binary.BigEndian.AppendUint32(nil, uint32(4+len(body)))
	b = append(append(b, 0, byte(EmergencyRequest), 0, 0), body...)
	_, err := DecodeEmergencyMessage(0, b, MaxEmergencyMessage)
	if err == nil || !strings.Contains(err.Error(), "array count") {
		t.Fatalf("count not refused up front: %v", err)
	}
}

// TestEmergencyGreetingLayoutCarriesGreeting: a layout limit that admits the
// Hello's maximum message but not the greeting frame itself is refused.
func TestEmergencyGreetingLayoutCarriesGreeting(t *testing.T) {
	h := goldenHello(1, true, 100) // 100 + 148 = 248 <= 300 < 144 + 48 + 182
	gr := EmergencyGreeting{Revision: 1, Limits: Limits{300, 8, 1 << 20, 16}, Cluster: fu(1), Hello: h}
	if _, err := EncodeEmergencyGreeting(gr); err == nil {
		t.Fatal("layout limit below the greeting frame accepted")
	}
	gr.Limits.Message = HeaderSize + helloSize + 182
	if _, err := EncodeEmergencyGreeting(gr); err != nil {
		t.Fatalf("exact greeting frame limit: %v", err)
	}
}
