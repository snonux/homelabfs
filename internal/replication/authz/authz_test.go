package authz

import (
	"crypto/sha256"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/transport"
)

func id(n byte) record.UUID { var u record.UUID; u[15] = n; return u }

// Fixture: A sequencer, B owner partner, C replica, O admitted outside R.
var (
	nodeA = record.Launch{Node: id(0x44), Incarnation: id(0x45)}
	nodeB = record.Launch{Node: id(0x66), Incarnation: id(0x67)}
	nodeC = record.Launch{Node: id(0x88), Incarnation: id(0x89)}
	nodeO = record.Launch{Node: id(0xaa), Incarnation: id(0xab)}
	alien = record.Launch{Node: id(0xee), Incarnation: id(0xef)}
)

func authority() record.NormalAuthority {
	return record.NormalAuthority{Cluster: id(1), Registry: id(2), RegistryRevision: 1, RecoveryGeneration: id(3), Closure: id(4), ManifestVersion: 1,
		Admitted:  []record.UUID{nodeA.Node, nodeB.Node, nodeC.Node, nodeO.Node},
		Volumes:   []record.NormalVolume{{Volume: id(0x11), Generation: id(0x12), Configuration: id(0x13), Epoch: 7, Replicas: []record.UUID{nodeA.Node, nodeB.Node, nodeC.Node}}},
		Sequencer: nodeA, OwnerPartner: nodeB, FenceLineage: []record.Hash{sha256.Sum256([]byte("fence"))}}
}

func ident(l record.Launch) cluster.Identity {
	return cluster.Identity{Cluster: id(1), Node: l.Node, Incarnation: l.Incarnation}
}

func installedFor(t *testing.T, local record.Launch) *Authorizer {
	t.Helper()
	a, err := New(local)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Install(authority()); err != nil {
		t.Fatal(err)
	}
	return a
}

func negotiate(t *testing.T, a *Authorizer, peer record.Launch, session record.UUID) {
	t.Helper()
	d, err := a.Advertise()
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Negotiate(ident(peer), session, d); err != nil {
		t.Fatal(err)
	}
}

// ready binds and readies a session with every role the authority permits.
func ready(t *testing.T, a *Authorizer, peer record.Launch, session record.UUID) {
	t.Helper()
	negotiate(t, a, peer, session)
	if err := a.Declare(session, a.Permitted(a.local), a.Permitted(peer)); err != nil {
		t.Fatal(err)
	}
	if err := a.MarkReady(session); err != nil {
		t.Fatal(err)
	}
}

func authHash(t testing.TB) record.Hash {
	h, err := record.NormalAuthorityHash(authority())
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func stream(origin record.UUID) record.OriginStream {
	return record.OriginStream{Cluster: id(1), Volume: id(0x11), Generation: id(0x12), Configuration: id(0x13), Epoch: 7, Origin: origin, Journal: id(origin[15] + 1)}
}

func ref(l record.Launch, seq uint64, kind uint16) record.NormalRef {
	return record.NormalRef{Stream: stream(l.Node), Sequence: seq, Creator: l, Kind: kind, SHA256: sha256.Sum256([]byte{byte(kind), byte(seq)})}
}

func selected(t testing.TB) record.SelectedRef {
	return record.SelectedRef{Slot: record.OrderedSlot{Authority: authHash(t), Sequencer: nodeA, Serial: 1}, Certificate: ref(nodeA, 2, record.NormalSelectionKind)}
}

var runtimeCap = func() (c [24]byte) {
	copy(c[:], "HFSNCAP\x00\x00\x03\x00\x03\x00\x03\x00\x03\x00\x00\x00\x00\x00\x00\x00\x03")
	return c
}()

// body returns one valid control payload of each kind for sender -> receiver.
func body(t testing.TB, kind string, sender, receiver record.Launch) any {
	switch kind {
	case "manifest":
		return record.SessionManifest{Capability: runtimeCap, Roles: 1, CreditMessages: 1, CreditBytes: 8 << 20, CreditOperations: 1}
	case "ready":
		return record.SessionReady{Local: sha256.Sum256([]byte("l")), Peer: sha256.Sum256([]byte("p"))}
	case "cancel":
		return record.Cancel{Operation: id(0x70)}
	case "reply":
		return record.RequestReply{Operation: id(0x70), State: 1}
	case "cancelreply":
		return record.CancelReply{Operation: id(0x70), State: 3}
	case "durable":
		return record.Durable{Stream: stream(sender.Node), Through: 1, Last: ref(sender, 1, record.NormalOpen)}
	case "published":
		// Built from the sender so the codec accepts it and only the
		// authorizer can refuse a non-sequencer publisher.
		s := selected(t)
		s.Slot.Sequencer, s.Certificate = sender, ref(sender, 2, record.NormalSelectionKind)
		return record.Published{Grant: ref(sender, 1, record.NormalGrantKind), Selected: s, Result: ref(receiver, 3, record.NormalResultKind), Visible: s, Generation: 1}
	case "read":
		return record.ReadRequest{Read: id(0x71), Volume: id(0x11), View: id(0x72), Kind: 2, Object: record.ObjectID{Home: nodeA.Node, Allocation: id(0x73)}}
	case "readreply":
		return record.ReadReply{Read: id(0x71), Cut: selected(t), Generation: 1, Code: 2}
	}
	t.Fatalf("unknown kind %q", kind)
	return nil
}

func classOf(kind string) transport.Class {
	switch kind {
	case "manifest", "ready", "durable", "published":
		return transport.Control
	}
	return transport.Live
}

func frame(sender, receiver record.Launch, session record.UUID, kind transport.Kind, class transport.Class, b []byte) transport.Frame {
	return transport.Frame{Kind: kind, Class: class, Session: session, Connection: id(0xc1), Source: sender.Node, SourceIncarnation: sender.Incarnation, Destination: receiver.Node, DestinationIncarnation: receiver.Incarnation, Correlation: id(0xc2), Binding: id(0xc3), Body: b}
}

func control(t testing.TB, kind string, sender, receiver record.Launch, session record.UUID) transport.Frame {
	t.Helper()
	b, err := record.EncodeControl(record.NormalControl{Header: record.ControlHeader{Authority: authHash(t), Closure: id(4), Sender: sender, Receiver: receiver, Session: session}, Payload: body(t, kind, sender, receiver)})
	if err != nil {
		t.Fatalf("%s: %v", kind, err)
	}
	return frame(sender, receiver, session, transport.NormalControl, classOf(kind), b)
}

func normal(t testing.TB, kind transport.Kind, class transport.Class, sender, receiver record.Launch, session record.UUID, r record.NormalRecord) transport.Frame {
	t.Helper()
	b, err := record.EncodeNormal(r)
	if err != nil {
		t.Fatal(err)
	}
	return frame(sender, receiver, session, kind, class, b)
}

func openRecord(creator record.Launch) record.NormalRecord {
	return record.NormalRecord{Stream: stream(creator.Node), Sequence: 1, Operation: id(0x70), Creator: creator, Payload: record.OriginOpen{Segment: id(0x74), MaximumBytes: 1 << 20}}
}

func acceptRecord(t testing.TB, recipient, origin record.Launch) record.NormalRecord {
	g := ref(nodeA, 1, record.NormalGrantKind)
	return record.NormalRecord{Stream: stream(recipient.Node), Sequence: 2, Operation: id(0x70), Creator: recipient, Payload: record.MemoryAcceptance{Grant: g, Slot: record.OrderedSlot{Authority: authHash(t), Sequencer: nodeA, Serial: 1}, Origin: stream(origin.Node), Recipient: recipient, Phase: 1, Target: g, Dependencies: []record.NormalRef{g}}}
}

// TestControlRoleKindIncarnationTable walks role x kind x incarnation for
// every control kind, seen from the receiver of each frame.
func TestControlRoleKindIncarnationTable(t *testing.T) {
	staleA := record.Launch{Node: nodeA.Node, Incarnation: id(0x46)}
	cases := []struct {
		kind             string
		sender, receiver record.Launch
		ok               bool
	}{
		{"manifest", nodeO, nodeA, true},
		{"ready", nodeC, nodeB, true},
		{"cancel", nodeO, nodeA, true},       // ORIGIN -> SEQUENCER
		{"cancel", nodeA, nodeO, false},      // sequencer is not the receiver
		{"cancel", nodeO, nodeC, false},      // C is not the sequencer
		{"cancel", nodeB, nodeA, true},       // B originates too
		{"reply", nodeA, nodeO, true},        // SEQUENCER -> ORIGIN
		{"reply", nodeC, nodeO, false},       // only A replies
		{"cancelreply", nodeA, nodeC, true},  // replica as origin
		{"cancelreply", nodeB, nodeO, false}, // B is not the sequencer
		{"durable", nodeO, nodeA, true},      // O != A: M = A
		{"durable", nodeO, nodeB, false},     // B is not M for O != A
		{"durable", nodeA, nodeB, true},      // O = A: M = B
		{"durable", nodeA, nodeC, false},     // C is never M
		{"durable", nodeC, nodeB, false},     // M for C is A, not B
		{"published", nodeA, nodeO, true},    // SEQUENCER -> origin
		{"published", nodeB, nodeO, false},   // only A publishes
		{"read", nodeO, nodeA, true},         // READER -> SEQUENCER
		{"read", nodeO, nodeC, false},        // reads route to A only
		{"readreply", nodeA, nodeO, true},    // SEQUENCER -> READER
		{"readreply", nodeC, nodeO, false},   // a replica does not answer
		{"cancel", nodeO, staleA, false},     // stale sequencer incarnation
		{"reply", staleA, nodeO, false},      // stale sequencer incarnation
	}
	for _, c := range cases {
		session := id(0xd0)
		f := control(t, c.kind, c.sender, c.receiver, session)
		a := installedFor(t, c.receiver)
		stale := c.sender == staleA || c.receiver == staleA
		if stale {
			// The installed authority binds A's incarnation: another lifetime
			// of A can neither negotiate nor act as sequencer.
			d, _ := a.Advertise()
			if err := a.Negotiate(ident(c.sender), session, d); err == nil && c.sender == staleA {
				t.Fatal("stale sequencer incarnation negotiated")
			}
		} else {
			ready(t, a, c.sender, session)
		}
		err := a.Check(ident(c.sender), f, transport.Incoming)
		if (err == nil) != c.ok {
			t.Errorf("%s %x->%x: err=%v want ok=%v", c.kind, c.sender.Node[15], c.receiver.Node[15], err, c.ok)
		}
		if stale {
			continue
		}
		// The sender's own outgoing check agrees with the receiver's.
		s := installedFor(t, c.sender)
		ready(t, s, c.receiver, session)
		if err := s.Check(ident(c.receiver), f, transport.Outgoing); (err == nil) != c.ok {
			t.Errorf("outgoing %s %x->%x: err=%v want ok=%v", c.kind, c.sender.Node[15], c.receiver.Node[15], err, c.ok)
		}
	}
}

func TestOutsideReplicaOriginAccepted(t *testing.T) {
	for _, n := range authority().Volumes[0].Replicas {
		if n == nodeO.Node {
			t.Fatal("fixture O must be outside R")
		}
	}
	a := installedFor(t, nodeA)
	if got := a.Permitted(nodeO); got&Origin == 0 || got&Sequencer != 0 || got&Memory != 0 {
		t.Fatalf("outside-R roles = %05b", got)
	}
	session := id(0xd1)
	ready(t, a, nodeO, session)
	for _, f := range []transport.Frame{
		control(t, "cancel", nodeO, nodeA, session),
		control(t, "durable", nodeO, nodeA, session),
		normal(t, transport.Data, transport.Live, nodeO, nodeA, session, openRecord(nodeO)),
	} {
		if err := a.Check(ident(nodeO), f, transport.Incoming); err != nil {
			t.Fatalf("outside-R origin denied: %v", err)
		}
	}
	// A node outside S is never admitted, even with a valid descriptor.
	d, _ := a.Advertise()
	if err := a.Negotiate(ident(alien), id(0xd2), d); err == nil {
		t.Fatal("node outside S negotiated")
	}
}

func TestStaleIncarnationReceiptRejected(t *testing.T) {
	a := installedFor(t, nodeA)
	old := id(0xd3)
	ready(t, a, nodeO, old)
	accept := normal(t, transport.Accepted, transport.Control, nodeA, nodeO, old, acceptRecord(t, nodeA, nodeO))
	if err := a.Check(ident(nodeO), accept, transport.Outgoing); err != nil {
		t.Fatalf("current receipt denied: %v", err)
	}
	durable := control(t, "durable", nodeO, nodeA, old)
	if err := a.Check(ident(nodeO), durable, transport.Incoming); err != nil {
		t.Fatalf("current durable denied: %v", err)
	}
	// O restarts with a fresh incarnation; the old lifetime becomes known-stale.
	next := record.Launch{Node: nodeO.Node, Incarnation: id(0xb0)}
	fresh := id(0xd4)
	negotiate(t, a, next, fresh)
	if err := a.Check(ident(nodeO), durable, transport.Incoming); err == nil {
		t.Fatal("durable from a known-stale incarnation accepted")
	}
	if err := a.Check(ident(nodeO), accept, transport.Outgoing); err == nil {
		t.Fatal("receipt to a known-stale incarnation accepted")
	}
	// A stale frame relabelled onto the fresh session is still rejected.
	moved := durable
	moved.Session = fresh
	if err := a.Check(ident(nodeO), moved, transport.Incoming); err == nil || !strings.Contains(err.Error(), "stale") {
		t.Fatalf("stale incarnation on fresh session: %v", err)
	}
	d, _ := a.Advertise()
	if err := a.Negotiate(ident(nodeO), id(0xd5), d); err == nil {
		t.Fatal("known-stale incarnation renegotiated")
	}
}

func TestReadinessNeverImported(t *testing.T) {
	a := installedFor(t, nodeA)
	first := id(0xd6)
	ready(t, a, nodeO, first)
	if err := a.Check(ident(nodeO), control(t, "cancel", nodeO, nodeA, first), transport.Incoming); err != nil {
		t.Fatal(err)
	}
	// Same incarnation reconnects: the predecessor session is unbound and the
	// new one starts unready even though the peer was READY a moment ago.
	second := id(0xd7)
	negotiate(t, a, nodeO, second)
	if err := a.Check(ident(nodeO), control(t, "cancel", nodeO, nodeA, first), transport.Incoming); err == nil {
		t.Fatal("predecessor session still authorized")
	}
	if err := a.Check(ident(nodeO), control(t, "cancel", nodeO, nodeA, second), transport.Incoming); err == nil {
		t.Fatal("readiness imported from predecessor")
	}
	// Before READY only manifests, READY and historical forwarding pass.
	for _, f := range []transport.Frame{
		control(t, "manifest", nodeO, nodeA, second),
		control(t, "ready", nodeO, nodeA, second),
		normal(t, transport.Data, transport.Bulk, nodeO, nodeA, second, openRecord(nodeC)),
	} {
		if err := a.Check(ident(nodeO), f, transport.Incoming); err != nil {
			t.Fatalf("pre-READY %v denied: %v", f.Kind, err)
		}
	}
	if err := a.MarkReady(second); err == nil {
		t.Fatal("READY without declared manifests")
	}
	if err := a.Declare(second, Sequencer, Origin|Reader); err != nil {
		t.Fatal(err)
	}
	if err := a.MarkReady(second); err != nil {
		t.Fatal(err)
	}
	if err := a.Check(ident(nodeO), control(t, "cancel", nodeO, nodeA, second), transport.Incoming); err != nil {
		t.Fatal(err)
	}
	// A changed manifest clears READY.
	if err := a.Declare(second, Sequencer, Origin); err != nil {
		t.Fatal(err)
	}
	if err := a.Check(ident(nodeO), control(t, "cancel", nodeO, nodeA, second), transport.Incoming); err == nil {
		t.Fatal("READY survived a changed manifest")
	}
}

func TestDeclaredRolesLimitTraffic(t *testing.T) {
	a := installedFor(t, nodeA)
	session := id(0xd8)
	negotiate(t, a, nodeO, session)
	if err := a.Declare(session, Sequencer, Origin|Sequencer); err == nil {
		t.Fatal("O declared the sequencer role")
	}
	if err := a.Declare(session, Sequencer, Origin); err != nil {
		t.Fatal(err)
	}
	if err := a.MarkReady(session); err != nil {
		t.Fatal(err)
	}
	if err := a.Check(ident(nodeO), control(t, "read", nodeO, nodeA, session), transport.Incoming); err == nil {
		t.Fatal("READER traffic without the declared READER role")
	}
	m := control(t, "manifest", nodeO, nodeA, session)
	over, err := record.EncodeControl(record.NormalControl{Header: record.ControlHeader{Authority: authHash(t), Closure: id(4), Sender: nodeO, Receiver: nodeA, Session: session}, Payload: record.SessionManifest{Capability: runtimeCap, Roles: 2, CreditMessages: 1, CreditBytes: 8 << 20, CreditOperations: 1}})
	if err != nil {
		t.Fatal(err)
	}
	m.Body = over
	if err := a.Check(ident(nodeO), m, transport.Incoming); err == nil {
		t.Fatal("manifest claiming an unpermitted role accepted")
	}
}

func TestDataRules(t *testing.T) {
	a := installedFor(t, nodeA)
	session := id(0xd9)
	ready(t, a, nodeO, session)
	cases := []struct {
		name string
		f    transport.Frame
		d    transport.Direction
		ok   bool
	}{
		{"fresh origin record O->M", normal(t, transport.Data, transport.Live, nodeO, nodeA, session, openRecord(nodeO)), transport.Incoming, true},
		{"fresh record with foreign creator", normal(t, transport.Data, transport.Live, nodeO, nodeA, session, openRecord(nodeC)), transport.Incoming, false},
		{"historical forward keeps creator", normal(t, transport.Data, transport.Bulk, nodeO, nodeA, session, openRecord(nodeC)), transport.Incoming, true},
		{"historical creator outside S", normal(t, transport.Data, transport.Bulk, nodeO, nodeA, session, openRecord(alien)), transport.Incoming, false},
		{"acceptance M->O", normal(t, transport.Accepted, transport.Control, nodeA, nodeO, session, acceptRecord(t, nodeA, nodeO)), transport.Outgoing, true},
		{"acceptance from origin", normal(t, transport.Accepted, transport.Control, nodeO, nodeA, session, acceptRecord(t, nodeO, nodeA)), transport.Incoming, false},
		{"v1 stream kind", frame(nodeO, nodeA, session, transport.OpenStream, transport.Control, nil), transport.Incoming, false},
	}
	for _, c := range cases {
		if err := a.Check(ident(nodeO), c.f, c.d); (err == nil) != c.ok {
			t.Errorf("%s: err=%v want ok=%v", c.name, err, c.ok)
		}
	}
}

func TestDefaultDenyAndCapability(t *testing.T) {
	a, err := New(nodeA)
	if err != nil {
		t.Fatal(err)
	}
	f := control(t, "cancel", nodeO, nodeA, id(0xda))
	if err := a.Check(ident(nodeO), f, transport.Incoming); err == nil {
		t.Fatal("no installed authority allowed traffic")
	}
	if _, err := a.Advertise(); err == nil {
		t.Fatal("advertised without installed authority")
	}
	if err := a.Negotiate(ident(nodeO), id(0xda), runtimeCap[:]); err == nil {
		t.Fatal("negotiated without installed authority")
	}
	var _ transport.Negotiator = a
	a = installedFor(t, nodeA)
	d, err := a.Advertise()
	if err != nil || string(d) != string(runtimeCap[:]) {
		t.Fatalf("advertised %x, %v", d, err)
	}
	rep, _ := transport.EncodeNormalCapability(transport.NormalCapability{Journal: 3, Protocol: 3, Control: 3, Recovery: 3, Features: 1})
	for _, bad := range [][]byte{nil, rep, runtimeCap[:23]} {
		if err := a.Negotiate(ident(nodeO), id(0xdb), bad); err == nil {
			t.Fatalf("descriptor %x accepted", bad)
		}
	}
	foreign := ident(nodeO)
	foreign.Cluster = id(9)
	if err := a.Negotiate(foreign, id(0xdb), d); err == nil {
		t.Fatal("foreign cluster negotiated")
	}
	// Installing new authority drops every binding.
	ready(t, a, nodeO, id(0xdc))
	next := authority()
	next.ManifestVersion = 2
	if err := a.Install(next); err != nil {
		t.Fatal(err)
	}
	if err := a.Check(ident(nodeO), control(t, "cancel", nodeO, nodeA, id(0xdc)), transport.Incoming); err == nil {
		t.Fatal("binding survived authority replacement")
	}
	if _, err := New(record.Launch{}); err == nil {
		t.Fatal("invalid local launch accepted")
	}
	if err := installedFor(t, alien).Negotiate(ident(nodeO), id(0xdd), d); err == nil {
		t.Fatal("local node outside S negotiated")
	}
}
