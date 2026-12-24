package authz

import (
	"crypto/sha256"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/transport"
)

// 9d5, 6a: a node's word that it looked for earlier data goes only to the
// installed sequencer, from the launch and on the session it was given on, under
// the installed authority. It needs no READY.
func TestEarlierDataCheckedRules(t *testing.T) {
	session := id(0xda)
	atA, atB := installedFor(t, nodeA), installedFor(t, nodeB)
	negotiate(t, atA, nodeC, session)
	negotiate(t, atB, nodeC, session)
	checked := func(sender, receiver record.Launch, h record.ControlHeader, class transport.Class) transport.Frame {
		b, err := record.EncodeControl(record.NormalControl{Header: h, Payload: record.EarlierDataChecked{Rule: 1}})
		if err != nil {
			t.Fatal(err)
		}
		return frame(sender, receiver, session, transport.NormalControl, class, b)
	}
	h := voteHeader(t, nodeC, nodeA, session)
	if err := atA.Check(ident(nodeC), checked(nodeC, nodeA, h, transport.Control), transport.Incoming); err != nil {
		t.Fatal(err)
	}
	other, late := h, h
	other.Authority = sha256.Sum256([]byte("another authority"))
	late.Session = id(0xdb)
	for name, c := range map[string]struct {
		at *Authorizer
		f  transport.Frame
	}{
		"to B":              {atB, checked(nodeC, nodeB, voteHeader(t, nodeC, nodeB, session), transport.Control)},
		"another authority": {atA, checked(nodeC, nodeA, other, transport.Control)},
		"another session":   {atA, checked(nodeC, nodeA, late, transport.Control)},
		"in B's name":       {atA, checked(nodeC, nodeA, voteHeader(t, nodeB, nodeA, session), transport.Control)},
		"live class":        {atA, checked(nodeC, nodeA, h, transport.Live)},
	} {
		if err := c.at.Check(ident(nodeC), c.f, transport.Incoming); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}
