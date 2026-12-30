package transport

import (
	"context"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// A node that a takeover gave up: each launch of it is taken but the one before, and only one at a time (task ad5, T14).
func TestAnyLaunch(t *testing.T) {
	a, b, c, _ := pair(t)
	launch := func(inc fsapi.UUID) *Endpoint {
		cfg := config(t, 3)
		cfg.Identity.Incarnation = inc
		return endpoint(t, cfg)
	}
	refused := func(e *Endpoint, why string) {
		t.Helper()
		addr, _ := e.Address()
		if c, err := a.Dial(context.Background(), uid(3), addr, Control); err == nil {
			_ = c.Close()
			t.Fatal(why)
		}
	}
	first := b.cfg.Identity.Incarnation
	a.AnyLaunch(uid(3))
	if !c.stopped() {
		t.Fatal("a session of the launch before lives on")
	}
	refused(b, "the launch before came again")
	_ = b.Close()
	second := launch(uid(33))
	live, _ := connect(t, a, second, Control)
	third := launch(uid(34))
	refused(third, "another launch came while one has a session")
	if live.stopped() {
		t.Fatal("the other launch ended the session")
	}
	_ = live.Close()
	_ = second.Close()
	next, _ := connect(t, a, third, Control)
	_ = next.Close()
	_ = third.Close()
	a.AnyLaunch(uid(3)) // again: it changes nothing
	refused(launch(first), "the launch before came again, later")
}
