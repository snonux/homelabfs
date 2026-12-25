package normalnode

import (
	"errors"
	"sync"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/replication/orderwire"
	"git.buetow.org/homelabfs/internal/transport"
)

// An install ends the sessions and takes B's End of the one order away, under the lock of
// the Replication, and gives a new End before it lets the lock go. A phase frame that the
// Authorizer let in just before finds no End. It is a frame of a session that ended, and is
// refused as every other frame of one: not READY. It was once called "DATA kind 52 is not
// routed", UNSUPPORTED, as if A had sent what no node routes
// (TestLook4d4bASecondInstallInTheMiddleOfARun/all, red once under load). This stops the
// install at that place.
func TestAPhaseFrameOfASessionThatAnInstallEnded(t *testing.T) {
	r := newRunWorld(t, 116)
	r.ready()
	var mu sync.Mutex
	var phase []byte
	a, b := r.nodes[roleA].launch, r.nodes[roleB].r
	r.net.lose.set(func(f transport.Frame) bool {
		mu.Lock()
		defer mu.Unlock()
		if phase == nil && f.Kind == transport.Data && f.Source == a.Node && f.Destination == b.local.Node && orderwire.Phase(f.Body) {
			phase = f.Body
		}
		return false
	})
	if out := answered(r, r.rename(1, "one", "two")); out.State != fsapi.Committed {
		t.Fatalf("%+v", out)
	}
	r.net.settle()
	mu.Lock()
	frame := phase
	mu.Unlock()
	carrier := r.net.carriers[roleB]
	l, err := carrier.link(a)
	if frame == nil || err != nil {
		t.Fatalf("no phase frame from A to B, or no session: %v", err)
	}
	// The install, up to where it has ended the sessions and released the roles.
	b.mu.Lock()
	b.dropAllLocked()
	b.resetRolesLocked(b.hash)
	b.mu.Unlock()
	if b.order.end.Load() != nil {
		t.Fatal("B has its End still")
	}
	err = carrier.data(t.Context(), l, frame)
	if !errors.Is(err, ErrNotReady) || errors.Is(err, fsapi.Unsupported) {
		t.Fatalf("a phase frame of a session that the install ended: %v", err)
	}
}
