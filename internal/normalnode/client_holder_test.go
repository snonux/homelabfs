package normalnode

import (
	"errors"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
	"git.buetow.org/homelabfs/internal/transport"
)

// Task 9d5, slice 2a: C holds the slot and stops, goes away or is slow. What B
// sees of it, and what becomes of C's write.

// testHolderWait is slotHolderWait in these tests.
const testHolderWait = 60 * time.Millisecond

// clockAt is a clock that stands still.
func clockAt(now time.Time) func() time.Time { return func() time.Time { return now } }

func newHolderWorld(t *testing.T, seed uint64) *clientWorld {
	return newClientWorldWith(t, seed, ClientOptions{ReadTimeout: time.Second, HolderWait: testHolderWait})
}

// until waits for something that comes by itself.
func (c *clientWorld) until(what string, ok func() bool) {
	c.t.Helper()
	for deadline := time.Now().Add(gcWait); !ok(); time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			c.t.Fatalf("never: %s; A: %v", what, c.net.carriers[roleA].LastError())
		}
	}
}

// away ends session at A and at node i.
func (c *clientWorld) away(i int, session fsapi.UUID) {
	c.nodes[i].r.CloseSession(session)
	c.nodes[roleA].r.CloseSession(session)
}

func (c *clientWorld) quiescent() (yes bool) {
	c.machine(func(cl *closure) { yes = cl.machine.Quiescent() })
	return yes
}

// writes lets node i create name and wants success.
func (c *clientWorld) writes(i int, name string) {
	c.t.Helper()
	r, err := c.create(i, name)
	if err != nil {
		c.t.Fatalf("%q is not admitted: %v", name, err)
	}
	if code := c.code(r); code != fsapi.OK {
		c.t.Fatalf("%q: %v; A: %v", name, code, c.net.carriers[roleA].LastError())
	}
}

// slots are the names that A's ledger has created, by slot; "" is a slot without
// effect. Every slot must be resolved and no serial may be missing.
func (c *clientWorld) slots() (names []string) {
	c.t.Helper()
	a := c.nodes[roleA].r
	cl, err := a.roles.closureFor(a.hash)
	if err != nil {
		c.t.Fatal(err)
	}
	claims := cl.view.Claims()
	slices.SortFunc(claims, func(x, y logicalview.Claim) int { return int(x.Stage.Slot.Serial) - int(y.Stage.Slot.Serial) })
	for i, claim := range claims {
		if claim.Evidence == nil || claim.Stage.Slot.Serial != uint64(i+1) {
			c.t.Fatalf("slot %d at position %d, resolved %v", claim.Stage.Slot.Serial, i+1, claim.Evidence != nil)
		}
		name := ""
		if !claim.Evidence.NoEffect {
			name = claim.Stage.Operations[0].Entries[0].After.Name
		}
		names = append(names, name)
	}
	return names
}

// lost loses the k-th envelope of session and all later ones. The channel is
// closed at the k-th.
func (c *clientWorld) lost(session fsapi.UUID, k int64) <-chan struct{} {
	var count atomic.Int64
	at := make(chan struct{})
	c.net.lose.set(func(f transport.Frame) bool {
		if f.Session != session {
			return false
		}
		n := count.Add(1)
		if n == k {
			close(at)
		}
		return n >= k
	})
	return at
}

// messages counts the envelopes between A and C for one CREATE of C's.
func messages(t *testing.T, seed uint64) int64 {
	c := newHolderWorld(t, seed)
	seen := c.cutAt(0)
	c.writes(roleC, "file")
	c.net.settle()
	return seen()
}

// Holder's session lost and back, at every message of its write in turn. The
// slot always ends: B and C go on, C's write is in the ledger once or not at
// all, and it is there if C was told so.
func TestHolderReturnsAtEveryMessage(t *testing.T) {
	total := messages(t, 1100)
	var kept, without int
	for k := int64(1); k <= total; k++ {
		c := newHolderWorld(t, 1100+uint64(k))
		at := c.lost(c.ac, k)
		r, err := c.create(roleC, "file")
		if err != nil {
			t.Fatal(err)
		}
		<-at
		c.away(roleC, c.ac)
		code := c.code(r)
		c.net.settle()
		c.net.open(roleA, roleC)
		c.until("A has nothing open", c.quiescent)
		c.writes(roleB, "of B")
		c.writes(roleC, "of C")
		c.net.settle()
		names := c.slots()
		n := len(slices.DeleteFunc(slices.Clone(names), func(s string) bool { return s != "file" }))
		switch {
		case n > 1, n == 0 && code == fsapi.OK, code != fsapi.OK && code != fsapi.IO:
			t.Fatalf("cut %d: %v, slots %q", k, code, names)
		case n == 1:
			kept++
		default:
			without++
		}
		if n := c.net.requestsSent(); n != 3 {
			t.Fatalf("cut %d: %d REQUESTs", k, n)
		}
	}
	if kept == 0 || without == 0 {
		t.Fatalf("%d messages: %d kept, %d without effect", total, kept, without)
	}
}

// Holder killed with a grant: only its slot stays. B's waiting write and every
// new one are refused as not done, B reads, and the node that says so names slot
// and holder. A holder that comes back ends it.
func TestKilledHolderRefusesTheOthersInTime(t *testing.T) {
	c := newHolderWorld(t, 1200)
	c.writes(roleB, "before")
	held, _ := c.pausedWrite(roleC)
	waiting := c.queue(roleB, "waiting")
	c.away(roleC, c.ac)
	if code := c.code(held); code != fsapi.IO {
		t.Fatalf("the holder's call: %v", code)
	}
	if code := c.code(waiting); code != fsapi.Unavailable {
		t.Fatalf("the waiting write: %v", code)
	}
	a := c.nodes[roleA].r
	err := a.SlotWait()
	if err == nil || !strings.HasPrefix(err.Error(), "WAITING(slot-holder): ") || c.nodes[roleB].r.SlotWait() != nil {
		t.Fatalf("status %v", err)
	}
	if again := a.SlotWait(); again.Error() != err.Error() {
		t.Fatal("the status text changes, so each look would be logged")
	}
	for range 3 {
		r, err := c.create(roleB, "refused")
		if err != nil || c.code(r) != fsapi.Unavailable {
			t.Fatalf("a new write: %v", err)
		}
	}
	root, err := c.clients[roleB].Root()
	if err != nil {
		t.Fatal(err)
	}
	if r, err := c.dispatch(roleB, fsapi.Command{Operation: fsapi.Getattr, Object: root}); err != nil || c.code(r) != fsapi.OK {
		t.Fatalf("B's read: %v", err)
	}
	if c.quiescent() || c.published() != 1 {
		t.Fatal("the slot ended without its holder")
	}
	c.net.open(roleA, roleC)
	c.until("A has nothing open", c.quiescent)
	c.until("the status ends", func() bool { return a.SlotWait() == nil })
	c.writes(roleB, "after")
	c.writes(roleC, "of C")
	if names := c.slots(); !slices.Equal(names, []string{"before", "", "after", "of C"}) {
		t.Fatalf("slots %q", names)
	}
}

// Holder slow: the same bound for B, and the holder's write still succeeds.
func TestSlowHolderKeepsItsWrite(t *testing.T) {
	c := newHolderWorld(t, 1210)
	held, resume := c.pausedWrite(roleC)
	waiting := c.queue(roleB, "waiting")
	if code := c.code(waiting); code != fsapi.Unavailable {
		t.Fatalf("the waiting write: %v", code)
	}
	resume()
	if code := c.code(held); code != fsapi.OK {
		t.Fatalf("the slow write: %v", code)
	}
	c.until("the status ends", func() bool { return c.nodes[roleA].r.SlotWait() == nil })
	c.writes(roleB, "after")
	if names := c.slots(); !slices.Equal(names, []string{"first", "after"}) {
		t.Fatalf("slots %q", names)
	}
}

// Short slots in a row are no slow holder, however long they take together.
func TestManyShortSlotsAreNoSlowHolder(t *testing.T) {
	c := newClientWorldWith(t, 1220, ClientOptions{HolderWait: time.Hour}) // its own look comes too late to matter
	held, resume := c.pausedWrite(roleC)
	defer func() {
		resume()
		if code := c.code(held); code != fsapi.OK {
			t.Errorf("the slow write: %v", code)
		}
	}()
	a := c.nodes[roleA].r
	cl, err := a.roles.closureFor(a.hash)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().Add(time.Hour)
	c.machine(func(cl *closure) { cl.hold.serial = 99 }) // the slot before it
	for _, step := range []struct {
		after time.Duration
		late  bool
	}{{0, false}, {time.Hour - 1, false}, {time.Hour, true}} {
		if err := cl.checkHolder(clockAt(now.Add(step.after)), time.Hour); err != nil {
			t.Fatal(err)
		}
		if late := cl.hold.late.Load() != nil; late != step.late {
			t.Fatalf("after %v: late %v", step.after, late)
		}
	}
}

// The connection to the holder hangs in A's Send, which holds the stream lock.
// After the bound C's session ends and A goes on.
func TestHungSendToTheHolder(t *testing.T) {
	c := newHolderWorld(t, 1230)
	session := c.ac
	c.net.hang.set(func(f transport.Frame) bool { return f.Session == session && isGrant(f) })
	held, err := c.create(roleC, "held")
	if err != nil {
		t.Fatal(err)
	}
	c.until("A ends the session", func() bool { return !c.nodes[roleA].r.SessionReady(session) })
	c.nodes[roleC].r.CloseSession(session)
	if code := c.code(held); code != fsapi.IO {
		t.Fatalf("the holder's call: %v", code)
	}
	r, err := c.create(roleB, "waiting")
	if err != nil || c.code(r) != fsapi.Unavailable {
		t.Fatalf("B's write behind it: %v", err)
	}
	c.net.settle()
	c.net.open(roleA, roleC)
	c.until("A has nothing open", c.quiescent)
	c.until("the status ends", func() bool { return c.nodes[roleA].r.SlotWait() == nil })
	c.writes(roleB, "after")
	if names := c.slots(); !slices.Equal(names, []string{"", "after"}) {
		t.Fatalf("slots %q", names)
	}
}

// PUBLISHED that cannot be sent does not keep the slot: B goes on at once, and C
// gets it when it is back.
func TestLostPublishedFreesTheSlot(t *testing.T) {
	c := newHolderWorld(t, 1240)
	session := c.ac
	c.net.refuse.set(func(f transport.Frame) error {
		if f.Session == session && f.Source == c.nodes[roleA].launch.Node && isPublished(f) {
			return errors.New("the connection broke")
		}
		return nil
	})
	held, err := c.create(roleC, "held")
	if err != nil {
		t.Fatal(err)
	}
	c.until("the slot ends", func() bool { return c.published() == 1 && c.quiescent() })
	c.writes(roleB, "after")
	c.until("A ends the session", func() bool { return !c.nodes[roleA].r.SessionReady(session) })
	c.nodes[roleC].r.CloseSession(session)
	if code := c.code(held); code != fsapi.IO {
		t.Fatalf("the holder's call: %v", code)
	}
	c.net.settle()
	c.net.open(roleA, roleC)
	c.writes(roleC, "next")
	if names := c.slots(); !slices.Equal(names, []string{"held", "after", "next"}) {
		t.Fatalf("slots %q", names)
	}
	o, err := c.nodes[roleC].r.Origin()
	if err != nil {
		t.Fatal(err)
	}
	c.until("C has nothing in doubt", func() bool { n, err := o.Drain(t.Context()); return n == 0 && err == nil })
}

// Holder stopped cleanly, at every message of its write in turn. It leaves no
// open slot, and its client gets the truth: done, or not done.
func TestStoppedHolderAtEveryMessage(t *testing.T) {
	total := messages(t, 1300)
	var done, not int
	for k := int64(1); k <= total; k++ {
		c := newHolderWorld(t, 1300+uint64(k))
		session := c.ac
		var count atomic.Int64
		var stopped sync.WaitGroup
		stopped.Add(1)
		c.net.lose.set(func(f transport.Frame) bool {
			if f.Session == session && count.Add(1) == k {
				go func() { defer stopped.Done(); c.clients[roleC].drain(); c.away(roleC, session) }()
			}
			return false
		})
		r, err := c.create(roleC, "file")
		if err != nil {
			t.Fatal(err)
		}
		stopped.Wait()
		code := c.code(r)
		c.net.settle()
		if !c.quiescent() {
			t.Fatalf("message %d: a stopped node left its slot open", k)
		}
		c.writes(roleB, "of B")
		applied := slices.Contains(c.slots(), "file")
		switch {
		case code == fsapi.OK && applied:
			done++
		case code == fsapi.Unavailable && !applied:
			not++
		default:
			t.Fatalf("message %d: %v, slots %q", k, code, c.slots())
		}
	}
	if done == 0 || not == 0 {
		t.Fatalf("%d done, %d not done", done, not)
	}
}

// A node that stops waits for a bounded time only: not at all without its
// session, and a queued write ends as not done.
func TestDrainDoesNotWaitWithoutASession(t *testing.T) {
	c := newHolderWorld(t, 1400)
	held, _ := c.pausedWrite(roleC)
	second, err := c.create(roleC, "second")
	if err != nil {
		t.Fatal(err)
	}
	c.away(roleC, c.ac)
	start := time.Now()
	c.clients[roleC].drain()
	c.clients[roleA].drain() // A has no origin of its own
	// One that waits, waits for clientDrainWait.
	if d := time.Since(start); d >= clientDrainWait {
		t.Fatalf("waited %v", d)
	}
	if a, b := c.code(held), c.code(second); a != fsapi.IO || b != fsapi.Unavailable {
		t.Fatalf("the sent one %v, the waiting one %v", a, b)
	}
	if _, err := c.create(roleC, "third"); err == nil {
		t.Fatal("a stopping node admits a write")
	}
}

// B sends an operation again that was done, while C holds the slot. With the permanent
// ledger it hears Stale at once: it neither waits in the queue, where it would hear "later"
// once the slot is late, nor hears that when it comes after. The holder's own operation and a
// new one get the answers of before, and so does everything without the key.
func TestFinishedOperationBehindAHolder(t *testing.T) {
	for i, key := range []bool{true, false} {
		w := newHolderWorld(t, 9390)
		again := fsapi.Unavailable
		if key {
			w, again = newLedgerWorld(t, 9391+uint64(i), 100), fsapi.Stale
		}
		w.writes(roleB, "file")
		done := w.lastRequest(roleB)
		at := w.lost(w.ac, 4) // C's grant is out, and C goes away
		r, err := w.create(roleC, "holds")
		if err != nil {
			t.Fatal(err)
		}
		<-at
		w.away(roleC, w.ac)
		_ = w.code(r)
		w.net.settle()
		cl := w.closureOfA()
		if _, open := cl.machine.Holder(); !open {
			t.Fatal("no slot is open")
		}
		hears := func(what string, q sequencer.Request, code fsapi.Errno) {
			t.Helper()
			if e, err := w.nodes[roleA].r.enqueue(t.Context(), cl, q); err != nil || e.Kind != sequencer.Denied || e.Code != code {
				t.Errorf("key %v, %s: %+v, %v; want %v", key, what, e, err, code)
			}
		}
		q := sequencer.Request{Wire: done, Launch: w.nodes[roleB].launch, Session: id(1)}
		if key {
			hears("before the slot is late", q, again)
		}
		for now, after := time.Now(), time.Duration(0); after <= time.Minute; after += time.Minute {
			if err := cl.checkHolder(clockAt(now.Add(after)), time.Second); err != nil {
				t.Fatal(err)
			}
		}
		hears("behind the late slot", q, again)
		q.Wire.Operation = id(170)
		hears("a new one", q, fsapi.Unavailable)
		own := sequencer.Request{Wire: w.lastRequest(roleC), Launch: w.nodes[roleC].launch, Session: id(1)}
		if _, err := w.nodes[roleA].r.enqueue(t.Context(), cl, own); !errors.Is(err, fsapi.Exists) {
			t.Errorf("key %v, the holder's own: %v", key, err)
		}
	}
}

// lastRequest is the last REQUEST that node i sent to A.
func (c *clientWorld) lastRequest(i int) (last record.Request) {
	c.t.Helper()
	for _, f := range c.r9Sent(i, roleA) {
		if m, err := record.DecodeControl(f.Body); err == nil {
			if q, ok := m.Payload.(record.Request); ok {
				last = q
			}
		}
	}
	if !last.Operation.Valid() {
		c.t.Fatalf("node %d sent no request", i)
	}
	return last
}
