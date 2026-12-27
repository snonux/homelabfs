package normalnode

import (
	"math/rand/v2"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/transport"
)

// Second review: Lost, Failed and end on both sides at any moment of an RPC.
// Nothing hangs, a success is a published change, and at most the changes that
// were asked for are sent.
func TestReview2LabEndpointEndStorm(t *testing.T) {
	var ok, over int
	w, a, _ := labEndpoints(t, 97099)
	began := time.Now()
	if _, err := labRPC(t, a, 1, numberedCreate(w, "file")); err != nil {
		t.Fatal(err)
	}
	usual := time.Since(began)
	t.Logf("an RPC takes %v", usual)
	for i := range 60 {
		w, a, c := labEndpoints(t, 97100+uint64(i))
		for x, y := range map[int]int{roleA: roleC, roleC: roleA} { // as the end of a socket does
			w.nodes[x].r.OnSessionClose(func(id record.UUID) { go w.nodes[y].r.CloseSession(id) })
		}
		stop := make(chan struct{})
		var side sync.WaitGroup
		for _, e := range []*LabEndpoint{a, c} {
			for range 2 {
				side.Go(func() {
					for {
						select {
						case <-stop:
							return
						case <-time.After(500 * time.Microsecond):
							e.Failed()
						}
					}
				})
			}
		}
		asked := []*LabEndpoint{a, c}[i%2]
		victim := []*LabEndpoint{a, c}[i/2%2]
		var err error
		rlnWithin(t, "the storm", 30*time.Second, func() {
			var g sync.WaitGroup
			g.Go(func() { _, err = labRPC(t, asked, 1, numberedCreate(w, "file")) })
			time.Sleep(rand.N(4 * usual))
			g.Go(victim.Lost)
			if i%3 == 0 {
				g.Go(func() { w.nodes[roleC].r.CloseSession(w.ac) })
			}
			if i%5 == 0 {
				g.Go(func() { _ = w.clients[roleC].Close() })
			}
			g.Wait()
		})
		if !victim.Failed() {
			t.Fatal("not ended")
		}
		w.until("both ends are over", func() bool { return a.Failed() && c.Failed() })
		close(stop)
		side.Wait()
		if n := w.net.requestsSent(); n > 1 {
			t.Fatalf("%d REQUESTs", n)
		}
		if err == nil {
			ok++
			if w.published() != 1 {
				t.Fatalf("round %d: success without a publication", i)
			}
		} else {
			over++
		}
	}
	t.Logf("%d succeeded before the end, %d did not", ok, over)
}

// C ends its endpoint while its gate runs a step of A that waits for A's word.
func TestReview2LostAtCWhileAStepWaits(t *testing.T) {
	w := newClientWorldWith(t, 97300, ClientOptions{Numbered: true, Barriers: true, LabNFS: true, ReplyTimeout: 3 * time.Second})
	a, err := w.clients[roleA].LabEndpoint()
	if err != nil {
		t.Fatal(err)
	}
	c, err := w.clients[roleC].LabEndpoint()
	if err != nil {
		t.Fatal(err)
	}
	var held atomic.Bool
	w.net.lose.set(func(f transport.Frame) bool { // C's REQUEST never arrives
		if !isFrontend(f) && f.Source == w.nodes[roleC].launch.Node {
			held.Store(true)
			return true
		}
		return false
	})
	got := make(chan fsapi.Result, 1)
	go func() { got <- a.Call(t.Context(), 1, fsapi.Cred{}, numberedCreate(w, "file")) }()
	w.until("the REQUEST", held.Load)
	began := time.Now()
	rlnWithin(t, "Lost at C", 10*time.Second, c.Lost)
	t.Logf("Lost at C took %v", time.Since(began))
	w.nodes[roleA].r.CloseSession(w.ac)
	select {
	case r := <-got:
		if r.Code != fsapi.IO {
			t.Fatal(r.Code)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("A waits on")
	}
}

// Ended endpoints stay ended. (authz gives A and C no second session.)
func TestReview2EndIsFinal(t *testing.T) {
	w, a, c := labEndpoints(t, 97400)
	if _, err := labRPC(t, a, 1, numberedCreate(w, "file")); err != nil {
		t.Fatal(err)
	}
	c.Lost()
	w.nodes[roleA].r.CloseSession(w.ac)
	a.Failed()
	for range 50 {
		if !a.Failed() || !c.Failed() {
			t.Fatal("an endpoint came back")
		}
		a.Lost()
		c.Lost()
		if a.Observed(t.Context(), 1) == nil || c.Call(t.Context(), 9, fsapi.Cred{}, numberedCreate(w, "x")).Code != fsapi.IO {
			t.Fatal("an ended endpoint answers")
		}
	}
}

// B goes, and comes back under a new session, while the run is idle: no end.
func TestReview2BGoesNoFalseEnd(t *testing.T) {
	w, a, c := labEndpoints(t, 97500)
	if _, err := labRPC(t, a, 1, numberedCreate(w, "file")); err != nil {
		t.Fatal(err)
	}
	id, ok := w.nodes[roleA].r.SessionWith(w.nodes[roleB].launch.Node)
	if !ok {
		t.Fatal("no session with B")
	}
	w.nodes[roleA].r.CloseSession(id)
	w.nodes[roleB].r.CloseSession(id)
	for range 100 {
		if a.Failed() || c.Failed() {
			t.Fatal("the end of B ended the run")
		}
	}
	w.net.open(roleA, roleB)
	if a.Failed() || c.Failed() {
		t.Fatal("B's return ended the run")
	}
	if _, err := labRPC(t, c, 2, numberedCreate(w, "later")); err != nil {
		t.Fatal(err)
	}
}
