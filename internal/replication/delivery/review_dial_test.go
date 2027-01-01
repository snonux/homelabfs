package delivery_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/delivery"
)

type countedPeer struct {
	delivery.Peer
	closed func()
}

func (p countedPeer) Close() error { p.closed(); return p.Peer.Close() }

// Passes, replaced lifetimes and the end of the sender run beside dials of any length: each session is closed once.
func TestReviewEachDialledSessionIsClosedOnce(t *testing.T) {
	for range 30 {
		c := newCluster(t)
		c.origin.append(2)
		var mu sync.Mutex
		opened, closed, n := 0, map[int]int{}, 0
		s, err := delivery.NewSender(delivery.SenderConfig{Self: c.origin.launch, Volume: u(2), Replicas: c.launches(),
			Held: []delivery.Held{{Stream: c.origin.stream, Source: c.origin.src}}, Credits: catchUpBudget(t), DialPatience: time.Millisecond, Dialed: func() {},
			Dial: func(ctx context.Context, l record.Launch) (delivery.Peer, error) {
				mu.Lock()
				n++
				k := n
				mu.Unlock()
				time.Sleep(time.Duration(k%4) * time.Millisecond) // does not look at ctx
				if k%5 == 0 {
					return nil, errors.New("no")
				}
				mu.Lock() // the cluster of these tests has no lock of its own
				defer mu.Unlock()
				p, err := c.dial(context.WithoutCancel(ctx), l)
				if err != nil {
					return nil, err
				}
				opened++
				return countedPeer{p, func() { mu.Lock(); closed[k]++; mu.Unlock() }}, nil
			}})
		if err != nil {
			t.Fatal(err)
		}
		var wg sync.WaitGroup
		wg.Go(func() {
			for range 12 {
				_, _ = s.Pass(t.Context())
			}
		})
		wg.Go(func() {
			for i := range 12 {
				s.SetReplicas(c.launches()[i%2:])
				time.Sleep(time.Millisecond)
			}
		})
		wg.Wait()
		_ = s.Close()
		mu.Lock()
		if len(closed) != opened {
			t.Errorf("%d sessions opened, %d closed", opened, len(closed))
		}
		for k, times := range closed {
			if times != 1 {
				t.Errorf("session %d closed %d times", k, times)
			}
		}
		mu.Unlock()
	}
}
