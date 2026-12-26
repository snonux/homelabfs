package daemoncli

import (
	"context"
	"errors"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/fsapi"
)

// The client of etcd that all share (T6 slice 6i-2a, task ad5; docs/spec/Takeover/16-the-steps-at-a-serving-node.md).

// inTime fails the test if f waits for somebody.
func inTime(t *testing.T, what string, f func()) {
	t.Helper()
	done := make(chan struct{})
	go func() { defer close(done); f() }()
	select {
	case <-done:
	case <-time.After(time.Minute): // for ever, if it waits: a loaded machine can need seconds
		t.Fatal(what, "waits")
	}
}

// An opening that hangs, at a certificate file on a bad disk, holds up only the read that wants the
// client, and that one until its own time is over, or for openingWait. The others go on with the client that is there,
// and none opens a second one. A client that comes later is used, or closed after the end.
func TestAnOpeningThatHangs(t *testing.T) {
	for _, ended := range []bool{false, true} {
		old, late := &scriptedGrants{t: t, err: coord.ErrUnavailable}, &scriptedGrants{t: t}
		begun, let, opens := make(chan struct{}, 9), make(chan struct{}), 0
		g := &reopeningGrants{client: old, open: func() (grantClient, error) {
			opens++
			begun <- struct{}{}
			<-let
			return late, nil
		}}
		ctx, cancel := context.WithCancel(t.Context())
		first := make(chan error, 1)
		go func() { _, err := g.GetGrant(ctx, uuidN(1)); first <- err }()
		<-begun
		inTime(t, "a read beside the opening", func() {
			if _, err := g.GetGrant(t.Context(), uuidN(2)); !errors.Is(err, coord.ErrUnavailable) {
				t.Error(err)
			}
		})
		if ended {
			cancel()
		}
		inTime(t, "the read whose time is over", func() {
			if err := <-first; !errors.Is(err, coord.ErrUnavailable) || errors.Is(err, context.Canceled) {
				t.Error(err)
			}
		})
		cancel()
		if old.closed.Load() {
			t.Fatal("the only client is closed")
		}
		if ended {
			inTime(t, "the end", func() {
				if err := errors.Join(g.Close(), g.Close()); err != nil {
					t.Error(err)
				}
			})
			if !old.closed.Load() {
				t.Fatal("not closed at the end")
			}
		}
		close(let)
		client := late
		if !ended {
			client = old
		}
		for start := time.Now(); !client.closed.Load(); time.Sleep(time.Millisecond) {
			if time.Since(start) > time.Minute {
				t.Fatalf("ended %v: the client that nobody needs stays open", ended)
			}
		}
		if _, err := g.GetGrant(t.Context(), uuidN(3)); ended != errors.Is(err, coord.ErrUnavailable) {
			t.Fatalf("ended %v: %v", ended, err)
		}
		if !ended {
			if err := g.Close(); err != nil || !late.closed.Load() {
				t.Fatal("the new client:", err)
			}
		}
		if opens != 1 {
			t.Fatalf("%d openings", opens)
		}
	}
}

// The end waits for no read, neither on the client in use nor on one that was replaced. Each client
// is closed once, by the read that leaves it last, and a read that comes after the end asks nobody.
func TestTheEndBesideReads(t *testing.T) {
	hang := func() *slowGrants {
		return &slowGrants{&scriptedGrants{t: t, err: coord.ErrUnavailable}, make(chan struct{}), make(chan struct{})}
	}
	all := []*slowGrants{hang(), hang()}
	opens := 0
	g := &reopeningGrants{client: all[0], open: func() (grantClient, error) { opens++; return all[1], nil }}
	hung := make(chan error, 2)
	read := func(c *slowGrants) {
		go func() { _, err := g.GetGrant(t.Context(), uuidN(1)); hung <- err }()
		<-c.inside
	}
	read(all[0])
	if _, err := g.GetAttempt(t.Context(), uuidN(2)); !errors.Is(err, coord.ErrUnavailable) || opens != 1 {
		t.Fatal(opens, err)
	}
	read(all[1])
	inTime(t, "the end", func() {
		if err := errors.Join(g.Close(), g.Close()); err != nil {
			t.Error(err)
		}
	})
	inTime(t, "a read after the end", func() {
		for _, read := range []func(context.Context, fsapi.UUID) error{
			func(ctx context.Context, id fsapi.UUID) error { _, err := g.GetGrant(ctx, id); return err },
			func(ctx context.Context, id fsapi.UUID) error { _, err := g.GetReservation(ctx, id); return err },
		} {
			if err := read(t.Context(), uuidN(3)); !errors.Is(err, coord.ErrUnavailable) {
				t.Error(err)
			}
		}
	})
	for _, c := range all {
		if c.closed.Load() {
			t.Fatal("closed under a read")
		}
		close(c.leave)
		if err := <-hung; !errors.Is(err, coord.ErrUnavailable) {
			t.Fatal(err)
		}
		if !c.closed.Load() {
			t.Fatal("the last read left it open")
		}
	}
	if opens != 1 {
		t.Fatalf("%d openings", opens)
	}
}
