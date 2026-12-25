package normalnode

import (
	"context"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/transport"
)

// Review of 9d5-later-answer: whom "nothing happened" may reach, and how old a slot is.

// r9LaterWorld has A's own looks an hour apart: a test looks itself, at a time it chooses.
func r9LaterWorld(t *testing.T, seed uint64) *clientWorld {
	return newClientWorldWith(t, seed, ClientOptions{ReadTimeout: time.Second, HolderWait: time.Hour})
}

// looks is one look of A at the time now.
func (c *clientWorld) looks(now time.Time, limit time.Duration) {
	c.t.Helper()
	if err := c.closureOfA().checkHolder(clockAt(now), limit); err != nil {
		c.t.Fatal(err)
	}
}

// Random lives of one slot after the other. C holds slots for any time, B writes behind them
// or alone, the time goes on by any step, up to one nanosecond short of the limit, and A
// looks now and then. B is denied exactly when the slot that is open was seen for the whole
// limit, never because of an earlier slot. What was denied is not in the ledger, and
// everything else is there once, in order.
func TestR9d5LaterModel(t *testing.T) {
	const limit = time.Minute
	denied, behind, lates := 0, 0, 0
	for seed := range uint64(20) {
		rnd := rand.New(rand.NewPCG(seed, 5))
		c := r9LaterWorld(t, 109000+seed)
		now := time.Now()
		var want []string
		var grant transport.Frame
		var resume func(transport.Frame)
		var ofC, ofB *fsapi.Request
		var nameC, nameB string
		var since time.Time // when a look first saw the open slot
		late := false       // the slot open now is late
		for step := range 40 {
			what := fmt.Sprintf("seed %d, step %d", seed, step)
			switch rnd.IntN(6) {
			case 0: // C gets a slot and does not end it
				if ofC != nil {
					continue
				}
				var held <-chan transport.Frame
				held, resume = c.keepGrant(roleC)
				nameC = fmt.Sprint("c", step)
				ofC = c.queue(roleC, nameC)
				grant, since, late = <-held, time.Time{}, false
			case 1: // B writes
				if ofB != nil {
					continue
				}
				nameB = fmt.Sprint("b", step)
				r := c.queue(roleB, nameB)
				switch {
				case ofC == nil:
					if code := c.code(r); code != fsapi.OK {
						t.Fatalf("%s: B alone: %v", what, code)
					}
					want = append(want, nameB)
				case late:
					if code := c.code(r); code != fsapi.Unavailable {
						t.Fatalf("%s: B behind a late slot: %v", what, code)
					}
					denied++
				default:
					ofB = r
				}
			case 2:
				now = now.Add([]time.Duration{1, limit / 3, limit - 1, limit}[rnd.IntN(4)])
			case 3, 4:
				c.looks(now, limit)
				switch {
				case ofC == nil:
				case since.IsZero():
					since = now
				case now.Sub(since) >= limit:
					late = true
					lates++
				}
				if late && ofB != nil {
					if code := c.code(ofB); code != fsapi.Unavailable {
						t.Fatalf("%s: B behind the late slot: %v", what, code)
					}
					ofB, denied = nil, denied+1
				}
			case 5: // C's write goes on, though its slot was late
				if ofC == nil {
					continue
				}
				resume(grant)
				if code := c.code(ofC); code != fsapi.OK {
					t.Fatalf("%s: a write that A granted: %v", what, code)
				}
				want, ofC, late = append(want, nameC), nil, false
				if ofB != nil {
					if code := c.code(ofB); code != fsapi.OK {
						t.Fatalf("%s: B after the slot: %v", what, code)
					}
					want, ofB, behind = append(want, nameB), nil, behind+1
				}
				c.net.settle()
			}
			if ofB != nil && completed(ofB) {
				t.Fatalf("%s: B has the answer %v behind a slot seen at %v, now %v", what, c.code(ofB), since, now)
			}
			// Until a look sees the new slot, the status may still name the one before it.
			if got := c.nodes[roleA].r.SlotWait() != nil; ofC != nil && !since.IsZero() && got != late {
				t.Fatalf("%s: the status says %v, want %v", what, got, late)
			}
		}
		if ofC != nil {
			resume(grant)
			want = append(want, nameC)
			if code := c.code(ofC); code != fsapi.OK {
				t.Fatal(code)
			}
		}
		if ofB != nil {
			want = append(want, nameB)
			if code := c.code(ofB); code != fsapi.OK {
				t.Fatal(code)
			}
		}
		c.net.settle()
		if names := c.slots(); !slices.Equal(names, want) {
			t.Fatalf("seed %d: slots %q, want %q", seed, names, want)
		}
	}
	t.Logf("%d denied, %d done behind a slot, %d looks at a late slot", denied, behind, lates)
	if denied < 5 || behind < 5 || lates < 5 {
		t.Fatal("too little")
	}
}

// C's request waits without room under a serial, for longer than the limit, and is taken back.
// B then gets a slot under the same serial. It is new: nothing of the first wait counts.
func TestR9d5LaterSameSerialAgain(t *testing.T) {
	const limit = time.Minute
	c := r9LaterWorld(t, 109100)
	c.writes(roleC, "before")
	ledger := c.fillLedger()
	c.queue(roleC, "no room")
	now := time.Now()
	for range 3 {
		now = now.Add(2 * limit)
		c.looks(now, limit)
	}
	c.away(roleC, c.ac)
	c.net.settle()
	held, resume := c.keepGrant(roleB)
	ledger.full.Store(false)
	write := c.queue(roleB, "again")
	grant := <-held
	cl := c.closureOfA()
	if h, open := cl.machine.Holder(); !open || h.Slot.Serial != 2 {
		t.Fatalf("%+v, open %v", h, open)
	}
	now = now.Add(2 * limit)
	for _, step := range []struct {
		after time.Duration
		late  bool
	}{{0, false}, {limit - 1, false}, {limit, true}} {
		c.looks(now.Add(step.after), limit)
		if late := c.nodes[roleA].r.SlotWait() != nil; late != step.late {
			t.Fatalf("after %v: late %v", step.after, late)
		}
	}
	resume(grant)
	if code := c.code(write); code != fsapi.OK {
		t.Fatal(code)
	}
	if names := c.slots(); !slices.Equal(names, []string{"before", "again"}) {
		t.Fatalf("slots %q", names)
	}
}

// The age of a slot is a difference of two times with a monotonic part, so a clock that is
// set anew does not change it. A's own look reads the real clock.
func TestR9d5LaterMonotonicClock(t *testing.T) {
	c := newHolderWorld(t, 109200)
	held, resume := c.pausedWrite(roleC)
	var since string
	c.until("a look sees the slot", func() bool {
		c.machine(func(cl *closure) {
			if h, open := cl.machine.Holder(); open && cl.hold.serial == h.Slot.Serial {
				since = cl.hold.since.String()
			}
		})
		return since != ""
	})
	if !strings.Contains(since, " m=") {
		t.Errorf("a slot is seen at %q, without a monotonic part", since)
	}
	resume()
	if code := c.code(held); code != fsapi.OK {
		t.Fatal(code)
	}
}

// A's grant to C hangs in C's connection for the whole limit, with the stream lock held. The
// slot is new for the look after that, so B is denied after a whole limit more: the log says
// how long B waited since the grant. B's write has no effect.
func TestR9d5LaterGrantHangs(t *testing.T) {
	const wait = time.Second
	c := newClientWorldWith(t, 109400, ClientOptions{ReadTimeout: time.Second, HolderWait: wait})
	session := c.ac
	hung := make(chan time.Time, 1)
	c.net.hang.set(func(f transport.Frame) bool {
		if f.Session != session || !isGrant(f) {
			return false
		}
		hung <- time.Now()
		return true
	})
	if _, err := c.create(roleC, "held"); err != nil {
		t.Fatal(err)
	}
	granted := <-hung
	r, err := c.create(roleB, "behind")
	if err != nil {
		t.Fatal(err)
	}
	if code := c.code(r); code != fsapi.Unavailable || time.Since(granted) < wait {
		t.Fatalf("%v after %v", code, time.Since(granted))
	}
	t.Logf("denied %v after the grant, with a limit of %v", time.Since(granted), wait)
	if h, open := c.closureOfA().machine.Holder(); !open || h.Launch != c.nodes[roleC].launch || c.published() != 0 {
		t.Fatalf("%+v, open %v, published %d", h, open, c.published())
	}
}

// Every step of A takes longer than a tick, one after the other without a pause. A's look
// still gets its turn: the slot is reported, and B is answered.
func TestR9d5LaterLookGetsItsTurn(t *testing.T) {
	c := newHolderWorld(t, 109300)
	held, resume := c.pausedWrite(roleC)
	waiting := c.queue(roleB, "waiting")
	cl := c.closureOfA()
	ctx, cancel := context.WithCancel(t.Context())
	ended := make(chan struct{})
	for range 3 {
		go func() {
			for ctx.Err() == nil {
				_ = cl.serial.Sequence(ctx, func(context.Context) error { time.Sleep(testHolderWait / 5); return nil })
			}
			ended <- struct{}{}
		}()
	}
	if code := c.code(waiting); code != fsapi.Unavailable {
		t.Errorf("B: %v", code)
	}
	if c.nodes[roleA].r.SlotWait() == nil {
		t.Error("the slot is not reported")
	}
	cancel()
	for range 3 {
		<-ended
	}
	resume()
	if code := c.code(held); code != fsapi.OK {
		t.Fatal(code)
	}
}
