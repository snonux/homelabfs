package authz

import (
	"testing"

	"git.buetow.org/homelabfs/internal/transport"
)

// 9b5: only a live message of a declared session that is not READY yet may
// wait, and only while an authority is installed.
func TestAwaitsReady(t *testing.T) {
	a := installedFor(t, nodeA)
	s := id(0xe7)
	negotiate(t, a, nodeO, s)
	live, durable := control(t, "cancel", nodeO, nodeA, s), control(t, "durable", nodeO, nodeA, s)
	if a.AwaitsReady(ident(nodeO), live) {
		t.Fatal("waits before the manifests are declared")
	}
	if err := a.Declare(s, Sequencer, Origin); err != nil {
		t.Fatal(err)
	}
	if !a.AwaitsReady(ident(nodeO), live) {
		t.Fatal("a live message does not wait")
	}
	if err := a.Check(ident(nodeO), live, transport.Incoming); err == nil {
		t.Fatal("permitted before READY")
	}
	if a.AwaitsReady(ident(nodeO), durable) {
		t.Fatal("a control message waits")
	}
	if a.AwaitsReady(ident(nodeC), live) {
		t.Fatal("waits for another peer")
	}
	if a.AwaitsReady(ident(nodeO), control(t, "cancel", nodeO, nodeA, id(0xe8))) {
		t.Fatal("waits on a session that nobody negotiated")
	}
	if err := a.MarkReady(s); err != nil {
		t.Fatal(err)
	}
	if a.AwaitsReady(ident(nodeO), live) {
		t.Fatal("waits on a READY session")
	}
	a.Uninstall()
	if a.AwaitsReady(ident(nodeO), live) {
		t.Fatal("waits without an authority")
	}
}
