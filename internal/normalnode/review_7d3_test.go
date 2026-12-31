package normalnode

import (
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/origintxn/keepstore"
	"git.buetow.org/homelabfs/internal/vfs"
)

// The install of V1 fails behind its last look, so the start counts as used, and the machine of the new sequencer was never made. A repeat
// of V1 makes a start of its own from the disk: it finds no used one, and serves what was told.
func TestReview7d3V1BehindAnInstallThatFailed(t *testing.T) {
	x, n := behindI4of7d(t, 10010, vfs.Lose, 90, keepstore.Limits{})
	x.closesOld()
	m := n[0]
	room := m.repl.roles.cfg.room
	m.repl.roles.cfg.room = nil
	if _, err := m.v.ServeSuccessor(t.Context(), m.ask); !errors.Is(err, fsapi.Unsupported) {
		t.Fatal(err)
	}
	if b := m.repl.roles.begins; b == nil || b.hash != m.ask.Hash {
		t.Fatal("the install did not come behind its last look")
	}
	if m.repl.roles.succeeds(m.ask.Hash) != nil {
		t.Fatal("the used start stays")
	}
	m.repl.roles.cfg.room = room
	for i, m := range n {
		if s, err := m.v.ServeSuccessor(t.Context(), m.ask); err != nil || s.View != m.ask.View || s.Last != m.ask.Through {
			t.Fatalf("node %d: %+v, %v", i, s, err)
		}
		k := m.repl.roles.succeeds(m.ask.Hash)
		if !k.runs.used.Load() || k.first() != nil {
			t.Fatalf("node %d: the start can be taken again", i)
		}
		if err := x.answered(k.runs.start); err != nil {
			t.Fatalf("node %d: %v", i, err)
		}
	}
	x.opened7d(n)
	if !x.work(3) {
		t.Fatal("dark")
	}
	x.after(3)
}

// The clock of the daemon tries the store of takeovers, and a status asks for the authority and for the plan's base, while V1 enters. For -race
// above all; the try by the clock never fails here, also not where V1 keeps the same evidence at the same time.
func TestReview7d3TheClockBesideV1(t *testing.T) {
	x, n := behindI4of7d(t, 10010, vfs.Lose, 90, keepstore.Limits{})
	x.closesOld()
	for i, m := range n {
		stop, done := make(chan struct{}), make(chan error)
		go func() {
			var errs error
			for {
				select {
				case <-stop:
					done <- errs
					return
				default:
					errs = errors.Join(errs, m.TakeLateBase())
					a, hash, _ := m.triedAuthority()
					m.repl.roles.hasBaseOf(a, hash)
					m.repl.roles.succeeds(hash).first()
				}
			}
		}()
		_, err := m.v.ServeSuccessor(t.Context(), m.ask)
		close(stop)
		if clock := <-done; err != nil || clock != nil {
			t.Fatalf("node %d: %v, %v", i, err, clock)
		}
		if err := m.TakeLateBase(); err != nil || !m.repl.roles.hasBaseOf(m.ask.Authority, m.ask.Hash) {
			t.Fatalf("node %d: %v", i, err)
		}
		if a, hash, ok := m.triedAuthority(); !ok || hash != m.ask.Hash || a.Sequencer != m.ask.Authority.Sequencer {
			t.Fatalf("node %d is about %x", i, hash[:4])
		}
	}
}
