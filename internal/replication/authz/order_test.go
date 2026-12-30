package authz

import (
	"crypto/sha256"
	"fmt"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/transport"
)

// certificateBody is an OrderCertificates of sender, as if it were the sequencer: the
// codec takes it, so that only the Authorizer can refuse it.
func certificateBody(t *testing.T, sender record.Launch) record.OrderCertificates {
	t.Helper()
	raw, err := record.EncodeNormal(selectionRecord(t, sender))
	if err != nil {
		t.Fatal(err)
	}
	return record.OrderCertificates{Certificates: [][]byte{raw}}
}

// phaseRecord is A's phase grant for origin, with recipient as its memory.
func phaseRecord(t *testing.T, a record.NormalAuthority, origin, recipient record.Launch) record.NormalRecord {
	t.Helper()
	h, err := record.NormalAuthorityHash(a)
	if err != nil {
		t.Fatal(err)
	}
	header := record.TxnSlot{Authority: a, Slot: record.OrderedSlot{Authority: h, Sequencer: a.Sequencer, Serial: 1}, Baseline: sha256.Sum256([]byte("baseline")), Origin: stream(origin.Node), OriginLaunch: origin, Recipient: recipient, NoEffectResult: record.GrantResult{Code: 1}}
	return record.NormalRecord{Stream: stream(a.Sequencer.Node), Sequence: 1, Operation: id(0x70), Creator: a.Sequencer,
		Payload: record.TxnSession{Header: header, Principal: record.Principal{Realm: id(0x60), Subject: "u"}, Anchor: id(0x11), Nonce: id(0x62), State: record.TxnSessionOpen}}
}

// orderCase is one frame and whether it may pass once the session negotiated features 15.
type orderCase struct {
	name             string
	sender, receiver record.Launch
	frame            func(record.UUID) transport.Frame
	ok               bool
}

func orderCases(t *testing.T) (out []orderCase) {
	word := func(sender, receiver record.Launch, ok bool, name string) {
		for _, p := range []record.OrderKnown{{Order: id(0x7e)}, {Order: id(0x7e), Lost: true}} {
			out = append(out, orderCase{"word " + name, sender, receiver, func(s record.UUID) transport.Frame { return transactionFrame(t, sender, receiver, s, p) }, ok})
		}
	}
	word(nodeB, nodeA, true, "B to A")
	word(nodeA, nodeB, false, "A to B")
	word(nodeC, nodeA, false, "C to A")
	word(nodeB, nodeC, false, "B to C")
	certificates := func(sender, receiver record.Launch, ok bool, name string) {
		out = append(out, orderCase{"certificates " + name, sender, receiver, func(s record.UUID) transport.Frame {
			return transactionFrame(t, sender, receiver, s, certificateBody(t, sender))
		}, ok})
	}
	certificates(nodeA, nodeB, true, "A to B")
	certificates(nodeB, nodeA, false, "B to A")
	certificates(nodeA, nodeC, false, "A to C")
	certificates(nodeC, nodeB, false, "C to B")
	start := func(sender, receiver record.Launch, asks, says bool, name string) {
		for payload, ok := range map[any]bool{record.OrderStart{Serial: 1, Digest: record.Hash{1}}: asks, record.OrderStartProven{Serial: 1, Digest: record.Hash{1}}: says} {
			out = append(out, orderCase{fmt.Sprintf("%T %s", payload, name), sender, receiver, func(s record.UUID) transport.Frame { return transactionFrame(t, sender, receiver, s, payload) }, ok})
		}
	}
	start(nodeA, nodeB, true, false, "A to B")
	start(nodeA, nodeC, true, false, "A to C")
	start(nodeB, nodeA, false, true, "B to A")
	start(nodeC, nodeA, false, true, "C to A")
	start(nodeB, nodeC, false, false, "B to C")
	start(nodeC, nodeB, false, false, "C to B")
	grant := func(name string, a record.NormalAuthority, origin, recipient, receiver record.Launch, ok bool) {
		r := phaseRecord(t, a, origin, recipient)
		out = append(out, orderCase{"phase grant " + name, nodeA, receiver, func(s record.UUID) transport.Frame {
			return normal(t, transport.Data, transport.Live, nodeA, receiver, s, r)
		}, ok})
	}
	grant("to its origin", authority(), nodeC, nodeA, nodeC, true)
	grant("of A's own to B", authority(), nodeA, nodeB, nodeB, true)
	grant("of C to B", authority(), nodeC, nodeA, nodeB, false)
	grant("of A's own to C", authority(), nodeA, nodeB, nodeC, false)
	other := authority()
	other.ManifestVersion++
	grant("of another authority", other, nodeC, nodeA, nodeC, false)
	return out
}

// Only A and B speak of their order, and only A gives phase grants, to the origin or to B
// as the memory of its own. A alone names a start, and only A is told of its proof. All of it only on a READY session of features 15.
func TestOrderRules(t *testing.T) {
	session := id(0xda)
	for _, features := range []uint64{3, 7, 15} {
		side := func(local, peer record.Launch, r func(*testing.T, *Authorizer, record.Launch, record.UUID)) *Authorizer {
			a := installedFor(t, local)
			switch features {
			case 7:
				a.AdmitTransactionRequests()
			case 15:
				a.AdmitOneOrder()
			}
			r(t, a, peer, session)
			return a
		}
		for _, c := range orderCases(t) {
			f := c.frame(session)
			want := c.ok && features == 15
			if err := side(c.sender, c.receiver, ready).Check(ident(c.receiver), f, transport.Outgoing); (err == nil) != want {
				t.Errorf("features %d, %s, outgoing: %v", features, c.name, err)
			}
			if err := side(c.receiver, c.sender, ready).Check(ident(c.sender), f, transport.Incoming); (err == nil) != want {
				t.Errorf("features %d, %s, incoming: %v", features, c.name, err)
			}
			if side(c.receiver, c.sender, negotiate).Check(ident(c.sender), f, transport.Incoming) == nil {
				t.Errorf("features %d, %s, before READY", features, c.name)
			}
		}
	}
}

// A phase grant that names the wrong memory does not pass, whoever gets it. The codec
// refuses to make one, so this asks the rule itself.
func TestPhaseGrantNamesItsMemory(t *testing.T) {
	a := installedFor(t, nodeA)
	v := view{auth: a.auth, session: binding{ready: true, order: true}, sender: nodeA, receiver: nodeC, senderRoles: Sequencer | Origin | Memory, receiverRoles: Origin | Memory}
	h := phaseRecord(t, authority(), nodeC, nodeA).Payload.(record.TxnSession).Header
	if err := v.phaseGrant(h); err != nil {
		t.Fatal(err)
	}
	h.Recipient = nodeB
	if v.phaseGrant(h) == nil {
		t.Fatal("B as the memory of C")
	}
	if v.receiver = nodeB; v.phaseGrant(h) == nil {
		t.Fatal("B got a grant of C")
	}
}

// AdmitOneOrder has the transaction kinds too, holds for later sessions only, and its
// descriptor meets only itself.
func TestOneOrderCapability(t *testing.T) {
	const head = "HFSNCAP\x00\x00\x03\x00\x03\x00\x03\x00\x03\x00\x00\x00\x00\x00\x00\x00"
	session := id(0xda)
	a := installedFor(t, nodeA)
	ready(t, a, nodeB, session)
	a.AdmitOneOrder()
	word := transactionFrame(t, nodeB, nodeA, session, record.OrderKnown{Order: id(0x7e)})
	if a.Check(ident(nodeB), word, transport.Incoming) == nil {
		t.Fatal("a word on a session of before the switch")
	}
	if d, err := a.Advertise(); err != nil || string(d) != head+"\x0f" {
		t.Fatalf("%x, %v", d, err)
	}
	for _, other := range []string{"\x01", "\x03", "\x07"} {
		if a.Negotiate(ident(nodeB), session, []byte(head+other)) == nil {
			t.Fatalf("a session with features %x", other)
		}
	}
	later := id(0xdb)
	ready(t, a, nodeC, later)
	asks, _ := transactionPayloads()
	if err := a.Check(ident(nodeC), transactionFrame(t, nodeC, nodeA, later, asks[0]), transport.Incoming); err != nil {
		t.Fatalf("a transaction ask: %v", err)
	}
	for _, features := range []func(*Authorizer){func(*Authorizer) {}, (*Authorizer).AdmitTransactionRequests} {
		old := installedFor(t, nodeB)
		features(old)
		if old.Negotiate(ident(nodeA), session, []byte(head+"\x0f")) == nil {
			t.Fatal("an older side took features 15")
		}
	}
}
