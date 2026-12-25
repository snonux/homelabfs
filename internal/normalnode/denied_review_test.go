package normalnode

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admission"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
	"git.buetow.org/homelabfs/internal/transport"
)

// Independent review of hb5-denials. See REVIEW-hb5-denials.md.

// reviewSaid is what A told both origins about their operations: a final no, and a grant.
func (c *clientWorld) reviewSaid() (denied map[fsapi.UUID]record.RequestReply, granted map[fsapi.UUID]bool) {
	c.t.Helper()
	denied, granted = map[fsapi.UUID]record.RequestReply{}, map[fsapi.UUID]bool{}
	for _, node := range []int{roleB, roleC} {
		for _, f := range c.r9Sent(roleA, node) {
			if m, err := record.DecodeControl(f.Body); err == nil {
				if r, ok := m.Payload.(record.RequestReply); ok && r.State != 1 && r.State != 3 {
					denied[r.Operation] = r
				}
			} else if isGrant(f) {
				r, err := record.DecodeNormal(f.Body)
				if err != nil {
					c.t.Fatal(err)
				}
				granted[r.Payload.(record.NormalGrant).Operation] = true
			}
		}
	}
	return denied, granted
}

// reviewNever wants that A holds nothing at all of what it denied: no grant sent, no frame or
// other trace on its disk, which is all that it has after a restart, and nothing in memory.
func (c *clientWorld) reviewNever(what string) (denied int) {
	c.t.Helper()
	no, granted := c.reviewSaid()
	files := diskFiles(c.t, c.disks[roleA])
	for id, r := range no {
		if granted[id] {
			c.t.Errorf("%s: %+v, and a grant", what, r)
		}
		for name, data := range files {
			if strings.Contains(data, string(id[:])) {
				c.t.Errorf("%s: %+v, and it is in %s", what, r, name)
			}
		}
		c.machine(func(cl *closure) {
			if cl.machine.InUse(id) || errors.Is(cl.view.AskLedger(id), fsapi.Stale) {
				c.t.Errorf("%s: %+v, and A knows it", what, r)
			}
		})
	}
	// The look at the disk is worth something only if it finds what was granted.
	for id := range granted {
		found := false
		for _, data := range files {
			found = found || strings.Contains(data, string(id[:]))
		}
		if !found {
			c.t.Fatalf("%s: a granted operation is not on A's disk", what)
		}
	}
	return len(no)
}

// B and C write while A's admission fills up and empties at random and C's session is lost at
// random messages. Every client is told the truth, what A denied left no trace anywhere, and in
// the end A's budget holds what it held before and both origins have nothing in doubt. With
// mute no BUSY leaves A: it ends the session instead, which is what an A before this slice does.
func reviewFullAtRandom(t *testing.T, seed uint64, mute bool, tally *[4]atomic.Int64) {
	c := newLedgerWorld(t, 131000+seed, 200)
	rng := rand.New(rand.NewPCG(seed, 131))
	budget := c.closureOfA().budget
	before := budget.Usage()
	var mu sync.Mutex
	dead, left := map[fsapi.UUID]bool{}, map[fsapi.UUID]int{c.ac: 20 + rng.IntN(60)}
	hit := make(chan fsapi.UUID, 100)
	if mute {
		c.net.refuse.set(func(f transport.Frame) error {
			if m, err := record.DecodeControl(f.Body); err == nil {
				if r, ok := m.Payload.(record.RequestReply); ok && r.State == replyBusy {
					return errors.New("no BUSY")
				}
			}
			return nil
		})
	}
	c.net.lose.set(func(f transport.Frame) bool {
		mu.Lock()
		defer mu.Unlock()
		if n, limited := left[f.Session]; limited && !dead[f.Session] {
			if left[f.Session] = n - 1; n == 0 {
				dead[f.Session] = true
				hit <- f.Session
			}
		}
		return dead[f.Session]
	})
	var told []r9Told
	var writers sync.WaitGroup
	for _, node := range []int{roleB, roleC} {
		writers.Go(func() {
			for n := range 20 { // the image of this world has room for 43 files
				a, err := c.r9Create(node, fmt.Sprintf("%d-%d", node, n))
				if err != nil {
					t.Errorf("a call never ended: %v", err)
					return
				}
				mu.Lock()
				told = append(told, a)
				mu.Unlock()
				switch a.code {
				case fsapi.Busy:
					tally[0].Add(1)
				case fsapi.Unavailable:
					time.Sleep(testHolderWait / 6)
				}
			}
		})
	}
	written := make(chan struct{})
	go func() { writers.Wait(); close(written) }()
	free := func() {}
	losses := 0
	reopen := func() { // the sessions that A ended by itself
		for _, node := range []int{roleB, roleC} {
			id := c.sessionOf(node)
			mu.Lock()
			lost := dead[id]
			mu.Unlock()
			if lost || c.nodes[roleA].r.SessionReady(id) {
				continue
			}
			if !mute {
				t.Errorf("A ended a session: %v", c.net.carriers[roleA].LastError())
			}
			c.away(node, id)
			c.net.settle()
			if id = c.net.open(roleA, node); node == roleC {
				c.ac = id
			}
			tally[3].Add(1)
		}
	}
	for running, full := true, false; running; {
		select {
		case id := <-hit:
			c.away(roleC, id)
			c.net.settle()
			if losses++; losses < 5 {
				mu.Lock()
				left[c.nextSession()] = 10 + rng.IntN(80)
				mu.Unlock()
			}
			c.ac = c.net.open(roleA, roleC)
		case <-written:
			running = false
		case <-time.After(time.Duration(rng.IntN(1500)) * time.Microsecond):
			free()
			if free = func() {}; !full {
				free = c.fill()
			}
			full = !full
			reopen()
		}
	}
	free()
	reopen()
	mu.Lock()
	clear(left)
	lost := dead[c.ac]
	mu.Unlock()
	if lost {
		c.away(roleC, c.ac)
		c.net.settle()
		c.ac = c.net.open(roleA, roleC)
	}
	c.until("A has nothing open", c.quiescent)
	c.writes(roleC, "last of C")
	c.writes(roleB, "last of B")
	c.net.settle()
	doubt, applied := c.r9True(fmt.Sprint("seed ", seed), told)
	tally[1].Add(int64(doubt))
	tally[2].Add(int64(applied))
	tally[3].Add(int64(losses))
	c.reviewNever(fmt.Sprint("seed ", seed))
	if after := budget.Usage(); after.Queued != before.Queued || after.Running != before.Running || after.Pools[admission.Live] != before.Pools[admission.Live] {
		t.Errorf("A's budget held %+v, and now %+v", before, after)
	}
	o, ids := c.ofC()
	for _, id := range ids {
		if st, known := o.Status(id); known && !st.Withdrawn {
			t.Errorf("C's origin still has %+v", st)
		}
	}
}

func TestReviewFullAtRandom(t *testing.T) {
	const seeds = 12
	for _, mute := range []bool{false, true} {
		var tally [4]atomic.Int64
		t.Run(fmt.Sprint("mute ", mute), func(t *testing.T) {
			for seed := range uint64(seeds) {
				t.Run(fmt.Sprint(seed), func(t *testing.T) {
					t.Parallel()
					reviewFullAtRandom(t, seed, mute, &tally)
				})
			}
		})
		t.Logf("mute %v: %d busy, %d in doubt of which %d applied, %d sessions ended", mute, tally[0].Load(), tally[1].Load(), tally[2].Load(), tally[3].Load())
		if (tally[0].Load() < seeds) != mute || tally[3].Load() < seeds {
			t.Error("the runs did not reach what they are for")
		}
	}
}

// A cannot send its BUSY. The session ends, as with an A that knows no BUSY here: the client is
// in doubt, its origin gets the room back on the next session, and A kept nothing of the request.
func TestReviewBusyCannotBeSent(t *testing.T) {
	c := newClientWorld(t, 13201, time.Second)
	free := c.fill()
	used := c.closureOfA().budget.Usage()
	c.net.refuse.set(func(f transport.Frame) error {
		if m, err := record.DecodeControl(f.Body); err == nil {
			if _, ok := m.Payload.(record.RequestReply); ok {
				return errors.New("the connection is gone")
			}
		}
		return nil
	})
	r, err := c.create(roleC, "one")
	if err != nil {
		t.Fatal(err)
	}
	c.until("A ends the session", func() bool { return !c.nodes[roleA].r.SessionReady(c.ac) })
	c.nodes[roleC].r.CloseSession(c.ac) // what the end of the connection does there
	if code := c.code(r); code != fsapi.IO {
		t.Errorf("%v, want in doubt", code)
	}
	if now := c.closureOfA().budget.Usage(); now.Used != used.Used || now.Queued != used.Queued {
		t.Errorf("A's budget: %+v, before %+v", now, used)
	}
	free()
	c.net.settle()
	c.net.refuse.set(nil)
	c.ac = c.net.open(roleA, roleC)
	if code := c.creates(roleC, "one"); code != fsapi.OK {
		t.Errorf("the client's second try: %v", code)
	}
	if names := c.slots(); len(names) != 1 {
		t.Errorf("slots %q", names)
	}
	if o, ids := c.ofC(); len(ids) != 2 {
		t.Errorf("%d REQUESTs", len(ids))
	} else if st, known := o.Status(ids[0]); known && !st.Withdrawn {
		t.Errorf("still in doubt: %+v", st)
	}
}

// The other node holds the slot, C is refused behind it, and the slot goes on: a BUSY takes
// nothing from the operation that is under way, and C's next request gets the slot after it.
func TestReviewBusyBesideAnOpenSlot(t *testing.T) {
	c := newClientWorld(t, 13202, time.Second)
	first, resume := c.pausedWrite(roleB)
	free := c.fill()
	for n := range 5 {
		if code := c.creates(roleC, fmt.Sprint(n)); code != fsapi.Busy {
			t.Errorf("%d: %v, want busy", n, code)
		}
	}
	if n := c.reviewNever("behind B"); n != 5 {
		t.Errorf("%d denied", n)
	}
	free()
	next := c.queue(roleC, "of C")
	resume()
	if code := c.code(first); code != fsapi.OK {
		t.Errorf("B: %v", code)
	}
	if code := c.code(next); code != fsapi.OK {
		t.Errorf("C: %v", code)
	}
	if names := c.slots(); strings.Join(names, " ") != "first of C" {
		t.Errorf("slots %q", names)
	}
}

// An A that breaks the rule: it denies an operation whose grant is on its way. The client's
// "busy" stays true, as the write never happens. But A's slot has nobody left who ends it: the
// origin refuses the grant, on this session and by silence on the next, and both nodes' writes
// are refused from then on. So no A may ever deny after it granted (REVIEW-hb5-denials.md, 5).
func TestReviewDenialAfterAGrantBlocksTheClosure(t *testing.T) {
	c := newHolderWorld(t, 13203)
	first, resume := c.pausedWrite(roleC)
	id := c.lastRequest(roleC).Operation
	if err := c.net.send(roleA, roleC, record.RequestReply{Operation: id, State: replyBusy}); err != nil {
		t.Fatal(err)
	}
	if code := c.code(first); code != fsapi.Busy {
		t.Fatalf("%v, want busy", code)
	}
	resume()
	c.until("C ends the session", func() bool { return !c.nodes[roleC].r.SessionReady(c.ac) })
	c.away(roleC, c.ac)
	c.net.settle()
	c.ac = c.net.open(roleA, roleC)
	time.Sleep(2 * testHolderWait)
	c.looks(time.Now(), testHolderWait)
	c.looks(time.Now().Add(time.Minute), testHolderWait)
	for _, node := range []int{roleB, roleC} {
		if code := c.creates(node, "later"); code != fsapi.Unavailable {
			t.Errorf("node %d: %v, want unavailable behind the slot", node, code)
		}
	}
	c.machine(func(cl *closure) {
		if h, open := cl.machine.Holder(); !open || h.Slot.Serial != 1 {
			t.Errorf("A's slot: %+v, open %v", h, open)
		}
		for _, claim := range cl.view.Claims() {
			if claim.Evidence != nil {
				t.Errorf("a slot is resolved: %+v", claim.Stage.Slot)
			}
		}
	})
	if o, _ := c.ofC(); len(o.Unresolved()) != 0 {
		t.Error("C's origin staged the grant")
	}
}

// A REQUEST whose write is done comes once more while A is full. "Busy" would tell its caller to
// do it again; A says Stale. Under a hold of the snapshot gate it still says BUSY, as before this
// slice (finding 2 of the review): no origin sends a REQUEST twice, so nobody hears it.
func TestReviewRepeatOfADoneWrite(t *testing.T) {
	c := newLedgerWorld(t, 13204, 200)
	c.writes(roleC, "done")
	c.net.settle()
	var again record.NormalControl
	for _, f := range c.r9Sent(roleC, roleA) {
		if m, err := record.DecodeControl(f.Body); err == nil {
			if _, ok := m.Payload.(record.Request); ok {
				again = m
			}
		}
	}
	a := c.nodes[roleA].r
	p, err := c.clients[roleA].plan(t.Context(), again)
	if err != nil {
		t.Fatal(err)
	}
	ask := func() fsapi.Errno {
		t.Helper()
		e, err := a.Request(t.Context(), again, p)
		if err != nil || e.Kind != sequencer.Denied {
			t.Fatalf("%+v, %v", e, err)
		}
		return e.Code
	}
	free := c.fill()
	if code := ask(); code != fsapi.Stale {
		t.Errorf("with a full budget: %v, want stale", code)
	}
	free()
	if code := ask(); code != fsapi.Stale {
		t.Errorf("with room: %v, want stale", code)
	}
	a.attachSnapshotGate(nil, nil) // its install hold is on
	t.Logf("under a hold: %v", ask())
	if names := c.slots(); len(names) != 1 {
		t.Errorf("slots %q", names)
	}
}
