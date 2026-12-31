package normalnode

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/ctxlock"
	"git.buetow.org/homelabfs/internal/vfs"
)

// named9c is a lock that somebody may hold while they wait for the own journal, the receiver or the node.
type named9c struct {
	name    string
	try     func() bool
	release func()
}

func (w *cutWorld) locks9c(m int) (out []named9c) {
	svc, r := w.svc[m], w.nodes[m].r
	out = []named9c{
		{"Replication.mu", r.mu.TryLock, r.mu.Unlock},
		{"CatchUp.mu", svc.mu.TryLock, svc.mu.Unlock},
		{"CatchUp.resync.mu", svc.resync.mu.TryLock, svc.resync.mu.Unlock},
		{"CatchUp.peersMu", svc.peersMu.TryLock, svc.peersMu.Unlock},
		{"CatchUp.asking", svc.asking.TryLock, svc.asking.Unlock},
		{"SharedJournals.mu", svc.journals.mu.TryLock, svc.journals.mu.Unlock},
		{"certificates.mu", r.order.certificates.mu.TryLock, r.order.certificates.mu.Unlock},
	}
	partners := &r.roles.partners
	out = append(out, named9c{"KeptPartners.mu", partners.mu.TryLock, partners.mu.Unlock})
	partners.mu.Lock()
	defer partners.mu.Unlock()
	for _, p := range partners.kept {
		out = append(out, named9c{"KeptPartner.lock", p.lock.TryLock, p.lock.Unlock})
	}
	return out
}

// Each step of a trim that holds the own journal, one lock of the node at a time held by somebody else for the whole step: releases, unlinks,
// reopens and compactions, of the own journals and of copies, with a write floor that is asked, and with one that refuses first.
func TestReview9cATrimAsksForNoOtherLock(t *testing.T) {
	w := newCutWorld(t, 8300, vfs.Lose)
	w.options = func(_ int, o *CatchUpOptions) { o.BelowStarts = time.Hour }
	w.serve()
	if !w.work(1) {
		t.Fatal("dark")
	}
	w.known(4)
	var asked, low atomic.Int64
	low.Store(1)
	held := map[string]int{}
	for m := range w.nodes {
		svc := w.svc[m]
		r := svc.current()
		svc.roles.room = newDiskRoom(func(context.Context) (vfs.Space, error) {
			asked.Add(1)
			if low.Load() > 0 {
				return vfs.Space{Free: 1}, nil
			}
			return vfs.Space{Free: 1 << 50}, nil
		}, w.nodes[m].r.roles.cfg.Limits)
		locks, n := w.locks9c(m), 0
		r.trims.o.Exclusive = func(ctx context.Context, fn func() error) error {
			return r.own.Exclusive(ctx, func() error {
				l := locks[n%len(locks)]
				n++
				if !l.try() {
					t.Errorf("node %d: %s is taken already", m, l.name)
					return fn()
				}
				held[l.name]++
				var free atomic.Bool
				unlock := func() {
					if free.CompareAndSwap(false, true) {
						l.release()
					}
				}
				defer unlock()
				stuck := time.AfterFunc(5*time.Second, func() {
					t.Errorf("node %d: a trim waits for %s", m, l.name)
					unlock()
				})
				defer stuck.Stop()
				return fn()
			})
		}
	}
	stopped, _ := w.passes(2)
	refused := 0
	for _, err := range stopped {
		if errors.Is(err, ErrWriteFloor) {
			refused++
		}
	}
	low.Store(0)
	for range 4 {
		w.more()
		w.passes(8)
	}
	stopped, gone := w.passes(6)
	t.Logf("held %v; the floor was asked %d times, and refused at %d nodes; gone %v, %v", held, asked.Load(), refused, gone, stopped)
	if refused == 0 || asked.Load() == 0 {
		t.Error("the write floor is not in it")
	}
	for m := range w.nodes {
		if stopped[m] != nil || gone[m][roleA] == 0 || gone[m][roleC] == 0 {
			t.Errorf("node %d trimmed %v: %v", m, gone[m], stopped[m])
		}
	}
}

// Somebody holds the lock of the node and waits for the own journal, as each hello and install does, again and again beside everything that a node
// does: steps, checkpoints of the receiver, starts, writes, transactions and trims. The wait has to end each time.
func TestReview9cHelloesBesideAllThatANodeDoes(t *testing.T) {
	w := newCutWorld(t, 8310, vfs.Lose)
	w.options = func(_ int, o *CatchUpOptions) { o.BelowStarts = time.Hour }
	w.serve()
	if !w.work(1) {
		t.Fatal("dark")
	}
	w.known(2)
	stop := make(chan struct{})
	done := make(chan int, roles)
	for _, m := range []int{roleB, roleC} { // for A: review_9c_hello_test.go
		r, own := w.nodes[m].r, w.svc[m].current().own
		go func() {
			n := 0
			for ; ; n++ {
				select {
				case <-stop:
					done <- n
					return
				case <-time.After(50 * time.Microsecond):
				}
				r.mu.Lock()
				ctx, end := context.WithTimeout(context.Background(), 5*time.Second)
				err := ctxlock.Lock(ctx, &own.lock)
				end()
				if err == nil {
					own.lock.Unlock()
				}
				r.mu.Unlock()
				if err != nil {
					t.Errorf("node %d: who holds the own journal waits for the lock of the node", m)
					done <- n
					return
				}
			}
		}()
	}
	for n := range 4 {
		w.more()
		if n%2 == 1 && !w.work(1) {
			t.Error("dark")
		}
		w.passes(6)
	}
	stopped, gone := w.passes(6)
	close(stop)
	t.Log(<-done, <-done, gone, stopped)
	for m := range w.nodes {
		if stopped[m] != nil || gone[m][roleA] == 0 {
			t.Errorf("node %d trimmed %v: %v", m, gone[m], stopped[m])
		}
	}
}
