package normalnode

import (
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/transport"
)

func reviewRootSync(c *clientWorld, i int) *fsapi.Request {
	c.t.Helper()
	r, err := c.dispatch(i, fsapi.Command{Operation: fsapi.Sync, Object: c.rootOf(i), Durability: fsapi.DirectoryDurability})
	if err != nil {
		c.t.Fatal(err)
	}
	return r
}

// A held grant on B leaves room for C's Sync to enter A's queue but
// prevents a cut. Withdrawing C at this point must leave B free to proceed.
func TestReviewClientSyncQueuedOriginLeaves(t *testing.T) {
	c := newClientWorldWith(t, 4231, ClientOptions{Barriers: true, HolderWait: time.Hour})
	first, resume := c.pausedWrite(roleB)
	q := reviewRootSync(c, roleC)
	c.until("C queued behind B", func() (ok bool) {
		c.machine(func(cl *closure) {
			ok = cl.syncRoute.request.Operation.Valid() && !cl.syncRoute.issued
		})
		return ok
	})
	c.away(roleC, c.ac)
	if code := c.code(q); code == fsapi.OK {
		t.Fatal("disconnected while queued but Sync succeeded")
	}
	resume()
	c.goesOn(first)
	if c.frames(roleC) != 0 {
		t.Fatal("C wrote a barrier without receiving a cut")
	}
}

// A local Sync submitted between two writes must record exactly the first
// publication, even though its grant has yet to reach the origin.
func TestReviewClientSyncBetweenWrites(t *testing.T) {
	c := newClientWorldWith(t, 4232, ClientOptions{Barriers: true, HolderWait: time.Hour})
	first, resume := c.pausedWrite(roleB)
	q := reviewRootSync(c, roleB)
	last, err := c.create(roleB, "last")
	if err != nil {
		t.Fatal(err)
	}
	resume()
	for i, r := range []*fsapi.Request{first, q, last} {
		if code := c.code(r); code != fsapi.OK {
			t.Fatalf("call %d: %v, A: %v", i, code, c.net.carriers[roleA].LastError())
		}
	}
	stream := originStream(c.authority, c.nodes[roleB].launch.Node, c.clients[roleB].repl.roles.cfg.Journal)
	local, err := segment.ReadOriginLocal(t.Context(), c.disks[roleB], stream, segment.OriginLimits{})
	if err != nil || local.Torn != nil {
		t.Fatalf("B journal: %v, torn %v", err, local.Torn)
	}
	for i, raw := range local.Frames {
		f, err := record.DecodeNormal(raw)
		if err != nil {
			t.Fatal(err)
		}
		if b, ok := f.Payload.(record.NormalBarrier); ok {
			if len(b.Cuts) != 1 || b.Cuts[0].Selected.Slot.Serial != 1 || len(b.Sources) != 1 ||
				b.Sources[0].Stream != stream || b.Sources[0].Through != uint64(i) || c.published() != 2 {
				t.Fatal("barrier does not cover exactly B's first publication")
			}
			return
		}
	}
	t.Fatal("no barrier on B")
}

// When DURABLE arrives first it cannot alone release A or complete Sync.
func TestReviewClientSyncDataLast(t *testing.T) {
	c := newClientWorldWith(t, 4233, ClientOptions{Barriers: true, HolderWait: time.Hour})
	c.writes(roleC, "self")
	held := make(chan transport.Frame, 1)
	c.net.lose.set(func(f transport.Frame) bool {
		ref, err := record.NormalReference(f.Body)
		if err != nil || ref.Kind != record.NormalBarrierKind {
			return false
		}
		held <- f
		return true
	})
	q := reviewRootSync(c, roleC)
	c.until("DURABLE before DATA", func() (ok bool) {
		c.machine(func(cl *closure) { ok = cl.syncRoute.durable != nil && cl.syncRoute.frame == nil })
		return ok
	})
	if code := c.code(reviewRootSync(c, roleB)); code != fsapi.Busy || completed(q) {
		t.Fatalf("concurrent Sync: %v, first completed: %t", code, completed(q))
	}
	f := <-held
	wire, err := transport.EncodeNormalFrame(f, transport.MaxMessage, runtimeCapability)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.net.carriers[roleA].Deliver(f.Class, wire); err != nil {
		t.Fatal(err)
	}
	if code := c.code(q); code != fsapi.OK {
		t.Fatalf("delayed DATA: %v", code)
	}
	c.writes(roleB, "next")
}

func TestReviewClientSyncStoppedBeforeDone(t *testing.T) {
	c := newClientWorldWith(t, 4234, ClientOptions{Barriers: true})
	c.writes(roleC, "self")
	var sent atomic.Bool
	c.net.lose.set(func(f transport.Frame) bool {
		m, _ := record.DecodeControl(f.Body)
		if d, ok := m.Payload.(record.BarrierDone); ok && d.Barrier != nil {
			sent.Store(true)
			return true
		}
		return false
	})
	q := reviewRootSync(c, roleC)
	c.until("A sent DONE", sent.Load)
	o, err := c.nodes[roleC].r.Origin()
	if err != nil {
		t.Fatal(err)
	}
	o.Stop(errors.New("stopped before receipt of DONE"))
	if code := c.code(q); code == fsapi.OK {
		t.Fatal("Sync completed without observing DONE")
	}
	c.writes(roleB, "after")
}
