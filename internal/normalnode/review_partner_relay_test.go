package normalnode

import (
	"context"
	"errors"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// quickPartnerMounts is newPartnerMounts with a short time for a call that A passed on (3*reply).
func quickPartnerMounts(t *testing.T, seed uint64, reply time.Duration) *partnerMounts {
	t.Helper()
	w := newPartnerMounts(t, seed)
	w.clients[roleA].replyTimeout = reply
	return w
}

// The node tells A of itself (LabMount) before its front end answers (Serve). A call of A's client in between must not make A give up that node for
// the whole session when the other one is gone.
func TestReviewPartnerANodeThatServesALittleLater(t *testing.T) {
	w := newPartnerMounts(t, 92000)
	w.loses(roleB)
	m := w.mounts[roleC]
	old := m.server.Swap(nil)
	if got, err := w.relay.Relay(t.Context(), nfsRecord(8, "early")); err != nil || len(got) != 0 {
		t.Fatalf("%q, %v", got, err)
	}
	m.server.Store(old)
	for end := time.Now().Add(3 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		got, err := w.relay.Relay(t.Context(), nfsRecord(8, "later"))
		if err != nil {
			t.Fatal(err)
		}
		if len(got) > 0 {
			return
		}
	}
	t.Errorf("C serves and its session lives (%v), and A passes nothing on to it", w.hears(roleC))
}

// holdsSlot lets C take the slot and go.
func (w *partnerMounts) holdsSlot() {
	w.t.Helper()
	w.cutAt(3)
	go w.mounts[roleC].call(w.t.Context(), fsapi.Cred{}, fsapi.Command{Operation: fsapi.Create, Mount: w.root.Home, Parent: w.root, Name: "ofC", Mode: 0o644, Flags: clientFlags})
	w.until("C's end", func() bool { _, ok := w.nodes[roleA].r.SessionWith(w.nodes[roleC].launch.Node); return !ok })
	w.net.settle()
	if who, open := w.holder(); !open || who != w.nodes[roleC].launch.Node {
		w.t.Fatal("C does not hold the slot")
	}
}

// C dies with the slot. A's client writes on through B: it is asked to wait, and its session with B stays.
func TestReviewPartnerWritesBehindADeadHolder(t *testing.T) {
	w := quickPartnerMounts(t, 92010, 4*time.Second) // 12 s; the mount asks for 5
	w.loses(roleB)
	w.opens(roleB)
	w.holdsSlot()
	session, _ := w.nodes[roleB].r.SessionWith(w.nodes[roleA].launch.Node)
	got, err := w.relay.Relay(t.Context(), nfsRecord(8, "ofA"))
	t.Logf("a change: %q, %v", got, err)
	if err != nil {
		t.Error("A's client is told IO and not to wait")
	}
	if now, _ := w.nodes[roleB].r.SessionWith(w.nodes[roleA].launch.Node); now != session {
		t.Error("the session with B ended")
	}
}

// As before, but C takes the slot between the change and the sync of one call at B.
func TestReviewPartnerSyncBehindADeadHolder(t *testing.T) {
	w := quickPartnerMounts(t, 92020, time.Second)
	w.loses(roleC)
	w.relays("at B", nfsRecord(8, "first"), roleB)
	w.ac = w.opens(roleC)
	inner := w.server(roleB)
	done := false
	w.mounts[roleB].Serve(func(ctx context.Context, raw []byte) []byte {
		if raw[23] != 8 || done {
			return inner(ctx, raw)
		}
		done = true
		m := w.mounts[roleB]
		if r := m.call(ctx, fsapi.Cred{}, fsapi.Command{Operation: fsapi.Create, Mount: w.root.Home, Parent: w.root, Name: "ofA", Mode: 0o644, Flags: clientFlags}); r.Code != fsapi.OK {
			t.Errorf("the change: %v", r.Code)
		}
		w.holdsSlot()
		r := m.call(ctx, fsapi.Cred{}, fsapi.Command{Operation: fsapi.Sync, Mount: w.root.Home, Object: w.root, Durability: fsapi.DirectoryDurability})
		t.Logf("the sync: %v", r.Code)
		return []byte("done")
	})
	got, err := w.relay.Relay(t.Context(), nfsRecord(8, "x"))
	t.Logf("the change: %q, %v", got, err)
	if !errors.Is(err, fsapi.IO) { // the change is done and its sync is not, so nothing else is true
		t.Errorf("A's client is told %v", err)
	}
	w.loses2(roleB)
	w.opens(roleB)
	for i := range 4 {
		ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
		began := time.Now()
		got, err := w.relay.Relay(ctx, nfsRecord(1, ""))
		cancel()
		_, ok := w.nodes[roleA].r.SessionWith(w.nodes[roleB].launch.Node)
		t.Logf("a read %d: %q, %v, after %v; session with B: %v", i, got, err, time.Since(began).Round(time.Millisecond), ok)
		if len(got) == 0 {
			t.Errorf("read %d of A's client has no answer, though B is well", i)
		}
	}
	r := w.mounts[roleB].call(t.Context(), fsapi.Cred{}, fsapi.Command{Operation: fsapi.Getattr, Mount: w.root.Home, Object: w.root})
	if r.Code != fsapi.OK || w.mounts[roleB].Failed() {
		t.Errorf("a read of B's own client: %v", r.Code)
	}
	w.mounts[roleB].Quit()
}

// loses2 ends what node still has of its session with A, which A has ended.
func (w *partnerMounts) loses2(node int) {
	if id, ok := w.nodes[node].r.SessionWith(w.nodes[roleA].launch.Node); ok {
		w.nodes[node].r.CloseSession(id)
	}
	w.net.settle()
}

// B becomes the sequencer while a change of B's client waits for a leader. It had no effect, so the client is to ask again.
func TestReviewPartnerAChangeWhileBBecomesTheLeader(t *testing.T) {
	w := newPartnerMounts(t, 92030)
	w.loses(roleB)
	w.loses2(roleB)
	out := make(chan fsapi.Result, 1)
	m := w.mounts[roleB]
	go func() {
		out <- m.call(t.Context(), fsapi.Cred{}, fsapi.Command{Operation: fsapi.Mkdir, Mount: w.root.Home, Parent: w.root, Name: "d", Mode: 0o755})
	}()
	time.Sleep(300 * time.Millisecond)
	r := w.nodes[roleB].r
	r.mu.Lock()
	next, hash := *r.authority, r.hash
	next.Sequencer, next.OwnerPartner = next.OwnerPartner, next.Sequencer
	hash[0] ^= 1
	r.authority, r.hash = &next, hash
	r.mu.Unlock()
	got := <-out
	t.Logf("the client of B is told %v", got.Code)
	if got.Code != fsapi.Unavailable && got.Code != fsapi.IO {
		t.Errorf("the client of B is told %v", got.Code)
	}
	if !m.Leads() || m.Failed() || !m.ended() {
		t.Error("B leads")
	}
}

// A's client gets a read while many changes of C's own clients run and C goes: an A that never asked for the call's change.
func TestReviewPartnerOtherRequestsCount(t *testing.T) {
	w := newPartnerMounts(t, 92040)
	w.within.Store(new(func(node int) {
		if node == roleC {
			if r := w.mounts[roleC].call(t.Context(), fsapi.Cred{}, fsapi.Command{Operation: fsapi.Mkdir, Mount: w.root.Home, Parent: w.root, Name: "own", Mode: 0o755}); r.Code != fsapi.OK {
				t.Errorf("%v", r.Code)
			}
			w.loses(roleC)
		}
	}))
	_, err := w.relay.Relay(t.Context(), nfsRecord(8, "one"))
	t.Logf("a change that never began, beside one of C's own clients: %v", err)
	if err != nil && !errors.Is(err, fsapi.IO) {
		t.Error(err)
	}
}
