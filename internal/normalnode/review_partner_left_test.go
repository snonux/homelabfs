package normalnode

import (
	"context"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// B leaves a call of A whose change was done and whose sync was not. The next COMMIT of B's own client sends a barrier and is not
// told that an earlier one covers all. The mount at B goes on.
func TestReviewPartnerALeftSyncIsNotCounted(t *testing.T) {
	w := newPartnerMounts(t, 92200)
	w.loses(roleC)
	m := w.mounts[roleB]
	w.relays("first", nfsRecord(8, "first"), roleB)
	over := make(chan struct{})
	m.Serve(func(ctx context.Context, _ []byte) []byte {
		defer close(over)
		if r := m.call(ctx, fsapi.Cred{}, fsapi.Command{Operation: fsapi.Create, Mount: w.root.Home, Parent: w.root, Name: "ofA", Mode: 0o644, Flags: clientFlags}); r.Code != fsapi.OK {
			t.Errorf("the change: %v", r.Code)
		}
		w.loses(roleB)
		w.loses2(roleB)
		if r := m.call(ctx, fsapi.Cred{}, fsapi.Command{Operation: fsapi.Sync, Mount: w.root.Home, Object: w.root, Durability: fsapi.DirectoryDurability}); r.Code != fsapi.IO {
			t.Errorf("the sync: %v", r.Code)
		}
		return []byte("nobody hears it")
	})
	if _, err := w.relay.Relay(t.Context(), nfsRecord(8, "x")); err == nil {
		t.Error("A's client is not told IO")
	}
	<-over // A's client is told before B has left the call
	w.net.settle()
	w.net.open(roleA, roleB)
	w.until("B's mount has A again", func() bool { return !m.Away() })
	m.mu.Lock()
	changes, covered := m.changes, m.covered
	m.mu.Unlock()
	if changes == covered {
		t.Errorf("%d changes, %d covered", changes, covered)
	}
	if r := m.call(t.Context(), fsapi.Cred{}, fsapi.Command{Operation: fsapi.Sync, Mount: w.root.Home, Object: w.root, Durability: fsapi.DirectoryDurability}); r.Code != fsapi.OK || m.Failed() {
		t.Errorf("the next sync: %v, failed %v", r.Code, m.Failed())
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.covered != m.changes {
		t.Errorf("%d changes, %d covered", m.changes, m.covered)
	}
}
