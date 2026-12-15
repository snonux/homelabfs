package authz

import "testing"

// Task 135: the socket Endpoint binds a normal session in its handshake and
// the session's owner (normalnode's Replication.Open) negotiates it again.
// The same launch may repeat the negotiation of an undeclared session; it
// changes nothing. Another launch, or a session whose manifests were
// declared, is still refused.
func TestNegotiateRepeatsOnlyForTheSameUndeclaredSession(t *testing.T) {
	a := installedFor(t, nodeA)
	d, err := a.Advertise()
	if err != nil {
		t.Fatal(err)
	}
	session := id(0xe1)
	negotiate(t, a, nodeC, session)
	if err := a.Negotiate(ident(nodeC), session, d); err != nil {
		t.Fatalf("repeat negotiation by the same launch refused: %v", err)
	}
	if err := a.Negotiate(ident(nodeO), session, d); err == nil {
		t.Fatal("another launch rebound the session")
	}
	if err := a.Declare(session, a.Permitted(a.local), a.Permitted(nodeC)); err != nil {
		t.Fatal(err)
	}
	if err := a.Negotiate(ident(nodeC), session, d); err == nil {
		t.Fatal("a declared session was negotiated again")
	}
	if err := a.Negotiate(ident(nodeC), id(0xe2), d[:23]); err == nil {
		t.Fatal("a short descriptor negotiated")
	}
}
