package authz

import (
	"crypto/sha256"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/transport"
)

// Other lifetimes of the authority-bound nodes A and B.
var (
	staleA = record.Launch{Node: nodeA.Node, Incarnation: id(0x46)}
	staleB = record.Launch{Node: nodeB.Node, Incarnation: id(0x68)}
)

func isStale(l record.Launch) bool { return l == staleA || l == staleB }

// roleCase is one frame from sender to receiver and its expected verdict.
type roleCase struct {
	name             string
	sender, receiver record.Launch
	frame            func(t *testing.T, session record.UUID) transport.Frame
	ok               bool
}

// checkBothSides checks a case from the receiver (incoming) and, when neither
// side is a stale lifetime, from the sender (outgoing). Each side has READY
// with every permitted role, so only the role and kind rules decide.
func checkBothSides(t *testing.T, c roleCase) {
	t.Helper()
	session := id(0xd0)
	f := c.frame(t, session)
	if isStale(c.sender) || isStale(c.receiver) {
		checkStale(t, c, session, f)
		return
	}
	r := installedFor(t, c.receiver)
	ready(t, r, c.sender, session)
	if err := r.Check(ident(c.sender), f, transport.Incoming); (err == nil) != c.ok {
		t.Errorf("incoming %s: err=%v want ok=%v", c.name, err, c.ok)
	}
	s := installedFor(t, c.sender)
	ready(t, s, c.receiver, session)
	if err := s.Check(ident(c.receiver), f, transport.Outgoing); (err == nil) != c.ok {
		t.Errorf("outgoing %s: err=%v want ok=%v", c.name, err, c.ok)
	}
}

// checkStale: a stale A or B lifetime can neither negotiate nor be checked.
func checkStale(t *testing.T, c roleCase, session record.UUID, f transport.Frame) {
	t.Helper()
	if c.ok {
		t.Fatalf("%s: a stale case must be denied", c.name)
	}
	if isStale(c.receiver) {
		if _, err := New(c.receiver); err != nil {
			t.Fatal(err)
		}
	}
	r := installedFor(t, c.receiver)
	d, _ := r.Advertise()
	if err := r.Negotiate(ident(c.sender), session, d); err == nil && isStale(c.sender) {
		t.Errorf("%s: stale lifetime negotiated", c.name)
	}
	if err := r.Check(ident(c.sender), f, transport.Incoming); err == nil {
		t.Errorf("incoming %s: stale lifetime accepted", c.name)
	}
	if !isStale(c.sender) {
		s := installedFor(t, c.sender)
		if err := s.Negotiate(ident(c.receiver), session, d); err == nil {
			t.Errorf("%s: negotiated with a stale peer", c.name)
		}
		if err := s.Check(ident(c.receiver), f, transport.Outgoing); err == nil {
			t.Errorf("outgoing %s: sent to a stale lifetime", c.name)
		}
	}
}

func ctl(kind string, sender, receiver record.Launch, ok bool) roleCase {
	return roleCase{kind, sender, receiver, func(t *testing.T, s record.UUID) transport.Frame { return control(t, kind, sender, receiver, s) }, ok}
}

// TestControlRoleKindIncarnationTable walks role x kind x incarnation for
// every control kind.
func TestControlRoleKindIncarnationTable(t *testing.T) {
	for _, c := range []roleCase{
		ctl("manifest", nodeO, nodeA, true),
		ctl("ready", nodeC, nodeB, true),
		ctl("cancel", nodeO, nodeA, true),       // ORIGIN -> SEQUENCER
		ctl("cancel", nodeA, nodeO, false),      // sequencer is not the receiver
		ctl("cancel", nodeO, nodeC, false),      // C is not the sequencer
		ctl("cancel", nodeB, nodeA, true),       // B originates too
		ctl("reply", nodeA, nodeO, true),        // SEQUENCER -> ORIGIN
		ctl("reply", nodeC, nodeO, false),       // only A replies
		ctl("cancelreply", nodeA, nodeC, true),  // replica as origin
		ctl("cancelreply", nodeB, nodeO, false), // B is not the sequencer
		ctl("durable", nodeO, nodeA, true),      // O != A: M = A
		ctl("durable", nodeO, nodeB, false),     // B is not M for O != A
		ctl("durable", nodeA, nodeB, true),      // O = A: M = B
		ctl("durable", nodeA, nodeC, false),     // C is never M
		ctl("durable", nodeC, nodeB, false),     // M for C is A, not B
		ctl("published", nodeA, nodeO, true),    // SEQUENCER -> origin
		ctl("published", nodeB, nodeO, false),   // only A publishes
		ctl("read", nodeO, nodeA, true),         // READER -> SEQUENCER
		ctl("read", nodeO, nodeC, false),        // reads route to A only
		ctl("readreply", nodeA, nodeO, true),    // SEQUENCER -> READER
		ctl("readreply", nodeC, nodeO, false),   // a replica does not answer
		ctl("cancel", nodeO, staleA, false),     // stale sequencer incarnation
		ctl("reply", staleA, nodeO, false),      // stale sequencer incarnation
		ctl("durable", nodeA, staleB, false),    // stale partner incarnation
		ctl("ready", staleB, nodeC, false),      // stale partner incarnation
	} {
		checkBothSides(t, c)
	}
}

func dat(name string, sender, receiver record.Launch, build func(testing.TB) record.NormalRecord, ok bool) roleCase {
	return roleCase{name, sender, receiver, func(t *testing.T, s record.UUID) transport.Frame {
		return normal(t, transport.Data, transport.Live, sender, receiver, s, build(t))
	}, ok}
}

// TestDataRoleKindIncarnationTable walks the live (Live class) DATA kinds by
// role and incarnation: a grant goes only from A to the origin it names, under
// the installed authority; a selection only from A (B is refused); each
// origin record only from its creator to that origin's M (A for O != A, B for
// O = A). Every row is checked on both sides, and a stale B incarnation is
// refused as receiver. Bulk historical forwarding is covered in
// TestDataRules and TestHistoricalNeedsDeclaredForwarderAfterReady.
func TestDataRoleKindIncarnationTable(t *testing.T) {
	grantO := func(t testing.TB) record.NormalRecord { return grantRecord(t, authority(), nodeO) }
	grantA := func(t testing.TB) record.NormalRecord { return grantRecord(t, authority(), nodeA) }
	selA := func(t testing.TB) record.NormalRecord { return selectionRecord(t, nodeA) }
	selB := func(t testing.TB) record.NormalRecord { return selectionRecord(t, nodeB) }
	cases := []roleCase{
		dat("grant A->O", nodeA, nodeO, grantO, true),
		dat("grant for A sent to B", nodeA, nodeB, grantA, false),     // grant names A, not B
		dat("grant for O sent to C", nodeA, nodeC, grantO, false),     // OriginLaunch != receiver
		dat("grant forwarded live O->A", nodeO, nodeA, grantO, false), // not created by sender
		dat("grant under other authority", nodeA, nodeO, func(t testing.TB) record.NormalRecord {
			next := authority()
			next.ManifestVersion = 2
			return grantRecord(t, next, nodeO)
		}, false),
		dat("selection A->O", nodeA, nodeO, selA, true),
		dat("selection A->C", nodeA, nodeC, selA, true),
		dat("selection by B", nodeB, nodeO, selB, false), // B is not the sequencer
		dat("selection A->stale B", nodeA, staleB, selA, false),
	}
	for _, c := range cases {
		checkBothSides(t, c)
	}
	for _, c := range originRecordCases() {
		checkBothSides(t, c)
	}
}

// originRecordCases: every origin record goes only to the sender's M.
func originRecordCases() []roleCase {
	var cases []roleCase
	for kind, build := range map[string]func(testing.TB, record.Launch) record.NormalRecord{
		"open": func(_ testing.TB, l record.Launch) record.NormalRecord { return openRecord(l) },
		"seal": sealRecord, "choice": choiceRecord, "fragment": fragmentRecord, "result": resultRecord,
	} {
		for _, row := range []struct {
			sender, receiver record.Launch
			ok               bool
		}{
			{nodeO, nodeA, true},  // O != A: M = A
			{nodeA, nodeB, true},  // O = A: M = B
			{nodeO, nodeB, false}, // B is not M for O != A
			{nodeO, nodeC, false}, // C is never M
			{nodeA, nodeC, false}, // M for A is B
			{nodeA, nodeO, false}, // reverse direction: O is not M
			{nodeA, staleB, false},
		} {
			sender := row.sender
			cases = append(cases, dat(kind+" "+hexNode(row.sender)+"->"+hexNode(row.receiver), row.sender, row.receiver,
				func(t testing.TB) record.NormalRecord { return build(t, sender) }, row.ok))
		}
	}
	return cases
}

func hexNode(l record.Launch) string {
	return string("0123456789abcdef"[l.Node[15]>>4]) + string("0123456789abcdef"[l.Node[15]&15])
}

func mutation() record.Mutation {
	tm := record.Time{Seconds: 1}
	object := record.ObjectID{Home: id(0x11), Allocation: record.UUID{0x77, 0x77, 0x77, 0x77, 0x77, 0x77, 0x47, 0x77, 0x87, 0x77, 0x77, 0x77, 0x77, 0x77, 0x77, 0x77}}
	after := record.Metadata{Revision: 4, Type: 1, UID: 1000, GID: 1000, Mode: 0644, Size: 5, Nlink: 1, Atime: tm, Mtime: tm, Ctime: tm}
	chosen := []record.ObjectEdit{{Object: object, ExpectedRevision: 3, After: after}}
	return record.Mutation{Intent: record.Intent{Kind: 8, Arguments: record.Write{Object: object, Offset: 2, Data: []byte{1}}, SelectedMetadata: chosen}, Redo: record.Redo{Objects: chosen},
		Authorizations: []record.Authorization{{Object: object, ObjectRevision: 3, View: id(0x56), PolicyRevision: 1, Credentials: record.Credentials{UID: 1000, GID: 1000, Groups: []uint32{1000}}}}}
}

// grantRecord is A's grant for origin under authority a; M is B for O=A.
func grantRecord(t testing.TB, a record.NormalAuthority, origin record.Launch) record.NormalRecord {
	t.Helper()
	h, err := record.NormalAuthorityHash(a)
	if err != nil {
		t.Fatal(err)
	}
	recipient := a.Sequencer
	if origin == a.Sequencer {
		recipient = a.OwnerPartner
	}
	m := mutation()
	doc := record.RequestDocument{Class: 2, Internal: &record.InternalRequest{Version: 1, ID: record.RequestID{Session: fsapi.SessionID{Principal: record.Principal{Realm: id(0x11), Subject: "u"}, Anchor: id(0x22), Nonce: id(0x33)}, Number: 1}, NamespaceVolume: id(0x11), View: id(0x55), Intent: m.Intent}}
	g := record.NormalGrant{Authority: a, Slot: record.OrderedSlot{Authority: h, Sequencer: a.Sequencer, Serial: 1}, Baseline: sha256.Sum256([]byte("baseline")), Origin: stream(origin.Node), OriginLaunch: origin, Recipient: recipient,
		Operation: id(0x70), Document: doc, Credentials: m.Authorizations[0].Credentials, Mutation: m, Result: record.GrantResult{AcceptedBytes: 1}, NoEffectResult: record.GrantResult{Code: 1}}
	return record.NormalRecord{Stream: stream(a.Sequencer.Node), Sequence: 1, Operation: id(0x70), Creator: a.Sequencer, Payload: g}
}

// selectionRecord is a COMMIT certificate created by the slot's sequencer.
func selectionRecord(t testing.TB, sequencer record.Launch) record.NormalRecord {
	slot := record.OrderedSlot{Authority: authHash(t), Sequencer: sequencer, Serial: 1}
	p := record.SlotSelection{Grant: ref(sequencer, 1, record.NormalGrantKind), Slot: slot, Outcome: 1, Choice: ref(nodeO, 2, record.NormalChoiceKind), Acceptance: ref(sequencer, 3, record.NormalAcceptanceKind), Volumes: []record.UUID{id(0x11)}}
	return record.NormalRecord{Stream: stream(sequencer.Node), Sequence: 4, Operation: id(0x70), Creator: sequencer, Payload: p}
}

func originRecord(l record.Launch, seq uint64, p any) record.NormalRecord {
	return record.NormalRecord{Stream: stream(l.Node), Sequence: seq, Operation: id(0x70), Creator: l, Payload: p}
}

func sealRecord(_ testing.TB, l record.Launch) record.NormalRecord {
	return originRecord(l, 2, record.OriginSeal{Segment: id(0x74), First: 1, Last: 1, Bytes: 1, SHA256: sha256.Sum256([]byte("seal"))})
}

func choiceRecord(t testing.TB, l record.Launch) record.NormalRecord {
	return originRecord(l, 3, record.OriginChoice{Grant: ref(nodeA, 1, record.NormalGrantKind), Slot: record.OrderedSlot{Authority: authHash(t), Sequencer: nodeA, Serial: 1}, Choice: 2, Fragment: []record.NormalRef{ref(l, 2, record.NormalFragmentKind)}})
}

func fragmentRecord(t testing.TB, l record.Launch) record.NormalRecord {
	b, err := record.EncodeNormal(grantRecord(t, authority(), l))
	if err != nil {
		t.Fatal(err)
	}
	return originRecord(l, 2, record.OriginFragment{GrantBytes: b})
}

func resultRecord(t testing.TB, l record.Launch) record.NormalRecord {
	return originRecord(l, 4, record.NormalResult{Grant: ref(nodeA, 1, record.NormalGrantKind), Selected: selected(t), Value: record.GrantResult{AcceptedBytes: 1}})
}
