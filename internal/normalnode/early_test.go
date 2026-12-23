package normalnode

import (
	"errors"
	"sync/atomic"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/secevent"
	"git.buetow.org/homelabfs/internal/sim"
	"git.buetow.org/homelabfs/internal/transport"
)

// 9b5: a DURABLE waits for its frame on its own session only, in a bounded
// number, and none waits for a frame that is there.
func TestEarlyDurable(t *testing.T) {
	var e earlyDurable
	at := func(n uint64) record.Durable {
		return record.Durable{Through: n, Last: record.NormalRef{Sequence: n}}
	}
	missing := func(record.NormalRef) bool { return false }
	h := record.ControlHeader{Sender: record.Launch{Node: sim.UUID(1, "c")}, Session: sim.UUID(1, "first")}
	if waits, err := e.park(h, at(1), func(record.NormalRef) bool { return true }); waits || err != nil {
		t.Fatalf("%v %v", waits, err)
	}
	for n := range uint64(maxEarlyDurable) {
		for range 2 { // a repeat takes no more room
			if waits, err := e.park(h, at(n+1), missing); !waits || err != nil {
				t.Fatalf("%d: %v %v", n, waits, err)
			}
		}
	}
	if waits, err := e.park(h, at(1000), missing); waits || !errors.Is(err, fsapi.Invalid) {
		t.Fatalf("over the bound: %v %v", waits, err)
	}
	next := h
	next.Session = sim.UUID(1, "second")
	if _, ok := e.take(next, at(1).Last); ok {
		t.Fatal("taken on another session")
	}
	if d, ok := e.take(h, at(1).Last); !ok || d != at(1) {
		t.Fatalf("%+v %v", d, ok)
	}
	if _, ok := e.take(h, at(1).Last); ok {
		t.Fatal("taken twice")
	}
	if waits, err := e.park(next, at(1), missing); !waits || err != nil || len(e.node) != 1 {
		t.Fatalf("the next session: %v %v", waits, err)
	}
	if _, ok := e.take(h, at(2).Last); ok {
		t.Fatal("the next session kept what the one before left")
	}
}

// 9b5: the live messages that wait for a READY are bounded, too many close the
// session, and what a closed session left is dropped.
func TestEarlyLiveIsBounded(t *testing.T) {
	w, n := newCarrierWorld(t, 28, true)
	w.install()
	n.open(roleA, roleB)
	n.holdReady = true
	ac := n.open(roleA, roleC)
	a := n.carriers[roleA]
	wire := n.readWire("x")
	for range maxEarlyLive - 1 { // readWire sent one
		if err := a.Deliver(transport.Live, wire); err != nil {
			t.Fatal(err)
		}
	}
	n.settle()
	if err := a.LastError(); err != nil || !w.nodes[roleA].r.awaitsPeerReady(ac) {
		t.Fatalf("within the bound: %v", err)
	}
	var denied atomic.Int64
	w.nodes[roleA].r.auth.SetEventHook(func(e secevent.Event) {
		if e.Reason == secevent.AuthzFrameDenied && e.Peer == w.nodes[roleC].launch.Node {
			denied.Add(1)
		}
	})
	if err := a.Deliver(transport.Live, wire); err != nil {
		t.Fatal(err)
	}
	n.settle()
	if err := a.LastError(); !errors.Is(err, fsapi.Busy) || w.nodes[roleA].r.awaitsPeerReady(ac) {
		t.Fatalf("over the bound: %v", err)
	}
	if len(a.early) != 0 || denied.Load() != 1 {
		t.Fatalf("%d sessions wait, %d security events", len(a.early), denied.Load())
	}
	n.open(roleA, roleC)
	n.readWire("y")
	if len(a.early) != 1 { // the worker is idle (settle)
		t.Fatalf("%d sessions wait", len(a.early))
	}
}
