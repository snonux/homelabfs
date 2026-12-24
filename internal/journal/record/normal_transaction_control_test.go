package record

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"reflect"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
)

func txnOriginal() OriginalRequest {
	end := func(names ...string) Endpoint {
		return Endpoint{Volume: fixtureUUID(0x11), View: fixtureUUID(0x12), Components: names}
	}
	return OriginalRequest{Version: 1, ID: fixtureRequestID(), Operation: 1, Source: end("a", "b"), Destination: end("c"), Replacement: 1}
}

// txnOriginalParents is a version 2 request that names both parents.
func txnOriginalParents() OriginalRequest {
	o, source, destination := txnOriginal(), fixtureParent(), ObjectID{Home: fixtureUUID(0x11), Allocation: fixtureUUID(0x79)}
	o.Version, o.SourceParentObject, o.DestinationParentObject = 2, &source, &destination
	return o
}

func txnDigest(o OriginalRequest) Hash {
	b, err := EncodeOriginal(o)
	if err != nil {
		panic(err)
	}
	return sha256.Sum256(b)
}

// A request document, as in a v1 claim or a kind 3 grant, is of version 1.
func TestRequestDocumentRefusesVersion2(t *testing.T) {
	for _, r := range []OriginalRequest{txnOriginal(), txnOriginalParents()} {
		b, err := marshal(r)
		if err != nil {
			t.Fatal(err)
		}
		_, err = marshal(RequestDocument{Class: 1, Original: &r})
		var d RequestDocument
		decoded := unmarshal(append([]byte{1}, b...), &d, false)
		if want := r.Version == 1; (err == nil) != want || (decoded == nil) != want {
			t.Fatalf("version %d: encode %v, decode %v", r.Version, err, decoded)
		}
	}
}

func txnDecision() TransactionDecision {
	coordinator, generation, configuration := fixtureUUID(0x22), fixtureUUID(0x23), fixtureUUID(0x24)
	return TransactionDecision{Coordinator: coordinator, Generation: generation, Configuration: configuration, Epoch: 7, Term: 2,
		Record: Position{Volume: coordinator, Generation: generation, Configuration: configuration, Epoch: 7, Sequence: 5}, Digest: Hash{0xd1}}
}

// txnCommitted is a commit whose anchor and coordinator are volume 0x22 and
// whose object and replaced object live in 0x11.
func txnCommitted() TransactionAnswer {
	replaced := ObjectID{Home: fixtureUUID(0x11), Allocation: fixtureUUID(0x78)}
	return TransactionAnswer{Ask: fixtureUUID(0xe1), ID: fixtureRequestID(), Claimed: true, Digest: txnDigest(txnOriginal()), State: uint8(fsapi.Committed),
		Receipt: &TransactionReceipt{Object: fixtureObject(), Replaced: &replaced, Decision: txnDecision(),
			Positions: Vector{{Volume: fixtureUUID(0x11), Generation: fixtureUUID(0x13), Configuration: fixtureUUID(0x14), Epoch: 1}, txnDecision().Record},
			Closure:   fixtureUUID(0x55), Manifest: 3, Generation: 9}}
}

func (f controlFixture) txnSession(op uint8, through uint64, end bool) TransactionSession {
	operations := []UUID{fixtureUUID(0xf1), fixtureUUID(0xf2)}
	if op != TransactionRegister && (through == 0 || !end) {
		operations = operations[:1]
	}
	return TransactionSession{Ask: fixtureUUID(0xe1), Op: op, Operations: operations, Session: fixtureRequestID().Session, Through: through, Close: end, Credentials: f.g.Credentials}
}

// transactions is at least one valid body of each of the kinds 40 to 46.
func (f controlFixture) transactions() []NormalControl {
	ask, id := fixtureUUID(0xe1), fixtureRequestID()
	aborted := txnDecision()
	return []NormalControl{
		{f.oa, TransactionExecute{Ask: ask, Operation: fixtureUUID(0xf1), Original: txnOriginal(), Credentials: f.g.Credentials}},
		{f.oa, TransactionCancel{Ask: ask, ID: id, Credentials: f.g.Credentials}},
		{f.oa, TransactionStatus{Ask: ask, ID: id, Credentials: f.g.Credentials}},
		{f.oa, f.txnSession(TransactionRegister, 0, false)},
		{f.oa, f.txnSession(TransactionRetire, 4, false)},
		{f.oa, f.txnSession(TransactionRetire, 0, true)},
		{f.ao, txnCommitted()},
		{f.ao, TransactionAnswer{Ask: ask, ID: id, State: uint8(fsapi.Rejected), Code: uint8(fsapi.UnknownID)}},
		{f.ao, TransactionAnswer{Ask: ask, ID: id, Claimed: true, State: uint8(fsapi.Pending), Stage: uint8(fsapi.Deciding)}},
		{f.ao, TransactionAnswer{Ask: ask, ID: id, Claimed: true, State: uint8(fsapi.Aborted), Code: uint8(fsapi.AbortRequested), Abort: &aborted}},
		{f.ao, TransactionAnswer{Ask: ask, ID: id, State: uint8(fsapi.Indeterminate), Uncertainty: uint8(fsapi.MissingHistory)}},
		{f.ao, TransactionAnswer{Ask: ask, ID: id, State: uint8(fsapi.RetiredID)}},
		{f.ao, TransactionSessionAnswer{Ask: ask, Session: id.Session, State: uint8(fsapi.SessionReady), RetiredThrough: 4}},
		{f.ao, TransactionRefusal{Ask: ask, Kind: ControlTransactionExecuteKind, Reason: TransactionNoService}},
		{f.oa, TransactionExecute{Ask: ask, Operation: fixtureUUID(0xf1), Original: txnOriginalParents(), Credentials: f.g.Credentials}},
		{f.oa, f.txnSession(TransactionRetire, 4, true)},
		{f.ao, TransactionRefusal{Ask: ask, Kind: ControlTransactionExecuteKind, Reason: 255}}, // of a later version
	}
}

func TestTransactionControlRoundTrip(t *testing.T) {
	seen := map[uint16]bool{}
	for i, c := range newControlFixture(t).transactions() {
		b, err := EncodeControl(c)
		if err != nil {
			t.Fatalf("%d %T: %v", i, c.Payload, err)
		}
		kind := binary.BigEndian.Uint16(b[12:])
		seen[kind] = true
		if !bytes.Equal(b[:12], []byte("HFSNCTL\x00\x00\x03\x00\x00")) || !TransactionControl(c.Payload) {
			t.Fatalf("%T: envelope %x", c.Payload, b[:16])
		}
		back, err := DecodeControl(b)
		if err != nil {
			t.Fatalf("%T: %v", c.Payload, err)
		}
		if again, err := EncodeControl(back); err != nil || !bytes.Equal(again, b) {
			t.Fatalf("%T: second encoding differs: %v", c.Payload, err)
		}
		if _, err := DecodeNormal(b); err == nil {
			t.Fatalf("%T: a record reader accepted it", c.Payload)
		}
		for n := range b {
			short := bytes.Clone(b[:n])
			if n > 28 { // valid lengths and checksum, so that the schema refuses it
				binary.BigEndian.PutUint32(short[16:], uint32(n))
				binary.BigEndian.PutUint32(short[20:], uint32(n-28))
				fixCRC(short)
			}
			if _, err := DecodeControl(short); err == nil {
				t.Fatalf("%T: truncation to %d accepted", c.Payload, n)
			}
		}
	}
	for kind := uint16(40); kind <= 46; kind++ {
		if !seen[kind] {
			t.Fatalf("kind %d not covered", kind)
		}
	}
	for _, c := range newControlFixture(t).all() {
		if TransactionControl(c.Payload) {
			t.Fatalf("%T counted as a transaction kind", c.Payload)
		}
	}
}

// txnLiteral is a TransactionStatus frame written down without the codec.
func txnLiteral() []byte {
	u := func(b byte) []byte { return bytes.Repeat([]byte{b}, 16) }
	n := func(v uint32) []byte { return binary.BigEndian.AppendUint32(nil, v) }
	body := bytes.Join([][]byte{
		bytes.Repeat([]byte{0xa1}, 32), u(11), u(5), u(8), u(9), u(10), u(12), // header
		u(0xe1),                                      // Ask
		u(0x11), n(1), []byte("u"), u(0x22), u(0x33), // principal, anchor, nonce
		{0, 0, 0, 0, 0, 0, 0, 1},           // request number
		n(1000), n(1001), n(2), n(4), n(7), // UID, GID, groups
	}, nil)
	b := append([]byte("HFSNCTL\x00\x00\x03\x00\x00\x00\x2a\x00\x00"), n(uint32(28+len(body)))...)
	b = append(append(append(b, n(uint32(len(body)))...), body...), 0, 0, 0, 0)
	fixCRC(b)
	return b
}

func TestTransactionControlLiteral(t *testing.T) {
	b := txnLiteral()
	if sum := sha256.Sum256(b); hex.EncodeToString(sum[:]) != "0e9308ea315eff055680ebe37f533235c23fc633bcd790eaffff65fe9ff97f04" {
		t.Fatalf("literal changed: %d bytes, %x", len(b), sum)
	}
	h := ControlHeader{Closure: fixtureUUID(11), Sender: Launch{fixtureUUID(5), fixtureUUID(8)}, Receiver: Launch{fixtureUUID(9), fixtureUUID(10)}, Session: fixtureUUID(12)}
	for i := range h.Authority {
		h.Authority[i] = 0xa1
	}
	want := NormalControl{h, TransactionStatus{Ask: fixtureUUID(0xe1), ID: fixtureRequestID(), Credentials: Credentials{UID: 1000, GID: 1001, Groups: []uint32{4, 7}}}}
	if got, err := EncodeControl(want); err != nil || !bytes.Equal(got, b) {
		t.Fatalf("encoder disagrees with the literal: %v\n%x\n%x", err, got, b)
	}
	if got, err := DecodeControl(b); err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("decoder disagrees with the literal: %v\n%+v", err, got)
	}
}

func TestTransactionControlRefusals(t *testing.T) {
	f := newControlFixture(t)
	execute := func(edit func(*TransactionExecute)) any {
		v := TransactionExecute{Ask: fixtureUUID(0xe1), Operation: fixtureUUID(0xf1), Original: txnOriginal(), Credentials: f.g.Credentials}
		edit(&v)
		return v
	}
	session := func(op uint8, through uint64, end bool, operations ...UUID) any {
		v := f.txnSession(op, through, end)
		v.Operations = operations
		return v
	}
	most := make([]UUID, MaxTransactionOperations+1)
	for i := range most {
		most[i] = fixtureUUID(byte(i + 1))
	}
	if _, err := EncodeControl(NormalControl{f.oa, session(TransactionRegister, 0, false, most[1:]...)}); err != nil {
		t.Fatalf("a session of the largest authority: %v", err)
	}
	answer := func(edit func(*TransactionAnswer)) any { v := txnCommitted(); edit(&v); return v }
	refusal := TransactionRefusal{Ask: fixtureUUID(0xe1), Kind: ControlTransactionStatusKind, Reason: TransactionNoService}
	groups := make([]uint32, 1025)
	for i := range groups {
		groups[i] = uint32(i)
	}
	positions := make(Vector, 65)
	for i := range positions {
		positions[i] = Position{Volume: fixtureUUID(byte(i + 1)), Generation: fixtureUUID(1), Configuration: fixtureUUID(1), Epoch: 1}
	}
	for name, payload := range map[string]any{
		"no ask":               execute(func(v *TransactionExecute) { v.Ask = UUID{} }),
		"no request number":    execute(func(v *TransactionExecute) { v.Original.ID.Number = 0 }),
		"unknown operation":    execute(func(v *TransactionExecute) { v.Original.Operation = 3 }),
		"request version 0":    execute(func(v *TransactionExecute) { v.Original.Version = 0 }),
		"request version 3":    execute(func(v *TransactionExecute) { v.Original = txnOriginalParents(); v.Original.Version = 3 }),
		"parents in version 1": execute(func(v *TransactionExecute) { v.Original = txnOriginalParents(); v.Original.Version = 1 }),
		"no operation":         execute(func(v *TransactionExecute) { v.Operation = UUID{} }),
		"no path":              execute(func(v *TransactionExecute) { v.Original.Source.Components = nil }),
		"dot dot":              execute(func(v *TransactionExecute) { v.Original.Source.Components = []string{".."} }),
		"257 components": execute(func(v *TransactionExecute) {
			v.Original.Source.Components = strings.Split(strings.Repeat("a,", 256)+"a", ",")
		}),
		"a name of 256":            execute(func(v *TransactionExecute) { v.Original.Source.Components = []string{strings.Repeat("a", 256)} }),
		"a subject of 1025":        execute(func(v *TransactionExecute) { v.Original.ID.Session.Principal.Subject = strings.Repeat("s", 1025) }),
		"1025 groups":              execute(func(v *TransactionExecute) { v.Credentials.Groups = groups }),
		"unsorted groups":          execute(func(v *TransactionExecute) { v.Credentials.Groups = []uint32{2, 1} }),
		"cancel without an ID":     TransactionCancel{Ask: fixtureUUID(0xe1), Credentials: f.g.Credentials},
		"status without an anchor": TransactionStatus{Ask: fixtureUUID(0xe1), ID: RequestID{Number: 1}, Credentials: f.g.Credentials},
		"operation zero":           f.txnSession(0, 0, false),
		"operation three":          f.txnSession(3, 1, false),
		"register with a floor":    f.txnSession(TransactionRegister, 1, false),
		"register and close":       f.txnSession(TransactionRegister, 0, true),
		"retire nothing":           f.txnSession(TransactionRetire, 0, false),
		"register, no operation":   session(TransactionRegister, 0, false),
		"register, no affinity":    session(TransactionRegister, 0, false, most[:1]...),
		"66 operations":            session(TransactionRegister, 0, false, most...),
		"an operation twice":       session(TransactionRegister, 0, false, most[0], most[1], most[0]),
		"a zero operation":         session(TransactionRegister, 0, false, most[0], UUID{}),
		"floor with two":           session(TransactionRetire, 4, false, most[:2]...),
		"tombstone with two":       session(TransactionRetire, 0, true, most[:2]...),
		"floor and tombstone, one": session(TransactionRetire, 4, true, most[:1]...),
		"commit without receipt":   answer(func(v *TransactionAnswer) { v.Receipt = nil }),
		"commit without claim":     answer(func(v *TransactionAnswer) { v.Claimed, v.Digest = false, Hash{} }),
		"commit with a code":       answer(func(v *TransactionAnswer) { v.Code = 1 }),
		"state zero":               answer(func(v *TransactionAnswer) { v.State, v.Receipt = 0, nil }),
		"state seven":              answer(func(v *TransactionAnswer) { v.State, v.Receipt = 7, nil }),
		"code eighteen":            answer(func(v *TransactionAnswer) { v.State, v.Code, v.Receipt = 1, 18, nil }),
		"no anchor position":       answer(func(v *TransactionAnswer) { v.Receipt.Positions = v.Receipt.Positions[:1] }),
		"unsorted positions":       answer(func(v *TransactionAnswer) { p := v.Receipt.Positions; p[0], p[1] = p[1], p[0] }),
		"65 positions":             answer(func(v *TransactionAnswer) { v.Receipt.Positions = positions }),
		"decision out of its slot": answer(func(v *TransactionAnswer) { v.Receipt.Decision.Record.Epoch++ }),
		"abort without decision":   TransactionAnswer{Ask: fixtureUUID(0xe1), ID: fixtureRequestID(), Claimed: true, State: uint8(fsapi.Aborted), Code: 1},
		"ready with a code":        TransactionSessionAnswer{Ask: fixtureUUID(0xe1), Session: fixtureRequestID().Session, State: 1, Code: 1},
		"session state six":        TransactionSessionAnswer{Ask: fixtureUUID(0xe1), Session: fixtureRequestID().Session, State: 6},
		"refusal of an answer":     func() any { v := refusal; v.Kind = ControlTransactionAnswerKind; return v }(),
		"refusal without a reason": func() any { v := refusal; v.Reason = 0; return v }(),
	} {
		if _, err := EncodeControl(NormalControl{f.oa, payload}); err == nil {
			t.Errorf("%s: encoded", name)
		}
	}
}

// rawTransaction frames an arbitrary payload with valid lengths and checksum.
func rawTransaction(t testing.TB, h ControlHeader, kind uint16, payload []byte) []byte {
	t.Helper()
	header, err := marshal(h)
	if err != nil {
		t.Fatal(err)
	}
	b, err := normalEnvelope("HFSNCTL\x00", kind, append(header, payload...))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// The limits are checked before anything is allocated: the size of the whole
// body before its first field, and each count against the bytes that are left.
func TestTransactionControlLimits(t *testing.T) {
	f := newControlFixture(t)
	long := make([]string, 256) // the most components, together the most bytes (16384)
	for i := range long {
		long[i] = strings.Repeat("n", 64)
	}
	groups := make([]uint32, 1024)
	for i := range groups {
		groups[i] = uint32(i)
	}
	one := uint64(1)
	execute := TransactionExecute{Ask: fixtureUUID(0xe1), Operation: fixtureUUID(0xf1), Original: txnOriginalParents(), Credentials: Credentials{Groups: groups}}
	object := fixtureObject()
	o := &execute.Original
	o.ID.Session.Principal.Subject = strings.Repeat("s", 1024)
	o.Source.Components, o.Destination.Components, o.ExpectedSource = long, long, &object
	o.SourceParent, o.SourceName, o.DestinationParent, o.DestinationName = &one, &one, &one, &one
	b, err := EncodeControl(NormalControl{f.oa, execute})
	if err != nil {
		t.Fatalf("a request at every limit: %v", err)
	}
	if size := len(b) - 28 - controlHeaderBytes; size != 40251 { // as MaxTransactionControl's comment and the spec say
		t.Fatalf("a request at every limit has %d bytes", size)
	}
	if _, err := DecodeControl(b); err != nil {
		t.Fatal(err)
	}
	for kind := ControlTransactionExecuteKind; kind <= ControlTransactionRefusalKind; kind++ {
		big := rawTransaction(t, f.oa, kind, make([]byte, MaxTransactionControl+1))
		if _, err := DecodeControl(big); err == nil || !strings.Contains(err.Error(), "transaction control size") {
			t.Fatalf("kind %d over the size limit: %v", kind, err)
		}
	}
	// A group count with no groups behind it: only zero is the truth.
	full := txnLiteral()
	fields := full[24+controlHeaderBytes : len(full)-4-12] // up to the count
	for _, count := range []uint32{0, 1, 1024, 1025, 1<<32 - 1} {
		b := rawTransaction(t, f.oa, ControlTransactionStatusKind, binary.BigEndian.AppendUint32(bytes.Clone(fields), count))
		if _, err := DecodeControl(b); (err == nil) != (count == 0) {
			t.Fatalf("%d groups without their bytes: %v", count, err)
		}
	}
}

func TestTransactionAnswerConversion(t *testing.T) {
	f := newControlFixture(t)
	for _, c := range f.transactions() {
		switch a := c.Payload.(type) {
		case TransactionAnswer:
			if got := NewTransactionAnswer(a.Ask, a.Outcome()); !reflect.DeepEqual(got, a) {
				t.Fatalf("outcome %d changed:\n%+v\n%+v", a.State, got, a)
			}
		case TransactionSessionAnswer:
			if got := NewTransactionSessionAnswer(a.Ask, a.Outcome()); got != a {
				t.Fatalf("session outcome changed: %+v", got)
			}
		}
	}
	// A service may list positions in any order; the wire has one.
	o := txnCommitted().Outcome()
	p := o.Result.Positions
	o.Result.Positions = Vector{p[1], p[0]}
	if _, err := EncodeControl(NormalControl{f.ao, NewTransactionAnswer(fixtureUUID(0xe1), o)}); err != nil {
		t.Fatalf("unsorted positions of a valid outcome: %v", err)
	}
	if o.Result.Positions[0] != p[1] {
		t.Fatal("the caller's outcome was sorted in place")
	}
}

func TestCheckTransactionAnswer(t *testing.T) {
	f := newControlFixture(t)
	c := f.transactions()
	execute, cancel, status, session := c[0], c[1], c[2], c[3]
	outcome, sessionOutcome := c[6], c[12]
	refused := func(kind uint16) NormalControl {
		return NormalControl{f.ao, TransactionRefusal{Ask: fixtureUUID(0xe1), Kind: kind, Reason: TransactionNoService}}
	}
	for i, pair := range [][2]NormalControl{{execute, outcome}, {cancel, outcome}, {status, outcome}, {session, sessionOutcome},
		{execute, refused(40)}, {cancel, refused(41)}, {status, refused(42)}, {session, refused(43)}} {
		if err := CheckTransactionAnswer(pair[0], pair[1]); err != nil {
			t.Fatalf("pair %d: %v", i, err)
		}
	}
	answerWith := func(state fsapi.OutcomeState, code fsapi.TransactionCode, digest Hash) NormalControl {
		a := TransactionAnswer{Ask: fixtureUUID(0xe1), ID: fixtureRequestID(), Claimed: digest != Hash{}, Digest: digest, State: uint8(state), Code: uint8(code)}
		if state == fsapi.Pending {
			a.Stage = uint8(fsapi.Deciding)
		}
		if err := a.Outcome().Validate(); err != nil {
			t.Fatalf("fixture: %v", err)
		}
		return NormalControl{f.ao, a}
	}
	mine, others := txnDigest(txnOriginal()), txnDigest(txnOriginalParents())
	unknown := answerWith(fsapi.Rejected, fsapi.UnknownID, Hash{})
	for i, pair := range [][2]NormalControl{{execute, answerWith(fsapi.Pending, 0, mine)}, {execute, answerWith(fsapi.Rejected, fsapi.IDConflict, others)},
		{execute, answerWith(fsapi.Rejected, fsapi.ResourceLimit, Hash{})}, {execute, answerWith(fsapi.RetiredID, 0, Hash{})},
		{status, unknown}, {cancel, unknown}, {status, answerWith(fsapi.Pending, 0, others)}} { // O compares the last one itself
		if err := CheckTransactionAnswer(pair[0], pair[1]); err != nil {
			t.Fatalf("answer %d: %v", i, err)
		}
	}
	otherBytes := txnCommitted()
	otherBytes.Digest = others
	otherAsk, otherID := txnCommitted(), txnCommitted()
	otherAsk.Ask = fixtureUUID(0xe2)
	otherID.ID.Number = 2
	otherSession := sessionOutcome.Payload.(TransactionSessionAnswer)
	otherSession.Session.Nonce = fixtureUUID(0x34)
	header := f.ao
	header.Session = fixtureUUID(0xc1)
	for name, pair := range map[string][2]NormalControl{
		"a commit of other bytes":  {execute, {f.ao, otherBytes}},
		"pending with other bytes": {execute, answerWith(fsapi.Pending, 0, others)},
		"a conflict with itself":   {execute, answerWith(fsapi.Rejected, fsapi.IDConflict, mine)},
		"unknown to an execute":    {execute, unknown},
		"another ask":              {execute, {f.ao, otherAsk}},
		"another transaction":      {execute, {f.ao, otherID}},
		"another session id":       {session, {f.ao, otherSession}},
		"another wire session":     {execute, {header, outcome.Payload}},
		"the same direction":       {execute, {f.oa, outcome.Payload}},
		"an outcome for a session": {session, outcome},
		"a session for an outcome": {execute, sessionOutcome},
		"a refusal of another":     {execute, refused(41)},
		"an answer to an answer":   {outcome, outcome},
		"another kind":             {execute, {f.ao, RequestReply{Operation: f.g.Operation, State: 1}}},
	} {
		if CheckTransactionAnswer(pair[0], pair[1]) == nil {
			t.Errorf("%s accepted", name)
		}
	}
}

// FuzzTransactionControl takes a kind and the bytes after the header, so that
// every input passes the envelope and reaches the schemas of kinds 40 to 46.
func FuzzTransactionControl(f *testing.F) {
	fixture := newControlFixture(f)
	for _, c := range fixture.transactions() {
		b, err := EncodeControl(c)
		if err != nil {
			f.Fatal(err)
		}
		f.Add(uint8(binary.BigEndian.Uint16(b[12:])-ControlTransactionExecuteKind), b[24+controlHeaderBytes:len(b)-4])
	}
	f.Fuzz(func(t *testing.T, kind uint8, payload []byte) {
		if len(payload) > MaxTransactionControl+64 {
			return
		}
		data := rawTransaction(t, fixture.oa, ControlTransactionExecuteKind+uint16(kind%7), payload)
		c, err := DecodeControl(data)
		if err != nil {
			return
		}
		if len(payload) > MaxTransactionControl {
			t.Fatal("over the size limit")
		}
		if again, err := EncodeControl(c); err != nil || !bytes.Equal(again, data) {
			t.Fatalf("not canonical: %v", err)
		}
		if a, ok := c.Payload.(TransactionAnswer); ok {
			if again, err := EncodeControl(NormalControl{c.Header, NewTransactionAnswer(a.Ask, a.Outcome())}); err != nil || !bytes.Equal(again, data) {
				t.Fatalf("the outcome lost something: %v", err)
			}
		}
	})
}
