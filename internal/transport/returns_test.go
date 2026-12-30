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

// The authority after that names one launch of it again, and then a takeover gives it up once more.
func TestOnlyLaunch(t *testing.T) {
	a, b, _, _ := pair(t)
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
	a.OnlyLaunch(uid(3), uid(99)) // of a node that never was away: nothing
	if a.incarnations[uid(3)] != b.cfg.Identity.Incarnation {
		t.Fatal("the expectation of a node that was not away changed")
	}
	a.AnyLaunch(uid(3))
	_ = b.Close()
	second := launch(uid(33))
	live, _ := connect(t, a, second, Control)
	a.OnlyLaunch(uid(3), uid(33))
	if live.stopped() {
		t.Fatal("the session of the launch with the role ended")
	}
	_ = live.Close()
	third := launch(uid(34))
	refused(third, "another launch came than the one with the role")
	live, _ = connect(t, a, second, Control)
	a.AnyLaunch(uid(3))
	if !live.stopped() {
		t.Fatal("a session of the launch that was stopped lives on")
	}
	refused(second, "the launch that the later takeover stopped came again")
	_ = second.Close()
	next, _ := connect(t, a, third, Control)
	a.OnlyLaunch(uid(3), uid(35))
	if !next.stopped() {
		t.Fatal("a session of a launch without the role lives on")
	}
	_ = third.Close()
	refused(launch(uid(34)), "a launch without the role came")
}

// A takeover was begun anew after the node was started again: the authority names a launch that is not the one of the session before, and
// nothing gave the node up in between.
func TestNamesLaunch(t *testing.T) {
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
	a.NamesLaunch(uid(3), fsapi.UUID{})
	a.NamesLaunch(uid(3), first)
	if c.stopped() || a.incarnations[uid(3)] != first {
		t.Fatal("the launch with the role lost its session")
	}
	a.NamesLaunch(uid(3), uid(33))
	if !c.stopped() {
		t.Fatal("a session of a launch without the role lives on")
	}
	refused(b, "the launch before came again")
	_ = b.Close()
	second := launch(uid(33))
	live, _ := connect(t, a, second, Control)
	refused(launch(uid(34)), "a launch without the role came")
	if live.stopped() {
		t.Fatal("it ended the session")
	}
	a.NamesLaunch(uid(4), uid(44)) // nobody of that node greeted yet, and an old launch may not be first
	if a.incarnations[uid(4)] != uid(44) {
		t.Fatal("a node that never greeted has no expectation")
	}
}
