package normalnode

import (
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/transport"
)

// Independent review of 6913dc0..217f5e5, at the endpoints themselves.

func rlnWithin(t *testing.T, what string, limit time.Duration, do func()) {
	t.Helper()
	done := make(chan struct{})
	go func() { defer close(done); do() }()
	select {
	case <-done:
	case <-time.After(limit):
		t.Fatalf("%s does not end within %v", what, limit)
	}
}

// Either node's client closes at a different moment of an RPC of A, while the
// daemon's loop asks both endpoints whether they have ended. Nothing hangs, no
// REQUEST is sent twice, and a success is always a published change.
func TestReviewLabEndpointCloseDuringCall(t *testing.T) {
	for i := range 24 {
		w, a, c := labEndpoints(t, 95100+uint64(i))
		victim := []int{roleA, roleC}[i%2]
		stop := make(chan struct{})
		var polls sync.WaitGroup
		for _, e := range []*LabEndpoint{a, c} {
			polls.Go(func() {
				for {
					select {
					case <-stop:
						return
					case <-time.After(200 * time.Microsecond):
						e.Failed()
					}
				}
			})
		}
		var err error
		rlnWithin(t, "the call and the close", 25*time.Second, func() {
			var g sync.WaitGroup
			g.Go(func() { _, err = labRPC(t, a, 1, numberedCreate(w, "file")) })
			time.Sleep(time.Duration(i/2) * 300 * time.Microsecond)
			if e := w.clients[victim].Close(); e != nil {
				t.Error(e)
			}
			// As the daemon does next. These links have no socket that tells the other end.
			w.nodes[roleC].r.CloseSession(w.ac)
			w.nodes[roleA].r.CloseSession(w.ac)
			g.Wait()
		})
		close(stop)
		polls.Wait()
		if n := w.net.requestsSent(); n > 1 {
			t.Fatalf("round %d: %d REQUESTs", i, n)
		}
		if err == nil && w.published() != 1 {
			t.Fatalf("round %d: success without a publication", i)
		}
		if got := a.Call(t.Context(), 2, fsapi.Cred{}, numberedCreate(w, "second")); got.Code == fsapi.OK {
			t.Fatalf("round %d: a change after the close", i)
		}
	}
}

// C's own endpoint ends by an XID that A has passed. C's daemon then says that
// every call gets an error from now on; the gate and A go on all the same.
func TestReviewLabEndpointAGoesOnAfterCEnded(t *testing.T) {
	w, a, c := labEndpoints(t, 95200)
	if _, err := labRPC(t, a, 10, numberedCreate(w, "first")); err != nil {
		t.Fatal(err)
	}
	if got := c.Call(t.Context(), 5, fsapi.Cred{}, numberedCreate(w, "refused")); got.Code == fsapi.OK {
		t.Fatal("an XID below A's was admitted")
	}
	if c.Observed(t.Context(), 5) == nil || !c.Failed() {
		t.Fatal("C released an RPC that the gate never admitted")
	}
	if _, err := labRPC(t, a, 11, numberedCreate(w, "second")); err == nil {
		t.Errorf("C's endpoint has ended and says that the run is over, but A still changes the volume (published %d)", w.published())
	}
}

// C does not answer, and its session stays: A's step has no limit of its own,
// whatever C's own limits are.
func TestReviewLabEndpointSilentC(t *testing.T) {
	w, a, _ := labEndpoints(t, 95300)
	w.net.lose.set(func(f transport.Frame) bool {
		return isFrontend(f) && f.Source == w.nodes[roleC].launch.Node
	})
	done := make(chan fsapi.Result, 1)
	go func() { done <- a.Call(t.Context(), 1, fsapi.Cred{}, numberedCreate(w, "file")) }()
	select {
	case got := <-done:
		t.Logf("ended with %v", got.Code)
		return
	case <-time.After(3 * time.Second):
		t.Logf("still waiting after 3 s; it ends only with its context, the session or the client")
	}
	rlnWithin(t, "A's client", 10*time.Second, func() { _ = w.clients[roleA].Close() })
	if got := <-done; got.Code != fsapi.IO {
		t.Fatalf("%v", got.Code)
	}
}
