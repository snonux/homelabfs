package authz

import (
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/transport"
)

func snapshotFrame(t *testing.T, sender, receiver record.Launch, session record.UUID, payload any) transport.Frame {
	t.Helper()
	b, err := record.EncodeControl(record.NormalControl{Header: voteHeader(t, sender, receiver, session), Payload: payload})
	if err != nil {
		t.Fatal(err)
	}
	return frame(sender, receiver, session, transport.NormalControl, transport.Live, b)
}

// bb5: asks pass only from A to B and answers only from B to A, on a READY
// session and only on a lifetime that admits them.
func TestSnapshotRecordRules(t *testing.T) {
	ask, answer := record.SnapshotAsk{Nonce: id(0x91), Op: record.SnapshotFetch}, record.SnapshotAnswer{Nonce: id(0x91), State: record.SnapshotEnd}
	session := id(0xda)
	at := func(local, peer record.Launch, on, up bool) *Authorizer {
		a := installedFor(t, local)
		if on {
			a.AdmitSnapshotRecords()
		}
		if up {
			ready(t, a, peer, session)
		} else {
			negotiate(t, a, peer, session)
		}
		return a
	}
	for name, c := range map[string]struct {
		local, peer record.Launch
		on, up      bool
		payload     any
		incoming    bool
		pass        bool
	}{
		"ask leaves A":        {nodeA, nodeB, true, true, ask, false, true},
		"ask reaches B":       {nodeB, nodeA, true, true, ask, true, true},
		"answer leaves B":     {nodeB, nodeA, true, true, answer, false, true},
		"answer reaches A":    {nodeA, nodeB, true, true, answer, true, true},
		"off at A":            {nodeA, nodeB, false, true, ask, false, false},
		"off at B":            {nodeB, nodeA, false, true, ask, true, false},
		"before READY":        {nodeB, nodeA, true, false, ask, true, false},
		"ask to C":            {nodeC, nodeA, true, true, ask, true, false},
		"ask from B":          {nodeA, nodeB, true, true, ask, true, false},
		"ask from C":          {nodeB, nodeC, true, true, ask, true, false},
		"answer from A":       {nodeB, nodeA, true, true, answer, true, false},
		"answer from C":       {nodeA, nodeC, true, true, answer, true, false},
		"answer off at A too": {nodeA, nodeB, false, true, answer, true, false},
	} {
		t.Run(name, func(t *testing.T) {
			a := at(c.local, c.peer, c.on, c.up)
			from, to, d := c.local, c.peer, transport.Outgoing
			if c.incoming {
				from, to, d = c.peer, c.local, transport.Incoming
			}
			if err := a.Check(ident(c.peer), snapshotFrame(t, from, to, session, c.payload), d); (err == nil) != c.pass {
				t.Fatalf("check: %v, want pass %v", err, c.pass)
			}
		})
	}
}
