package transport

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/fsapi"
)

// Both launches of the peer run and greet without a pause, from both sides, while the authority names the second one, again and again.
func TestReviewLaunchNamedInARace(t *testing.T) {
	for round := range 40 {
		a := endpoint(t, takeoverConfig(t, 2, 12))
		old, named := endpoint(t, takeoverConfig(t, 3, 13)), endpoint(t, takeoverConfig(t, 3, 33))
		connect(t, a, old, Control)
		mine, theirs := openTakeover(t, a, named)
		back, there := openTakeover(t, named, a)
		addrA, _ := a.Address()
		addrOld, _ := old.Address()
		ctx, stop := context.WithCancel(t.Context())
		var wg sync.WaitGroup
		var after atomic.Bool
		var bad, tries atomic.Int32
		loop := func(e *Endpoint, peer fsapi.UUID, f func() (*Conn, error)) {
			for range 3 {
				wg.Go(func() {
					for ctx.Err() == nil {
						late := after.Load()
						tries.Add(1)
						if c, err := f(); err == nil {
							if late {
								bad.Add(1)
							}
							_ = c.Close()
						}
					}
				})
			}
		}
		loop(old, uid(2), func() (*Conn, error) { return old.Dial(ctx, uid(2), addrA, Control) })
		loop(a, uid(3), func() (*Conn, error) { return a.Dial(ctx, uid(3), addrOld, Control) })
		time.Sleep(time.Duration(round%8) * time.Millisecond)
		var names sync.WaitGroup
		for range 3 {
			names.Go(func() { a.NamesLaunch(uid(3), uid(33)) })
		}
		names.Wait()
		after.Store(true)
		a.mu.Lock()
		if s := a.sessions[uid(3)]; s != nil {
			t.Error("a session at the moment of the change lives on")
		}
		for c := range a.conns {
			if c.place == placeNormal && c.peerInc == uid(13) && !c.stopped() {
				t.Error("a connection of the old launch lives on")
			}
		}
		a.mu.Unlock()
		addrNamed, _ := named.Address()
		var live *Conn
		for end := time.Now().Add(4 * time.Second); live == nil && time.Now().Before(end); {
			live, _ = a.Dial(ctx, uid(3), addrNamed, Control)
		}
		if live == nil {
			t.Fatal("the named launch gets no session")
		}
		a.NamesLaunch(uid(3), uid(33)) // a repeated entry
		time.Sleep(5 * time.Millisecond)
		if live.stopped() {
			t.Fatal("the session of the named launch ended")
		}
		stop()
		wg.Wait()
		if bad.Load() != 0 {
			t.Fatalf("%d sessions of the old launch of %d tries", bad.Load(), tries.Load())
		}
		exchange(t, mine, theirs) // the ways of the reply to this very step
		exchange(t, back, there)
		for _, e := range []*Endpoint{a, old, named} {
			_ = e.Close()
		}
	}
}

// roleNegotiator refuses, as the normal authorizer does, each launch but the one that the authority names.
type roleNegotiator struct {
	Negotiator
	named fsapi.UUID
}

func (roleNegotiator) Check(cluster.Identity, Frame, Direction) error { return nil }
func (n roleNegotiator) Negotiate(p cluster.Identity, _ fsapi.UUID, _ []byte) error {
	if p.Incarnation != n.named {
		return errors.New("not the launch with the role")
	}
	return nil
}

// Nobody of the peer greeted this endpoint before the entry (this node was started again too). One greeting of another launch behind it.
func TestReviewLaunchNamedBeforeAnyGreeting(t *testing.T) {
	cfg := takeoverConfig(t, 2, 12)
	cfg.Authorizer = roleNegotiator{cfg.Authorizer.(Negotiator), uid(33)}
	a := endpoint(t, cfg)
	other, named := endpoint(t, takeoverConfig(t, 3, 13)), endpoint(t, takeoverConfig(t, 3, 33))
	a.NamesLaunch(uid(3), uid(33))
	addr, _ := other.Address()
	if _, err := a.Dial(short(t), uid(3), addr, Control); err == nil {
		t.Fatal("the launch without the role has a session")
	}
	_ = other.Close()
	addr, _ = named.Address()
	if _, err := a.Dial(short(t), uid(3), addr, Control); err != nil {
		t.Fatalf("the named launch is refused: %v", err)
	}
}

// The launch that a name replaced comes again once a later takeover gives the peer up: AnyLaunch remembers only the last one.
func TestReviewLaunchReplacedThenGivenUp(t *testing.T) {
	a := endpoint(t, takeoverConfig(t, 2, 12))
	first, named := endpoint(t, takeoverConfig(t, 3, 13)), endpoint(t, takeoverConfig(t, 3, 33))
	connect(t, a, first, Control)
	a.NamesLaunch(uid(3), uid(33))
	a.AnyLaunch(uid(3))
	for _, e := range []*Endpoint{named, first} {
		addr, _ := e.Address()
		if c, err := a.Dial(short(t), uid(3), addr, Control); err == nil {
			_ = c.Close()
			t.Errorf("launch %v, which a takeover stopped, has a session", e.cfg.Identity.Incarnation)
		}
	}
}
