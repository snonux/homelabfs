package authz

import (
	"crypto/sha256"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/transport"
)

// vote is one FORMATION_VOTE frame on session, Control class.
func vote(t *testing.T, phase uint8, sender, receiver record.Launch, session record.UUID, header record.ControlHeader) transport.Frame {
	t.Helper()
	b, err := record.EncodeControl(record.NormalControl{Header: header, Payload: record.FormationVote{Formation: id(0x90), Manifest: sha256.Sum256([]byte("m")), Phase: phase}})
	if err != nil {
		t.Fatal(err)
	}
	return frame(sender, receiver, session, transport.NormalControl, transport.Control, b)
}

func voteHeader(t *testing.T, sender, receiver record.Launch, session record.UUID) record.ControlHeader {
	return record.ControlHeader{Authority: authHash(t), Closure: id(4), Sender: sender, Receiver: receiver, Session: session}
}

// z45: a formation vote needs no READY, but PREPARED goes only to the
// installed sequencer and COMMITTED only from it, on the negotiated session
// of the sending launch, under the installed authority, in the Control
// class, and only on a lifetime that admits formation votes.
func TestFormationVoteRules(t *testing.T) {
	session := id(0xda)
	atA := installedFor(t, nodeA)
	negotiate(t, atA, nodeC, session)
	atC := installedFor(t, nodeC)
	negotiate(t, atC, nodeA, session)
	atB := installedFor(t, nodeB)
	negotiate(t, atB, nodeC, session)
	for _, a := range []*Authorizer{atA, atB, atC} {
		a.AdmitFormationVotes()
	}
	h := voteHeader(t, nodeC, nodeA, session)
	if err := atA.Check(ident(nodeC), vote(t, record.FormationPrepared, nodeC, nodeA, session, h), transport.Incoming); err != nil {
		t.Fatalf("PREPARED to A before READY: %v", err)
	}
	if err := atC.Check(ident(nodeA), vote(t, record.FormationCommitted, nodeA, nodeC, session, voteHeader(t, nodeA, nodeC, session)), transport.Incoming); err != nil {
		t.Fatalf("COMMITTED from A before READY: %v", err)
	}
	if err := atC.Check(ident(nodeA), vote(t, record.FormationPrepared, nodeC, nodeA, session, h), transport.Outgoing); err != nil {
		t.Fatalf("outgoing PREPARED to A: %v", err)
	}
	otherAuthority := h
	otherAuthority.Authority = sha256.Sum256([]byte("another authority"))
	otherSession := h
	otherSession.Session = id(0xdb)
	live := vote(t, record.FormationPrepared, nodeC, nodeA, session, h)
	live.Class = transport.Live
	for name, c := range map[string]struct {
		at   *Authorizer
		peer record.Launch
		f    transport.Frame
	}{
		"COMMITTED to A":            {atA, nodeC, vote(t, record.FormationCommitted, nodeC, nodeA, session, h)},
		"PREPARED from A":           {atC, nodeA, vote(t, record.FormationPrepared, nodeA, nodeC, session, voteHeader(t, nodeA, nodeC, session))},
		"PREPARED to B":             {atB, nodeC, vote(t, record.FormationPrepared, nodeC, nodeB, session, voteHeader(t, nodeC, nodeB, session))},
		"COMMITTED from C":          {atB, nodeC, vote(t, record.FormationCommitted, nodeC, nodeB, session, voteHeader(t, nodeC, nodeB, session))},
		"another authority":         {atA, nodeC, vote(t, record.FormationPrepared, nodeC, nodeA, session, otherAuthority)},
		"header of another session": {atA, nodeC, vote(t, record.FormationPrepared, nodeC, nodeA, session, otherSession)},
		"unnegotiated session":      {atA, nodeC, vote(t, record.FormationPrepared, nodeC, nodeA, id(0xdb), otherSession)},
		"header names B":            {atA, nodeC, vote(t, record.FormationPrepared, nodeC, nodeA, session, voteHeader(t, nodeB, nodeA, session))},
		"sent by B on C's session":  {atA, nodeC, vote(t, record.FormationPrepared, nodeB, nodeA, session, voteHeader(t, nodeB, nodeA, session))},
		"live class":                {atA, nodeC, live},
	} {
		if err := c.at.Check(ident(c.peer), c.f, transport.Incoming); err == nil {
			t.Fatalf("%s accepted", name)
		}
	}
}

// z45 review item 8: without AdmitFormationVotes (formation not configured,
// the default) every vote is denied, incoming and outgoing, even one that
// is valid in every other respect.
func TestFormationVoteDeniedByDefault(t *testing.T) {
	session := id(0xdc)
	atA := installedFor(t, nodeA)
	negotiate(t, atA, nodeC, session)
	atC := installedFor(t, nodeC)
	negotiate(t, atC, nodeA, session)
	prepared := vote(t, record.FormationPrepared, nodeC, nodeA, session, voteHeader(t, nodeC, nodeA, session))
	committed := vote(t, record.FormationCommitted, nodeA, nodeC, session, voteHeader(t, nodeA, nodeC, session))
	for name, err := range map[string]error{
		"PREPARED in at A":   atA.Check(ident(nodeC), prepared, transport.Incoming),
		"PREPARED out at C":  atC.Check(ident(nodeA), prepared, transport.Outgoing),
		"COMMITTED in at C":  atC.Check(ident(nodeA), committed, transport.Incoming),
		"COMMITTED out at A": atA.Check(ident(nodeC), committed, transport.Outgoing),
	} {
		if err == nil {
			t.Fatalf("%s admitted without formation configured", name)
		}
	}
	atA.AdmitFormationVotes()
	if err := atA.Check(ident(nodeC), prepared, transport.Incoming); err != nil {
		t.Fatalf("PREPARED in at A once admitted: %v", err)
	}
}
