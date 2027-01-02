package delivery_test

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/delivery"
)

// slowDial is a sender with DialPatience, whose dial to the first replica waits for open.
func slowDial(t *testing.T, c *memCluster) (s *delivery.Sender, open chan struct{}, dialed chan struct{}, dials *atomic.Int32) {
	open, dialed, dials = make(chan struct{}), make(chan struct{}, 16), new(atomic.Int32)
	slow := c.launches()[0]
	s, err := delivery.NewSender(delivery.SenderConfig{Self: c.origin.launch, Volume: u(2), Replicas: c.launches(),
		Held: []delivery.Held{{Stream: c.origin.stream, Source: c.origin.src}}, Credits: catchUpBudget(t),
		DialPatience: 20 * time.Millisecond, Dialed: func() { dialed <- struct{}{} },
		Dial: func(ctx context.Context, l record.Launch) (delivery.Peer, error) {
			if l == slow {
				dials.Add(1)
				select {
				case <-open:
				case <-ctx.Done():
					return nil, ctx.Err()
				}
			}
			return c.dial(ctx, l)
		}})
	if err != nil {
		t.Fatal(err)
	}
	return s, open, dialed, dials
}

// A replica that answers nothing does not hold up the others, and is there once its dial ends.
func TestADialThatHangsHoldsUpNobody(t *testing.T) {
	c := newCluster(t)
	c.origin.append(3)
	s, open, dialed, dials := slowDial(t, c)
	began := time.Now()
	rep := pass(t, s)
	if took := time.Since(began); took > 2*time.Second || rep.Sent == 0 || len(rep.Disconnected) != 1 {
		t.Fatalf("a pass of %v sent %d frames, disconnected are %v", took, rep.Sent, rep.Disconnected)
	}
	pass(t, s)
	if n := dials.Load(); n != 1 {
		t.Fatalf("%d dials at once", n)
	}
	close(open)
	for range len(c.launches()) {
		<-dialed
	}
	pass(t, s)
	c.assertConverged(pass(t, s))
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
}

// The end of the sender, and of a lifetime, end the dial to it and the session that it may still bring.
func TestADialEndsWithItsSender(t *testing.T) {
	for _, how := range []string{"close", "replaced", "close behind the dial"} {
		c := newCluster(t)
		c.origin.append(1)
		s, open, dialed, _ := slowDial(t, c)
		pass(t, s)
		switch how {
		case "replaced":
			s.SetReplicas(c.launches()[1:])
		case "close behind the dial":
			close(open)
			for range len(c.launches()) {
				<-dialed
			}
		}
		if err := s.Close(); err != nil {
			t.Fatalf("%s: %v", how, err)
		}
	}
}
