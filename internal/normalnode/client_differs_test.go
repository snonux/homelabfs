package normalnode

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
)

// Task tg5, slice 1: A plans something else than what O asked for. A denies it
// before the grant. A grant would be refused by O, and nothing could close its slot.

// resolves lets A plan the UNLINK that this path does not send yet: A resolves
// the name, and what it finds may not be the object that the request names.
func (c *clientWorld) resolves() {
	served := c.net.carriers[roleA].planner
	c.net.carriers[roleA].planner = func(ctx context.Context, m record.NormalControl) (Planning, error) {
		q, ok := m.Payload.(record.Request)
		if !ok || q.Document.Internal == nil {
			return served(ctx, m)
		}
		u, ok := q.Document.Internal.Intent.Arguments.(record.Unlink)
		if !ok {
			return served(ctx, m)
		}
		return Planning{Command: fsapi.Command{Operation: fsapi.Unlink, Mount: c.authority.Volumes[0].Volume, Parent: u.Parent, Name: u.Name}, Cred: fsapi.Cred{UID: q.Credentials.UID, GID: q.Credentials.GID}}, nil
	}
}

// unlinks is a REQUEST of node i that name of the root, which it saw to be
// object, be removed.
func (c *clientWorld) unlinks(i int, name string, object fsapi.ObjectID) record.Request {
	c.t.Helper()
	k := c.clients[i]
	stream := originStream(c.authority, c.nodes[i].launch.Node, k.repl.roles.cfg.Journal)
	call := clientCall{fsapi.NewRequest(fsapi.Cred{}), fsapi.Command{Operation: fsapi.Create, Mount: stream.Volume, Parent: c.rootOf(i), Name: name, Flags: clientFlags}}
	q, _, err := k.claim(call, stream)
	if err != nil {
		c.t.Fatal(err)
	}
	q.Document.Internal.Intent = record.Intent{Kind: 5, Arguments: record.Unlink{Parent: c.rootOf(i), Name: name, Removed: object}}
	return q
}

// asks sends q from node i as Client.mutate does, under q's own IDs.
func (c *clientWorld) asks(i int, q record.Request, object fsapi.ObjectID) fsapi.Errno {
	c.t.Helper()
	k := c.clients[i]
	header, o, err := k.session(c.authority)
	if err != nil {
		c.t.Fatal(err)
	}
	c.net.mu.Lock()
	delete(c.net.requested, q.Operation) // the net drops an ID that it has seen (memNet.drop)
	c.net.mu.Unlock()
	ctx, wait := k.replies.add(k.ctx, q.Operation, header)
	ctx, cancel := context.WithTimeout(ctx, gcWait)
	defer cancel()
	if _, err = o.Submit(sending(ctx), q); err == nil {
		_, _ = o.Wait(ctx, q.Operation)
	}
	reply := k.replies.take(q.Operation, wait)
	return k.settle(fsapi.Command{Operation: fsapi.Unlink}, object, q.Operation, o, reply, err).Code
}

// frames is how many frames node i has in its own stream on its disk.
func (c *clientWorld) frames(i int) int {
	c.t.Helper()
	stream := originStream(c.authority, c.nodes[i].launch.Node, c.clients[i].repl.roles.cfg.Journal)
	local, err := segment.ReadOriginLocal(c.t.Context(), c.disks[i], stream, segment.OriginLimits{})
	if err != nil || local.Torn != nil {
		c.t.Fatalf("node %d: torn %v, %v", i, local.Torn, err)
	}
	return len(local.Frames)
}

func (c *clientWorld) looksUp(i int, name string) (fsapi.ObjectID, fsapi.Errno) {
	c.t.Helper()
	r := c.done(i, fsapi.Command{Operation: fsapi.Lookup, Parent: c.rootOf(i), Name: name, Unreferenced: true})
	if r.Attr == nil {
		return fsapi.ObjectID{}, r.Code
	}
	return r.Attr.Object, r.Code
}

// An UNLINK whose name has another object by now: Unavailable, and nothing is
// left of it anywhere. The same request again hears the same, one that names
// the right object is done. With the permanent ledger the denied ID is free;
// without it A has reserved the ID in RAM, as for every request that was refused
// after its plan, and the same ID is Stale: never done, and never done twice.
func TestPlanOfAnotherObjectIsDenied(t *testing.T) {
	for _, ledger := range []bool{true, false} {
		t.Run(fmt.Sprint(ledger), func(t *testing.T) {
			var c *clientWorld
			if ledger {
				c = newLedgerWorld(t, 9900, 64)
			} else {
				c = newHolderWorld(t, 9900)
			}
			c.resolves()
			a, b := c.file(roleC, "a"), c.file(roleC, "b")
			c.net.settle()
			slots, ofA, ofC := c.published(), c.frames(roleA), c.frames(roleC)
			q := c.unlinks(roleC, "a", b)
			if code := c.asks(roleC, q, b); code != fsapi.Unavailable {
				t.Fatalf("%v; C: %v", code, c.net.carriers[roleC].LastError())
			}
			nothing := func(what string) {
				t.Helper()
				c.net.settle()
				if !c.quiescent() || c.published() != slots || c.frames(roleA) != ofA || c.frames(roleC) != ofC {
					t.Fatalf("%s: A free %v, slot %d of %d, frames of A %d of %d, of C %d of %d", what, c.quiescent(), c.published(), slots, c.frames(roleA), ofA, c.frames(roleC), ofC)
				}
				if c.sessionOf(roleC) != c.ac || c.nodes[roleC].r.Ready() != nil {
					t.Fatalf("%s: the session is gone", what)
				}
				for name, object := range map[string]fsapi.ObjectID{"a": a, "b": b} {
					if found, code := c.looksUp(roleB, name); code != fsapi.OK || found != object {
						t.Fatalf("%s: %q is %v, %v", what, name, found, code)
					}
				}
				if o, _ := c.ofC(); o != nil {
					if _, known := o.Status(q.Operation); known {
						t.Fatalf("%s: C still knows the operation", what)
					}
				}
			}
			nothing("denied")
			again := fsapi.Stale
			if ledger {
				again = fsapi.Unavailable
				c.enters()
			}
			if code := c.asks(roleC, q, b); code != again {
				t.Fatalf("the same ID: %v", code)
			}
			nothing("the same ID")
			if code := c.asks(roleC, c.unlinks(roleC, "a", b), b); code != fsapi.Unavailable {
				t.Fatalf("a new ID: %v", code)
			}
			nothing("a new ID")
			// The names change back to what the request says: now it is done, once.
			if code := c.asks(roleB, c.unlinks(roleB, "a", a), a); code != fsapi.OK {
				t.Fatalf("the right object: %v; A: %v", code, c.net.carriers[roleA].LastError())
			}
			if _, code := c.looksUp(roleC, "a"); code != fsapi.NotFound {
				t.Fatalf("the removed name: %v", code)
			}
			c.writes(roleC, "c")
			c.writes(roleB, "d")
			if ledger {
				c.enters()
			}
		})
	}
}

// The session ends at every message of the denied request, and C comes back.
// What C hears is "not done", or in doubt if A's denial was lost; A has nothing
// open and no slot was used.
func TestPlanOfAnotherObjectSessionLost(t *testing.T) {
	run := func(seed uint64, k int64) (fsapi.Errno, int64) {
		c := newLedgerWorld(t, seed, 64)
		c.resolves()
		a, b := c.file(roleC, "a"), c.file(roleC, "b")
		c.net.settle()
		seen := c.cutAt(k)
		code := c.asks(roleC, c.unlinks(roleC, "a", b), b)
		c.net.settle()
		n := seen()
		c.net.lose = nil
		if k > 0 && n >= k {
			c.away(roleC, c.ac)
			c.net.settle()
			c.net.open(roleA, roleC)
		}
		c.until("A has nothing open", c.quiescent)
		if slot := c.published(); slot != 2 {
			t.Fatalf("cut %d: slot %d", k, slot)
		}
		c.enters()
		c.writes(roleB, "of B")
		c.writes(roleC, "of C")
		if found, code := c.looksUp(roleB, "a"); code != fsapi.OK || found != a {
			t.Fatalf("cut %d: a is %v, %v", k, found, code)
		}
		return code, n
	}
	code, total := run(9910, 0)
	if code != fsapi.Unavailable || total < 2 {
		t.Fatalf("without a cut: %v, %d messages", code, total)
	}
	for k := int64(1); k <= total; k++ {
		if code, _ := run(9910+uint64(k), k); code != fsapi.IO && code != fsapi.Unavailable {
			t.Fatalf("cut %d: %v", k, code)
		}
	}
}

// After a denial alone no disk has anything of it, so a node restarts as if nobody
// had asked: the new authority that a restarted A needs finds no earlier data. After
// a granted write it does.
func TestPlanOfAnotherObjectLeavesNoRestartState(t *testing.T) {
	c := newHolderWorld(t, 9950)
	served := c.net.carriers[roleA].planner
	c.net.carriers[roleA].planner = func(ctx context.Context, m record.NormalControl) (Planning, error) {
		p, err := served(ctx, m)
		if p.Command.Name == "other" {
			p.Command.Umask = 0o22 // the request says 0
		}
		return p, err
	}
	for _, i := range []int{roleB, roleC} {
		if r, err := c.create(i, "other"); err != nil || c.code(r) != fsapi.Unavailable {
			t.Fatalf("node %d: %v", i, err)
		}
	}
	c.net.settle()
	next := c.authority
	next.RecoveryGeneration = id(99)
	for i := range c.hosts {
		if err := CheckEarlierData(t.Context(), c.disks[i], next); err != nil || c.frames(i) != 0 {
			t.Fatalf("node %d: %d frames, %v", i, c.frames(i), err)
		}
	}
	c.writes(roleC, "file")
	c.net.settle()
	for _, i := range []int{roleA, roleC} {
		if err := CheckEarlierData(t.Context(), c.disks[i], next); !errors.Is(err, ErrEarlierData) {
			t.Fatalf("node %d after a write: %v", i, err)
		}
	}
}
