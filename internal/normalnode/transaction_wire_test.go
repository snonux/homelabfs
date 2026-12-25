package normalnode

import (
	"errors"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/origin"
	"git.buetow.org/homelabfs/internal/sim"
	"git.buetow.org/homelabfs/internal/transport"
)

func transactionAsks(seed uint64) []any {
	id := record.RequestID{Session: fsapi.SessionID{Principal: record.Principal{Realm: sim.UUID(seed, "realm"), Subject: "u"}, Anchor: sim.UUID(seed, "anchor"), Nonce: sim.UUID(seed, "nonce")}, Number: 1}
	end := record.Endpoint{Volume: id.Session.Anchor, View: sim.UUID(seed, "view"), Components: []string{"a"}}
	return []any{
		record.TransactionExecute{Ask: sim.UUID(seed, "ask/execute"), Operation: sim.UUID(seed, "operation"), Original: record.OriginalRequest{Version: 1, ID: id, Operation: 1, Source: end, Destination: end, Replacement: 1}},
		record.TransactionCancel{Ask: sim.UUID(seed, "ask/cancel"), ID: id},
		record.TransactionStatus{Ask: sim.UUID(seed, "ask/status"), ID: id},
		record.TransactionSession{Ask: sim.UUID(seed, "ask/session"), Op: record.TransactionRetire, Operations: []record.UUID{sim.UUID(seed, "operation")}, Session: id.Session, Close: true},
	}
}

// admitTransactions makes the nodes offer the transaction feature.
func admitTransactions(w *simWorld, nodes ...int) {
	for _, m := range nodes {
		w.nodes[m].r.Authorizer().AdmitTransactionRequests()
	}
}

func (n *memNet) observed() []record.NormalControl {
	n.mu.Lock()
	defer n.mu.Unlock()
	return append([]record.NormalControl(nil), n.replies...)
}

// refusalOf checks that got is A's refusal by name of the ask C sent.
func refusalOf(t *testing.T, ask, got record.NormalControl) {
	t.Helper()
	if r, ok := got.Payload.(record.TransactionRefusal); !ok || r.Reason != record.TransactionNoService {
		t.Fatalf("%T answered with %+v", ask.Payload, got.Payload)
	}
	if err := record.CheckTransactionAnswer(ask, got); err != nil {
		t.Fatalf("%T: %v", ask.Payload, err)
	}
}

// A without a transaction service refuses each of the four asks by name and
// keeps the session, which still carries other requests. The answers never
// ask back.
func TestTransactionAsksAreRefusedByName(t *testing.T) {
	w, n := newCarrierWorld(t, 41, true)
	w.install()
	admitTransactions(w, roleA, roleB, roleC)
	n.open(roleA, roleB)
	ac := n.open(roleA, roleC)
	a, c := w.nodes[roleA].r, w.nodes[roleC].r
	for i, payload := range transactionAsks(41) {
		if err := n.send(roleC, roleA, payload); err != nil {
			t.Fatalf("%T: %v", payload, err)
		}
		n.settle()
		got := n.observed()
		if len(got) != i+1 {
			t.Fatalf("%T: %d answers", payload, len(got))
		}
		refusalOf(t, record.NormalControl{Header: n.b.header(roleC, roleA), Payload: payload}, got[i])
	}
	if err := errors.Join(n.carriers[roleA].LastError(), n.carriers[roleC].LastError()); err != nil {
		t.Fatal(err)
	}
	if !a.SessionReady(ac) || !c.SessionReady(ac) {
		t.Fatal("a refusal ended the session")
	}
	n.readWire("after")
	if !a.SessionReady(ac) {
		t.Fatal("the session does not go on")
	}
	cl, err := a.roles.closureFor(a.hash)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := cl.published.Newest(); ok {
		t.Fatal("a refused ask published something")
	}
}

// Without the feature an ask never leaves the sender, which learns it at once
// and keeps the session. One that comes all the same ends the session, as an
// unknown kind always did.
func TestTransactionAskWithoutTheFeature(t *testing.T) {
	w, n, ac := carried(t, 42, true)
	a, c := w.nodes[roleA].r, w.nodes[roleC].r
	n.mu.Lock()
	before := len(n.sent)
	n.mu.Unlock()
	for _, payload := range transactionAsks(42) {
		if err := n.send(roleC, roleA, payload); !errors.Is(err, origin.ErrNotSent) {
			t.Fatalf("%T: %v", payload, err)
		}
	}
	n.settle()
	n.mu.Lock()
	after := len(n.sent)
	n.mu.Unlock()
	if after != before || !a.SessionReady(ac) || !c.SessionReady(ac) {
		t.Fatalf("%d envelopes sent; READY %v and %v", after-before, a.SessionReady(ac), c.SessionReady(ac))
	}
	if err := n.carriers[roleA].Deliver(transport.Live, n.forge(ac, roleC, roleA, transactionAsks(42)[0])); err != nil {
		t.Fatal(err)
	}
	n.settle()
	if err := n.carriers[roleA].LastError(); err == nil || !strings.Contains(err.Error(), "inbound refused") || a.SessionReady(ac) {
		t.Fatalf("a forged ask left the session READY: %v", err)
	}
	if len(n.observed()) != 0 {
		t.Fatal("a forged ask was answered")
	}
}

// The same over real sockets: the refusal comes back on the live connection.
func TestTransactionAsksOverSockets(t *testing.T) {
	w, mem := newCarrierWorld(t, 43, true)
	admitTransactions(w, roleA, roleB, roleC)
	s := newSocketNetOver(t, w, mem, true, func(int, *transport.Config) {})
	s.open(roleA, roleB)
	ca, _ := s.open(roleC, roleA)
	a, c := w.nodes[roleA], w.nodes[roleC]
	header, err := c.r.sessionHeader(ca)
	if err != nil {
		t.Fatal(err)
	}
	for i, payload := range transactionAsks(43) {
		ask := record.NormalControl{Header: header, Payload: payload}
		if err := s.carriers[roleC].Control(t.Context(), a.launch, ask); err != nil {
			t.Fatalf("%T: %v", payload, err)
		}
		s.await("A's refusal", func() bool { return len(mem.observed()) > i })
		refusalOf(t, ask, mem.observed()[i])
	}
	if !a.r.SessionReady(ca) || !c.r.SessionReady(ca) {
		t.Fatal("a refusal ended the session")
	}
}

// A node that offers the feature has no session with one that does not, in
// either role of the dial; the pair that agrees is not affected.
func TestTransactionFeatureNeedsBothSides(t *testing.T) {
	w, mem := newCarrierWorld(t, 44, true)
	admitTransactions(w, roleA, roleB)
	s := newSocketNetOver(t, w, mem, true, func(int, *transport.Config) {})
	ab, _ := s.open(roleA, roleB)
	for _, pair := range [][2]int{{roleC, roleA}, {roleA, roleC}} {
		if _, _, err := s.dial(pair[0], pair[1]); err == nil {
			t.Fatalf("node %d got a session with node %d", pair[0], pair[1])
		}
	}
	if !w.nodes[roleA].r.SessionReady(ab) {
		t.Fatal("the refused dial ended another session")
	}
}

// A manifest repeats the descriptor its session negotiated, and one that names
// another is refused.
func TestManifestNamesTheNegotiatedCapability(t *testing.T) {
	for _, on := range []bool{false, true} {
		w, _ := newCarrierWorld(t, 45, true)
		w.install()
		want, other := byte(3), byte(7)
		if on {
			admitTransactions(w, roleA, roleC)
			want, other = other, want
		}
		a, c := w.nodes[roleA], w.nodes[roleC]
		id := sim.UUID(45, "session")
		descriptor, err := a.r.Authorizer().Advertise()
		if err != nil {
			t.Fatal(err)
		}
		if err := errors.Join(a.r.Open(c.identity(), id, descriptor), c.r.Open(a.identity(), id, descriptor)); err != nil {
			t.Fatal(err)
		}
		raw, err := a.r.Manifest(id)
		if err != nil {
			t.Fatal(err)
		}
		m, err := record.DecodeControl(raw)
		if err != nil {
			t.Fatal(err)
		}
		p := m.Payload.(record.SessionManifest)
		if string(p.Capability[:]) != string(descriptor) || p.Capability[23] != want {
			t.Fatalf("manifest names %x", p.Capability)
		}
		p.Capability[23] = other
		m.Payload = p
		lie, err := record.EncodeControl(m)
		if err != nil {
			t.Fatal(err)
		}
		if err := c.r.PeerManifest(id, lie); err == nil || !strings.Contains(err.Error(), "capability") {
			t.Fatalf("a manifest with features %d on a session of %d: %v", other, want, err)
		}
		if err := c.r.PeerManifest(id, raw); err != nil {
			t.Fatal(err)
		}
	}
}
