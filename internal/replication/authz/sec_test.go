package authz

import (
	"testing"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/transport"
)

// EM23 authorization hardening (Security.md SEC02, SEC04). A session that is
// authenticated and READY still cannot carry a frame whose claimed identity,
// cluster, role or history differs from the installed authority.

// TestSECClaimMismatchTable: a READY O->A session; every row changes one
// claim of an otherwise accepted frame and must be denied.
func TestSECClaimMismatchTable(t *testing.T) {
	a := installedFor(t, nodeA)
	session := id(0xe1)
	ready(t, a, nodeO, session)
	good := control(t, "cancel", nodeO, nodeA, session)
	if err := a.Check(ident(nodeO), good, transport.Incoming); err != nil {
		t.Fatalf("baseline denied: %v", err)
	}
	if err := a.Check(ident(nodeO), normal(t, transport.Data, transport.Live, nodeO, nodeA, session, openRecord(nodeO)), transport.Incoming); err != nil {
		t.Fatalf("baseline record denied: %v", err)
	}
	cases := append(identityClaims(t, good, session), historyClaims(t, good, session)...)
	for _, c := range cases {
		if err := a.Check(c.peer, c.f, transport.Incoming); err == nil {
			t.Errorf("%s: accepted", c.name)
		}
	}
	// Historical bytes from an earlier epoch remain forwardable on bulk: they
	// never stand in for a fresh claim.
	old := openRecord(nodeC)
	old.Stream.Epoch = 6
	if err := a.Check(ident(nodeO), normal(t, transport.Data, transport.Bulk, nodeO, nodeA, session, old), transport.Incoming); err != nil {
		t.Fatalf("historical forward of an earlier epoch denied: %v", err)
	}
}

// TestSECRevokeRotateResumeDeduplicated: work in flight on a revoked or
// rotated session is refused afterwards; the successor session must
// renegotiate and reach READY before the same operation (same idempotency
// key, so the sequencer sees one operation) is resent.
func TestSECRevokeRotateResumeDeduplicated(t *testing.T) {
	a := installedFor(t, nodeA)
	first := id(0xe3)
	ready(t, a, nodeO, first)
	inflight := control(t, "cancel", nodeO, nodeA, first)
	if err := a.Check(ident(nodeO), inflight, transport.Incoming); err != nil {
		t.Fatal(err)
	}
	// Revoke: the transport closes the session and the caller drops it.
	a.Drop(first)
	if err := a.Check(ident(nodeO), inflight, transport.Incoming); err == nil {
		t.Fatal("in-flight frame survived revocation")
	}
	// Credential rotation: O restarts as a new lifetime, reconciled explicitly.
	rotated := record.Launch{Node: nodeO.Node, Incarnation: id(0xb1)}
	if err := a.ExpectIncarnation(rotated); err != nil {
		t.Fatal(err)
	}
	second := id(0xe4)
	negotiate(t, a, rotated, second)
	moved := inflight
	moved.Session = second
	if err := a.Check(ident(rotated), moved, transport.Incoming); err == nil {
		t.Fatal("old-lifetime frame accepted on the successor session")
	}
	resend := control(t, "cancel", rotated, nodeA, second)
	if err := a.Check(ident(rotated), resend, transport.Incoming); err == nil {
		t.Fatal("resend before successor READY")
	}
	if err := a.Declare(second, a.Permitted(nodeA), a.Permitted(rotated)); err != nil {
		t.Fatal(err)
	}
	if err := a.MarkReady(second); err != nil {
		t.Fatal(err)
	}
	if err := a.Check(ident(rotated), resend, transport.Incoming); err != nil {
		t.Fatalf("resend after READY denied: %v", err)
	}
	if op(t, resend) != op(t, inflight) {
		t.Fatal("resend changed the operation identity; deduplication key lost")
	}
	assertRotatedOut(t, a, rotated, resend)
}

type claimCase struct {
	name string
	peer cluster.Identity
	f    transport.Frame
}

// identityClaims change who claims to send, to whom, in which cluster, on
// which session, or with which role.
func identityClaims(t *testing.T, good transport.Frame, session record.UUID) []claimCase {
	return []claimCase{
		{"source UUID claims C", ident(nodeO), func() transport.Frame { f := good; f.Source = nodeC.Node; return f }()},
		{"source UUID claims sequencer", ident(nodeO), func() transport.Frame {
			f := good
			f.Source, f.SourceIncarnation = nodeA.Node, nodeA.Incarnation
			return f
		}()},
		{"session peer claims C", ident(nodeC), good},
		{"peer identity outside S", ident(alien), good},
		{"foreign cluster", cluster.Identity{Cluster: id(9), Node: nodeO.Node, Incarnation: nodeO.Incarnation}, good},
		{"source incarnation", ident(nodeO), func() transport.Frame { f := good; f.SourceIncarnation = id(0xb9); return f }()},
		{"destination not local", ident(nodeO), func() transport.Frame {
			f := good
			f.Destination, f.DestinationIncarnation = nodeB.Node, nodeB.Incarnation
			return f
		}()},
		{"unnegotiated session", ident(nodeO), control(t, "cancel", nodeO, nodeA, id(0xe2))},
		{"origin claims sequencer reply", ident(nodeO), control(t, "reply", nodeO, nodeA, session)},
		{"origin claims publication", ident(nodeO), control(t, "published", nodeO, nodeA, session)},
		{"origin claims memory acceptance", ident(nodeO), normal(t, transport.Accepted, transport.Control, nodeO, nodeA, session, acceptRecord(t, nodeO, nodeA))},
	}
}

// historyClaims keep the identity and change the claimed history: control
// header authority (epoch), record and Durable stream volume history.
func historyClaims(t *testing.T, good transport.Frame, session record.UUID) []claimCase {
	epochAuth := authority()
	epochAuth.Volumes[0].Epoch = 8
	epochHash, err := record.NormalAuthorityHash(epochAuth)
	if err != nil {
		t.Fatal(err)
	}
	withRecord := func(edit func(*record.NormalRecord)) transport.Frame {
		r := openRecord(nodeO)
		edit(&r)
		return normal(t, transport.Data, transport.Live, nodeO, nodeA, session, r)
	}
	return []claimCase{
		{"control header epoch", ident(nodeO), func() transport.Frame {
			b, err := record.EncodeControl(record.NormalControl{Header: record.ControlHeader{Authority: epochHash, Closure: id(4), Sender: nodeO, Receiver: nodeA, Session: session}, Payload: body(t, "cancel", nodeO, nodeA)})
			if err != nil {
				t.Fatal(err)
			}
			f := good
			f.Body = b
			return f
		}()},
		{"record claims higher epoch", ident(nodeO), withRecord(func(r *record.NormalRecord) { r.Stream.Epoch = 8 })},
		{"record claims lower epoch", ident(nodeO), withRecord(func(r *record.NormalRecord) { r.Stream.Epoch = 6 })},
		{"record claims foreign volume", ident(nodeO), withRecord(func(r *record.NormalRecord) { r.Stream.Volume = id(0x21) })},
		{"record claims other generation", ident(nodeO), withRecord(func(r *record.NormalRecord) { r.Stream.Generation = id(0x22) })},
		{"record claims other configuration", ident(nodeO), withRecord(func(r *record.NormalRecord) { r.Stream.Configuration = id(0x23) })},
		{"record claims foreign cluster", ident(nodeO), withRecord(func(r *record.NormalRecord) { r.Stream.Cluster = id(9) })},
		{"durable claims higher epoch", ident(nodeO), func() transport.Frame {
			d := body(t, "durable", nodeO, nodeA).(record.Durable)
			d.Stream.Epoch, d.Last.Stream.Epoch = 8, 8
			b, err := record.EncodeControl(record.NormalControl{Header: record.ControlHeader{Authority: authHash(t), Closure: id(4), Sender: nodeO, Receiver: nodeA, Session: session}, Payload: d})
			if err != nil {
				t.Fatal(err)
			}
			return frame(nodeO, nodeA, session, transport.NormalControl, transport.Control, b)
		}()},
	}
}

// assertRotatedOut: the rotated-out lifetime cannot renegotiate, and a
// registry rotation (new authority) drops the successor binding too.
func assertRotatedOut(t *testing.T, a *Authorizer, rotated record.Launch, resend transport.Frame) {
	t.Helper()
	// The old lifetime can neither renegotiate nor reuse its frames.
	d, _ := a.Advertise()
	if err := a.Negotiate(ident(nodeO), id(0xe5), d); err == nil {
		t.Fatal("rotated-out lifetime renegotiated")
	}
	// A registry rotation (new authority) drops the successor binding too.
	next := authority()
	next.RegistryRevision = 2
	if err := a.Install(next); err != nil {
		t.Fatal(err)
	}
	if err := a.Check(ident(rotated), resend, transport.Incoming); err == nil {
		t.Fatal("binding survived registry rotation")
	}
}

func op(t *testing.T, f transport.Frame) record.UUID {
	t.Helper()
	c, err := record.DecodeControl(f.Body)
	if err != nil {
		t.Fatal(err)
	}
	return c.Payload.(record.Cancel).Operation
}
