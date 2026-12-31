package normalnode

import (
	"context"
	"os"
	"runtime"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
	"git.buetow.org/homelabfs/internal/vfs"
)

// within9c ends the process if what does not come to its end: mutexes that wait for each other hold every cleanup too. It prints who waits.
func within9c(t *testing.T, what string, do func()) {
	t.Helper()
	end := time.AfterFunc(15*time.Second, func() {
		at := make([]byte, 4<<20)
		_, _ = os.Stderr.Write(at[:runtime.Stack(at, true)])
		panic("DEADLOCK: " + t.Name() + ": " + what)
	})
	defer end.Stop()
	do()
}

// A says hello to B and C again and again (Manifest, which each new session asks once) while a client of A writes. No trim runs.
func TestReview9cAHelloOfABesideItsOwnWrites(t *testing.T) {
	w := newCutWorld(t, 8320, vfs.Lose)
	w.serve()
	if !w.work(1) {
		t.Fatal("dark")
	}
	r := w.nodes[roleA].r
	stop, done := make(chan struct{}), make(chan int)
	go func() {
		for n := 0; ; n++ {
			select {
			case <-stop:
				done <- n
				return
			case <-time.After(20 * time.Microsecond):
			}
			r.mu.Lock()
			var ids []record.UUID
			for id, s := range r.sessions {
				s.local = nil // as in a new session
				ids = append(ids, id)
			}
			r.mu.Unlock()
			for _, id := range ids {
				if _, err := r.Manifest(id); err != nil {
					t.Error(err)
				}
			}
		}
	}()
	within9c(t, "writes beside hellos", func() {
		for range 15 {
			w.more()
		}
		close(stop)
		t.Logf("%d hellos", <-done)
	})
}

// atGrant9c calls beside while A's Machine gives out the grant of an own write of A, inside the stream lock.
type atGrant9c struct {
	sequencer.Network
	self   record.Launch
	beside func()
}

func (c *atGrant9c) Grant(ctx context.Context, to record.Launch, frame []byte) error {
	if b := c.beside; to == c.self && b != nil {
		c.beside = nil
		b()
	}
	return c.Network.Grant(ctx, to, frame)
}

// The daemon of A ends at the moment in which A's Machine gives out the grant of an own write.
func TestReview9cAEndsWithinAGrantOfItsOwn(t *testing.T) {
	w := newCutWorld(t, 8330, vfs.Lose)
	w.serve()
	if !w.work(1) {
		t.Fatal("dark")
	}
	a, closed := w.nodes[roleA].r, make(chan error, 1)
	log := w.closure().published
	log.next = &atGrant9c{Network: log.next, self: a.local, beside: func() {
		go func() { closed <- a.Close() }()
		time.Sleep(100 * time.Millisecond) // Close has the lock of the node, and waits for the stream
	}}
	within9c(t, "the end of A", func() {
		w.asks("the last one")
		t.Log(<-closed)
	})
}

// atRequest9c calls beside while A's origin sends the REQUEST of an own write of A, under the origin's lock.
type atRequest9c struct {
	*watchedCarrier
	beside func()
}

func (c *atRequest9c) Control(ctx context.Context, to record.Launch, m record.NormalControl) error {
	if _, is := m.Payload.(record.Request); is && to == c.self && c.beside != nil {
		b := c.beside
		c.beside = nil
		b()
	}
	return c.watchedCarrier.Control(ctx, to, m)
}

// A says hello, as to a node that comes back, at the moment in which a client of A begins a write. No trim runs.
func TestReview9cAHelloWithinARequestOfItsOwn(t *testing.T) {
	var at *atRequest9c
	w := newCutWorldWith(t, 8340, vfs.Lose, func(c *RoleConfig) {
		shortInstances(c)
		if a, is := c.Carrier.(*watchedCarrier); is {
			at = &atRequest9c{watchedCarrier: a}
			c.Carrier = at
		}
	})
	w.serve()
	if !w.work(1) {
		t.Fatal("dark")
	}
	a, said := w.nodes[roleA].r, make(chan error, 1)
	at.beside = func() {
		go func() {
			a.mu.Lock()
			var of record.UUID
			for id, s := range a.sessions {
				of, s.local = id, nil // as in a new session
			}
			a.mu.Unlock()
			_, err := a.Manifest(of)
			said <- err
		}()
		time.Sleep(100 * time.Millisecond) // Manifest has the lock of the node, and waits for the origin
	}
	within9c(t, "a hello within a request", func() {
		w.asks("mine")
		t.Log(<-said)
	})
}
