package simtest

import (
	"testing"

	"git.buetow.org/homelabfs/internal/replication/origin"
)

// A half-closed session: A dropped its side of the session with C while C
// still holds it READY. A's queued SELECTED must be refused by A's own
// outgoing check (C would accept it). Once A reconnects, a resend of the
// same SELECTED completes the slot. Together with the restart trace, where
// only the receiver refuses, both sides of the bus check are exercised.
func TestSenderRefusesAfterDroppingItsSession(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, w *World) {
		w.Bus.Fault(hold(to("selected", NodeC)))
		c := w.Submit(NodeC, "c", write("f", 0, "CC"))
		w.Run()
		w.machines[NodeA].auth.Drop(w.Session(NodeA, NodeC))
		w.Bus.ClearFaults()
		w.Bus.Release(all)
		w.Run()
		requireRefusedBy(t, w, "selected", "sender A")
		if state(w, c) == origin.Replied {
			t.Fatal("a refused SELECTED resolved the slot")
		}
		w.reconnectSide(NodeA, NodeC)
		if err := w.A.Machine.Resend(w.Ctx); err != nil {
			t.Fatal(err)
		}
		w.Run()
		if state(w, c) != origin.Replied || len(w.Bus.Failed) != 0 {
			t.Fatalf("after reconnect: %v failed %v", state(w, c), w.Bus.Failed)
		}
		w.History.Read("final")
		linearizable(t, w)
	})
}

// reconnectSide negotiates, declares and readies local's side of the
// session with peer again; peer's side is untouched.
func (w *World) reconnectSide(local, peer Node) {
	session, l, p := w.Session(local, peer), w.machines[local], w.machines[peer]
	descriptor, err := p.auth.Advertise()
	if err != nil {
		w.fatal("advertise: %v", err)
	}
	if err := l.auth.Negotiate(p.identity(), session, descriptor); err != nil {
		w.fatal("negotiate: %v", err)
	}
	if err := l.auth.Declare(session, l.auth.Permitted(l.launch()), l.auth.Permitted(p.launch())); err != nil {
		w.fatal("declare: %v", err)
	}
	if err := l.auth.MarkReady(session); err != nil {
		w.fatal("ready: %v", err)
	}
}
