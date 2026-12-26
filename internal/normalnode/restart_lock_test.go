package normalnode

import (
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/transport"
)

// A writer may hold a role lock needed by Manifest under r.mu. Transport
// authorization on that send must finish without waiting for r.mu.
func TestRestartOrdinaryCheckLockOrder(t *testing.T) {
	w := newSimWorld(t, 9962)
	w.installBare()
	r := w.nodes[roleA].r
	peer := w.nodes[roleC].identity()
	r.mu.Lock()
	defer r.mu.Unlock()
	done := make(chan error, 1)
	go func() { done <- (endpointAuthorizer{r}).Check(peer, transport.Frame{}, transport.Outgoing) }()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("unbound traffic accepted")
		}
	case <-time.After(time.Second):
		t.Fatal("ordinary check waited for replication lock")
	}
}
