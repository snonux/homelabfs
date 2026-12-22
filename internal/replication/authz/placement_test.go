package authz

import (
	"crypto/sha256"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/transport"
)

func summaryFrame(t *testing.T, sender, receiver record.Launch, session record.UUID, h record.ControlHeader) transport.Frame {
	t.Helper()
	b, err := record.EncodeControl(record.NormalControl{Header: h, Payload: record.PlacementSummary{1}})
	if err != nil {
		t.Fatal(err)
	}
	return frame(sender, receiver, session, transport.NormalControl, transport.Live, b)
}

// A placement summary (kind 20, W6) passes only on a lifetime that admits
// them, on a READY session, to the installed sequencer, under the installed
// authority, closure, launches and session.
func TestPlacementSummaryRules(t *testing.T) {
	session := id(0xda)
	atA, atB, atC := installedFor(t, nodeA), installedFor(t, nodeB), installedFor(t, nodeC)
	ready(t, atA, nodeC, session)
	ready(t, atC, nodeA, session)
	ready(t, atB, nodeC, session)
	h := voteHeader(t, nodeC, nodeA, session)
	good := summaryFrame(t, nodeC, nodeA, session, h)
	if atA.Check(ident(nodeC), good, transport.Incoming) == nil || atC.Check(ident(nodeA), good, transport.Outgoing) == nil {
		t.Fatal("a summary passed by default")
	}
	for _, a := range []*Authorizer{atA, atB, atC} {
		a.AdmitPlacementSummaries()
	}
	if err := atA.Check(ident(nodeC), good, transport.Incoming); err != nil {
		t.Fatalf("incoming at A: %v", err)
	}
	if err := atC.Check(ident(nodeA), good, transport.Outgoing); err != nil {
		t.Fatalf("outgoing at C: %v", err)
	}
	edit := func(f func(*record.ControlHeader)) transport.Frame {
		x := h
		f(&x)
		return summaryFrame(t, nodeC, nodeA, session, x)
	}
	control := good
	control.Class = transport.Control
	unready := installedFor(t, nodeA)
	unready.AdmitPlacementSummaries()
	negotiate(t, unready, nodeC, session)
	for name, c := range map[string]struct {
		at   *Authorizer
		peer record.Launch
		f    transport.Frame
	}{
		"another authority":    {atA, nodeC, edit(func(h *record.ControlHeader) { h.Authority = sha256.Sum256([]byte("old")) })},
		"another closure":      {atA, nodeC, edit(func(h *record.ControlHeader) { h.Closure = id(0x99) })},
		"an old launch":        {atA, nodeC, edit(func(h *record.ControlHeader) { h.Sender.Incarnation = id(0x98) })},
		"another host":         {atA, nodeC, edit(func(h *record.ControlHeader) { h.Sender = nodeB })},
		"an old session":       {atA, nodeC, edit(func(h *record.ControlHeader) { h.Session = id(0xdb) })},
		"unnegotiated session": {atA, nodeC, summaryFrame(t, nodeC, nodeA, id(0xdb), voteHeader(t, nodeC, nodeA, id(0xdb)))},
		"control class":        {atA, nodeC, control},
		"to B":                 {atB, nodeC, summaryFrame(t, nodeC, nodeB, session, voteHeader(t, nodeC, nodeB, session))},
		"from A":               {atC, nodeA, summaryFrame(t, nodeA, nodeC, session, voteHeader(t, nodeA, nodeC, session))},
		"before READY":         {unready, nodeC, good},
	} {
		if err := c.at.Check(ident(c.peer), c.f, transport.Incoming); err == nil {
			t.Fatalf("%s accepted", name)
		}
	}
}
