package normalnode

import (
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/fence"
	"git.buetow.org/homelabfs/internal/replication/origin"
	"git.buetow.org/homelabfs/internal/transport"
)

// Review of T6 slice 6e (1ab9f6a7).

// B is an origin and A's partner. The right of its origin is stopped at every message of a CREATE
// of B in turn: the call ends with OK or in doubt, reads of B and C go on, and the node stops at once.
func TestReviewT66eAStopOfTheOriginOfB(t *testing.T) {
	doubt := 0
	for k := int64(1); ; k++ {
		c := newClientWorldLimited(t, 1700+uint64(k), ClientOptions{ReadTimeout: time.Second}, simLimits, withRights)
		c.writes(roleC, "first") // without a published cut A answers no read
		c.net.settle()
		right := c.choiceOf(roleB)
		var seen atomic.Int64
		c.net.lose.set(func(transport.Frame) bool {
			if seen.Add(1) == k {
				right.Stop()
			}
			return false
		})
		r, err := c.create(roleB, "file")
		if err != nil {
			t.Fatalf("stop %d: %v", k, err)
		}
		code := c.code(r)
		c.net.settle()
		if seen.Load() < k {
			if code != fsapi.OK || doubt < 8 {
				t.Fatalf("%v without a stop, %d in doubt before", code, doubt)
			}
			return
		}
		switch {
		case code == fsapi.IO:
			doubt++
		case code != fsapi.OK || c.published() != 2:
			t.Fatalf("stop %d: %v, published %d", k, code, c.published())
		}
		if err := right.Drain(t.Context()); err != nil {
			t.Fatal(err)
		}
		// The refused message ended the session of B; the next one is READY for reads.
		c.away(roleB, c.net.b.sessions[[2]int{roleA, roleB}])
		c.net.open(roleA, roleB)
		if code := c.creates(roleB, "next"); code != fsapi.Unavailable {
			t.Fatalf("stop %d: a write after it: %v", k, code)
		}
		for _, i := range []int{roleB, roleC} {
			if _, code := c.looksUp(i, "file"); code != fsapi.OK && code != fsapi.NotFound || code == fsapi.OK && c.published() != 2 {
				t.Fatalf("stop %d: a read of %d: %v", k, i, code)
			}
		}
		start := time.Now()
		c.clients[roleB].drain()
		// One that waits, waits for clientDrainWait.
		if d := time.Since(start); d >= clientDrainWait {
			t.Fatalf("stop %d: the node stops only after %v", k, d)
		}
	}
}

// The new state of finding 44 cannot write through the roles of a node: the origin of C is
// stopped, then released, and whoever still has it (Client.drain does over an install) asks for a
// DECLINE. The fence of its journal refuses that. A's own stream has no such fence, but A takes no
// client calls yet.
func TestReviewT66eAReleasedOriginWritesNothing(t *testing.T) {
	for _, stop := range []bool{false, true} {
		c := newClientWorldLimited(t, 1790, ClientOptions{ReadTimeout: time.Second}, simLimits, withRights)
		c.net.lose.set(func(f transport.Frame) bool { // A's acceptance never arrives, so the write stays staged
			ref, err := record.NormalReference(f.Body)
			return err == nil && ref.Kind == record.NormalAcceptanceKind
		})
		r, err := c.create(roleC, "file")
		if err != nil {
			t.Fatal(err)
		}
		node := c.nodes[roleC].r
		old, err := node.Origin()
		if err != nil {
			t.Fatal(err)
		}
		c.until("the write is staged", func() bool { return len(old.Unresolved()) == 1 })
		c.net.settle()
		if stop {
			c.choiceOf(roleC).Stop()
			if code := c.code(r); code != fsapi.IO { // and the origin has heard of the stop
				t.Fatal(code)
			}
		}
		node.roles.reset(node.hash)
		before := c.frames(roleC)
		if _, err := old.Drain(t.Context()); !errors.Is(err, origin.ErrBlocked) {
			t.Fatal(err)
		}
		if wrote := c.frames(roleC) - before; wrote != 0 {
			t.Fatalf("stopped %v: a released origin wrote %d frames", stop, wrote)
		}
	}
}

// Rights that cannot be made leave no authority behind, and the next install makes them.
func TestReviewT66eAnInstallWithoutRights(t *testing.T) {
	fails := true
	c := newClientWorldLimited(t, 1791, ClientOptions{ReadTimeout: time.Second}, simLimits, withRights)
	node := c.nodes[roleC].r
	makes := node.roles.cfg.rights
	node.roles.rights = nil
	node.roles.cfg.rights = func(a record.NormalAuthority, h record.Hash) ([]*fence.Participant, error) {
		if fails {
			return nil, errors.New("no rights")
		}
		return makes(a, h)
	}
	if err := node.Install(c.authority); err == nil || node.Installed() || len(node.roles.rights) != 0 {
		t.Fatalf("installed without rights: %v", err)
	}
	if _, err := node.Origin(); err == nil {
		t.Fatal("an origin is left")
	}
	fails = false
	if err := node.Install(c.authority); err != nil || !node.Installed() {
		t.Fatal(err)
	}
	c.away(roleC, c.ac)
	c.ac = c.net.open(roleA, roleC)
	c.writes(roleC, "file")
}

// Finding 46, shown while it is open: a mutation by name can end without the origin. A's answer to
// the read before it is told as the result of the write, also after the stop.
func TestReviewT66eShowsAResultFromAReadAfterTheStop(t *testing.T) {
	c := newClientWorldLimited(t, 1792, ClientOptions{ReadTimeout: time.Second}, simLimits, withRights)
	c.writes(roleC, "first")
	c.choiceOf(roleC).Stop()
	unlink := func(name string) fsapi.Errno {
		return c.callsAs(roleC, fsapi.Cred{}, fsapi.Command{Operation: fsapi.Unlink, Parent: c.rootOf(roleC), Name: name}).Code
	}
	if code := unlink("first"); code != fsapi.Unavailable {
		t.Fatalf("a write after the stop: %v", code)
	}
	if code := unlink("missing"); code != fsapi.NotFound {
		t.Fatalf("finding 46 is closed: %v; turn this test round", code)
	}
}
