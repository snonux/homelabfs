package normalnode

import (
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/transport"
)

func reviewPayload(f transport.Frame) any {
	if f.Kind != transport.NormalControl {
		return nil
	}
	c, err := record.DecodeControl(f.Body)
	if err != nil {
		return nil
	}
	return c.Payload
}

// reviewUntil polls for what another goroutine does.
func reviewUntil(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(20 * time.Second); !ok(); time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("never: ", what)
		}
	}
}

// Two syncs can stand behind one change: the first saw the change before it and was queued
// behind it. A checkpoint between the change and the first sync takes the claim, and both syncs
// stay held while A's copy does not go on. So there are more held syncs than claims, and the
// full view has to refuse the change all the same before a sync is refused, which ends the run.
func TestReviewHeldSyncsBeyondTheClaims(t *testing.T) {
	w := newRetireMount(t, 90401, 1)
	f := w.labMountWorld.file("file")
	w.writesSynced(f, "one")
	if err := w.round(); err != nil {
		t.Fatal(err)
	}
	w.ok(fsapi.Command{Operation: fsapi.Write, Object: f, Data: []byte("unsynced")})
	request, barrier, first := make(chan struct{}), make(chan struct{}), make(chan struct{}, 8)
	hook := func(f transport.Frame) error {
		switch reviewPayload(f).(type) {
		case record.Request:
			<-request
		case record.BarrierRequest:
			first <- struct{}{}
			<-barrier
		}
		return nil
	}
	w.net.refuse.set(hook)
	ended := make(chan fsapi.Result, 2)
	call := func(q fsapi.Command) {
		q.Mount = w.root.Home
		ended <- w.mount.call(t.Context(), fsapi.Cred{}, q)
	}
	go call(fsapi.Command{Operation: fsapi.Write, Object: f, Data: []byte("second")})
	reviewUntil(t, "the change is under way", func() bool {
		w.mount.mu.Lock()
		defer w.mount.mu.Unlock()
		return w.mount.running == 1 && len(w.clients[roleC].queue) == 0
	})
	time.Sleep(20 * time.Millisecond)
	go call(fsapi.Command{Operation: fsapi.Sync, Object: f, Durability: fsapi.FileDurability})
	reviewUntil(t, "the sync waits behind it", func() bool { return len(w.clients[roleC].queue) == 1 })
	close(request)
	<-first
	if err := w.round(); err != nil { // the checkpoint is at the second change
		t.Fatal(err)
	}
	if n := len(w.live()); n != 0 {
		t.Fatalf("%d claims after the checkpoint", n)
	}
	close(barrier)
	for range 2 {
		if r := <-ended; r.Code != fsapi.OK {
			t.Fatal(r.Code)
		}
	}
	w.net.refuse.set(nil)
	w.ok(fsapi.Command{Operation: fsapi.Sync, Object: f, Durability: fsapi.FileDurability})
	cl := w.closureOfA()
	t.Logf("%d held syncs, %d claims", len(cl.recipient.HeldBarriers()), len(w.live()))
	for n := 0; ; n++ { // A's copy goes no further
		r := w.do(fsapi.Command{Operation: fsapi.Write, Object: f, Data: []byte{byte(n)}})
		if r.Code != fsapi.OK {
			if w.mount.Failed() {
				t.Fatalf("change %d: %v, and the run is over", n, r.Code)
			}
			t.Logf("the view is full after %d changes: %v, %d held syncs", n, r.Code, len(cl.recipient.HeldBarriers()))
			break
		}
		if s := w.do(fsapi.Command{Operation: fsapi.Sync, Object: f, Durability: fsapi.FileDurability}); s.Code != fsapi.OK {
			t.Fatalf("sync %d: %v with %d held syncs and %d claims; the run is over: %t", n, s.Code, len(cl.recipient.HeldBarriers()), len(w.live()), w.mount.Failed())
		}
	}
	if err := w.round(); err != nil {
		t.Fatal(err)
	}
	w.writesSynced(f, "after")
}
