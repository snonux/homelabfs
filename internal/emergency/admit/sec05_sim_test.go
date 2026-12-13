package admit

import (
	"context"
	"testing"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/emergency/gate"
	"git.buetow.org/homelabfs/internal/fsapi"
	em "git.buetow.org/homelabfs/internal/journal/emergency"
	"git.buetow.org/homelabfs/internal/transport"
)

// SEC05 (Emergency.md "M02 / SEC05", Security.md): an emergency-barred peer
// with a valid transport identity and old configuration is refused, and a
// recovery-only grant never permits serving or ordinary ACKs.

func ident(l em.NodeLaunch) cluster.Identity {
	return cluster.Identity{Cluster: fid(1), Node: fsapi.UUID(l.Node), Incarnation: fsapi.UUID(l.Incarnation)}
}

func frame(kind transport.Kind, from, to em.NodeLaunch, binding em.UUID) transport.Frame {
	return transport.Frame{Kind: kind, Binding: fsapi.UUID(binding),
		Source: fsapi.UUID(from.Node), SourceIncarnation: fsapi.UUID(from.Incarnation),
		Destination: fsapi.UUID(to.Node), DestinationIncarnation: fsapi.UUID(to.Incarnation)}
}

// TestSEC05BarredPeerWithValidIdentityRefused: member C holds a valid
// identity and the old configuration but no grant; B's old launch is
// revoked for good; a fourth node is never admitted by this workflow.
func TestSEC05BarredPeerWithValidIdentityRefused(t *testing.T) {
	w := newWorld(t)
	a := w.admit(0x08, peerNew)
	barred := launch(nodeC, 0x68, 0x69)
	// C cannot open a recovery-only session, not even naming B's grant.
	_, err := OpenPeer(peerConfig(barred), w.peerEvidence(), a.Grant.Grant)
	wantErr(t, err, ErrIncarnation)
	_, err = OpenPeer(peerConfig(barred), w.peerEvidence(), id(0xee))
	wantErr(t, err, ErrNoGrant)
	// B's old launch (valid node identity, old incarnation) stays refused.
	_, err = OpenPeer(peerConfig(oldPeer), w.peerEvidence(), a.Grant.Grant)
	wantErr(t, err, ErrIncarnation)
	// The survivor's authorizer refuses every frame of the barred member,
	// in both directions, even bound to the real grant.
	for _, k := range []transport.Kind{transport.Data, transport.ArtifactChunk, transport.Need, transport.Fetch, transport.Progress} {
		if err := w.auth.Check(ident(barred), frame(k, survivor, barred, a.Grant.Grant), transport.Outgoing); err == nil {
			t.Fatalf("kind %d to the barred member admitted", k)
		}
		if err := w.auth.Check(ident(barred), frame(k, barred, survivor, a.Grant.Grant), transport.Incoming); err == nil {
			t.Fatalf("kind %d from the barred member admitted", k)
		}
	}
	if got := w.closer.pinned(nodeC); got != gate.BarredIncarnation {
		t.Fatalf("barred member pinned to %x", got)
	}
	// The designated node is never a recovery-only peer.
	_, err = OpenPeer(peerConfig(survivor), w.peerEvidence(), a.Grant.Grant)
	wantErr(t, err, ErrFence)
	// A node outside the enrolled members is refused before any check of
	// its grant (it has none), and no admit plan can name it.
	fourth := launch(0x77, 0x78, 0x7b)
	_, err = OpenPeer(peerConfig(fourth), w.peerEvidence(), a.Grant.Grant)
	wantErr(t, err, ErrFence)
	w2 := newWorld(t)
	w2.ctl.cfg.Members = []em.UUID{id(nodeA), id(nodeC), id(0x77)}
	pb, ab := w2.plan(planSpec{transition: 0x08, action: em.ActionAdmit, peer: &peerNew})
	_, err = w2.ctl.Admit(t.Context(), pb, ab)
	wantErr(t, err, ErrPeer)
}

// TestSEC05RecoveryOnlyPeerNeverServesOrAcks: the granted peer may receive
// and report, nothing else, on both sides of the session.
func TestSEC05RecoveryOnlyPeerNeverServesOrAcks(t *testing.T) {
	w := newWorld(t)
	a := w.admit(0x08, peerNew)
	p, err := OpenPeer(peerConfig(peerNew), w.peerEvidence(), a.Grant.Grant)
	if err != nil {
		t.Fatal(err)
	}
	if p.Serving() || p.Ready() {
		t.Fatal("recovery-only peer serves or advertises readiness")
	}
	for _, op := range []Operation{OpReceive, OpReport} {
		if err := p.Authorize(op); err != nil {
			t.Fatalf("%v refused: %v", op, err)
		}
	}
	for _, op := range []Operation{OpServeRead, OpOriginate, OpAckNormal, OpVote, OpAdvertiseReady, OpJoinOldEtcd, Operation(0), Operation(99)} {
		wantErr(t, p.Authorize(op), ErrRecoveryOnly)
	}
	// The transfer kinds pass the survivor's authorizer; ACK, receipt,
	// stream and control kinds never do, in either direction, and the
	// peer cannot send journal data back as fresh commits.
	g := a.Grant.Grant
	if err := w.auth.Check(ident(peerNew), frame(transport.Data, survivor, peerNew, g), transport.Outgoing); err != nil {
		t.Fatalf("recovery data refused: %v", err)
	}
	if err := w.auth.Check(ident(peerNew), frame(transport.Progress, peerNew, survivor, g), transport.Incoming); err != nil {
		t.Fatalf("recovery progress refused: %v", err)
	}
	for _, k := range []transport.Kind{transport.Accepted, transport.Receipt} {
		if err := w.auth.Check(ident(peerNew), frame(k, peerNew, survivor, g), transport.Incoming); err == nil {
			t.Fatalf("ACK kind %d from the recovery-only peer admitted", k)
		}
		if err := w.auth.Check(ident(peerNew), frame(k, survivor, peerNew, g), transport.Outgoing); err == nil {
			t.Fatalf("ACK kind %d to the recovery-only peer admitted", k)
		}
	}
	if err := w.auth.Check(ident(peerNew), frame(transport.Data, peerNew, survivor, g), transport.Incoming); err == nil {
		t.Fatal("journal data from the recovery-only peer admitted")
	}
}

// TestSEC05RevokedPeerRefused: after the revocation the open session
// refuses everything, a reopen fails, and the staged bytes stay.
func TestSEC05RevokedPeerRefused(t *testing.T) {
	w := newWorld(t)
	a := w.admit(0x08, peerNew)
	p, err := OpenPeer(peerConfig(peerNew), w.peerEvidence(), a.Grant.Grant)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.revoke(0x09, peerNew); err != nil {
		t.Fatal(err)
	}
	wantErr(t, p.Refresh(w.peerEvidence()), ErrRevoked)
	wantErr(t, p.Authorize(OpReceive), ErrRevoked)
	wantErr(t, p.Reclassify(context.Background(), nil, nil), ErrRevoked)
	_, err = OpenPeer(peerConfig(peerNew), w.peerEvidence(), a.Grant.Grant)
	wantErr(t, err, ErrRevoked)
	if err := w.auth.Check(ident(peerNew), frame(transport.Data, survivor, peerNew, a.Grant.Grant), transport.Outgoing); err == nil {
		t.Fatal("data to the revoked peer admitted")
	}
}

// TestSEC05PeerEvidenceFailsClosed: missing, rolled-back or mismatched
// evidence never opens a session.
func TestSEC05PeerEvidenceFailsClosed(t *testing.T) {
	w := newWorld(t)
	old := w.peerEvidence() // before the grant
	a := w.admit(0x08, peerNew)
	good := w.peerEvidence()
	_, err := OpenPeer(peerConfig(peerNew), old, a.Grant.Grant)
	wantErr(t, err, ErrNoGrant)
	missing := good
	missing.Objects = nil
	_, err = OpenPeer(peerConfig(peerNew), missing, a.Grant.Grant)
	wantErr(t, err, ErrEvidence)
	none := good
	none.Control = nil
	_, err = OpenPeer(peerConfig(peerNew), none, a.Grant.Grant)
	wantErr(t, err, ErrFence)
	// A witness of a newer control refuses the older one (rollback).
	c, ref := w.current()
	rolled := old
	rolled.Witness = gate.Witness{Registry: c.Registry, Revision: c.Revision, Control: ref, GuardRevision: 1}
	_, err = OpenPeer(peerConfig(peerNew), rolled, a.Grant.Grant)
	wantErr(t, err, ErrFence)
	other := peerConfig(peerNew)
	other.Cluster = id(9)
	_, err = OpenPeer(other, good, a.Grant.Grant)
	wantErr(t, err, ErrFence)
}
