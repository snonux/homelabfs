package normalnode

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/origin"
	"git.buetow.org/homelabfs/internal/transport"
)

// Independent review of task 9d5, slice 6c7. See REVIEW-9d5-6c7.md.

// r9Told is what the client of one create was told.
type r9Told struct {
	name string
	code fsapi.Errno
}

// r9Create creates name at node i and waits for its answer. It may run beside the test.
func (c *clientWorld) r9Create(i int, name string) (told r9Told, err error) {
	r, err := c.create(i, name)
	if err != nil {
		return r9Told{name, fsapi.Unavailable}, nil // not admitted: nothing was sent
	}
	ctx, cancel := context.WithTimeout(c.t.Context(), 30*time.Second)
	defer cancel()
	result, err := r.Completion().Wait(ctx)
	return r9Told{name, result.Code}, err
}

// r9True holds every answer against A's ledger: a success is there once, "no effect" is not
// there, and one in doubt is there at most once.
func (c *clientWorld) r9True(what string, told []r9Told) (doubt, applied int) {
	c.t.Helper()
	names := c.slots()
	for _, a := range told {
		n := len(slices.DeleteFunc(slices.Clone(names), func(s string) bool { return s != a.name }))
		switch {
		case n > 1, a.code == fsapi.OK && n != 1, a.code != fsapi.OK && a.code != fsapi.IO && n != 0:
			c.t.Errorf("%s: %q was told %v and is in %d slots", what, a.name, a.code, n)
		case a.code == fsapi.IO:
			doubt++
			applied += n
		}
	}
	return doubt, applied
}

// r9Again sends C up to n random messages again that A ever sent it, on the session of now.
func (c *clientWorld) r9Again(rng *rand.Rand, n int) (sent int) {
	c.net.mu.Lock()
	frames := slices.Clone(c.net.sent)
	c.net.mu.Unlock()
	a, o := c.nodes[roleA].launch, c.nodes[roleC].launch
	frames = slices.DeleteFunc(frames, func(f transport.Frame) bool { return f.Source != a.Node || f.Destination != o.Node })
	for range min(n, len(frames)) {
		f := frames[rng.IntN(len(frames))]
		m, err := record.DecodeControl(f.Body)
		if err != nil {
			err = c.net.carriers[roleA].Data(c.t.Context(), o, f.Body)
		} else {
			switch m.Payload.(type) {
			case record.Published, record.CancelReply, record.RequestReply:
				err = c.net.send(roleA, roleC, m.Payload)
			default:
				continue
			}
		}
		if err == nil {
			sent++
		}
	}
	return sent
}

// B and C write, C's session is lost at random messages and comes back, and all the time A's
// old messages come again. Every answer is true, no session ends but by a loss, A's slot is
// never held in the end, and C's origin then knows nothing but what A never granted.
func r9Losses(t *testing.T, seed uint64, tally *[4]atomic.Int64) {
	c := newLedgerWorld(t, 107000+seed, 200)
	rng := rand.New(rand.NewPCG(seed, 107))
	var mu sync.Mutex
	dead, left := map[fsapi.UUID]bool{}, map[fsapi.UUID]int{c.ac: 5 + rng.IntN(40)}
	hit := make(chan fsapi.UUID, 100)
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
			for n := range 22 {
				a, err := c.r9Create(node, fmt.Sprintf("%d-%d", node, n))
				if err != nil {
					t.Errorf("a call never ended: %v", err)
					return
				}
				mu.Lock()
				told = append(told, a)
				mu.Unlock()
				if a.code == fsapi.Unavailable {
					time.Sleep(testHolderWait / 6)
				}
			}
		})
	}
	written := make(chan struct{})
	go func() { writers.Wait(); close(written) }()
	session, losses := c.ac, 0
	for running := true; running; {
		select {
		case id := <-hit:
			c.away(roleC, id)
			c.net.settle()
			if losses++; losses < 5 {
				mu.Lock()
				left[c.nextSession()] = 3 + rng.IntN(60)
				mu.Unlock()
			}
			session = c.net.open(roleA, roleC)
			continue
		case <-written:
			running = false
		case <-time.After(200 * time.Microsecond):
		}
		tally[2].Add(int64(c.r9Again(rng, 12)))
		mu.Lock()
		lost := dead[session]
		mu.Unlock()
		if ready := c.nodes[roleC].r.SessionReady(session); !ready && !lost {
			t.Fatalf("the session ended without a loss; C: %v; A: %v", c.net.carriers[roleC].LastError(), c.net.carriers[roleA].LastError())
		}
	}
	mu.Lock()
	clear(left) // no further loss
	lost := dead[session]
	mu.Unlock()
	if lost {
		c.away(roleC, session)
		c.net.settle()
		session = c.net.open(roleA, roleC)
	}
	c.until("A has nothing open", c.quiescent)
	c.writes(roleC, "last of C")
	tally[2].Add(int64(c.r9Again(rng, 200)))
	c.net.settle()
	if !c.nodes[roleC].r.SessionReady(session) {
		t.Fatalf("old messages ended the session: %v", c.net.carriers[roleC].LastError())
	}
	c.writes(roleB, "last of B")
	c.net.settle()
	doubt, applied := c.r9True(fmt.Sprint("seed ", seed), told)
	tally[0].Add(int64(doubt))
	tally[1].Add(int64(applied))
	tally[3].Add(int64(losses))
	o, ids := c.ofC()
	for _, id := range ids {
		if st, known := o.Status(id); known && !st.Withdrawn {
			t.Errorf("C's origin still has %+v", st)
		}
	}
}

func TestR9d56c7LossesAndOldMessages(t *testing.T) {
	const seeds = 24 // the review ran them nine times
	var tally [4]atomic.Int64
	enough := func() bool {
		return tally[0].Load() >= seeds && tally[1].Load() > 0 && tally[2].Load() >= 100*seeds
	}
	// Whether a loss meets a write is chance (23 to 35 times in 24 seeds): then more
	// seeds, never a lower bar.
	for from := uint64(0); from < 4*seeds && !enough(); from += seeds {
		t.Run(fmt.Sprint("seeds from ", from), func(t *testing.T) {
			for seed := from; seed < from+seeds; seed++ {
				t.Run(fmt.Sprint(seed), func(t *testing.T) {
					t.Parallel()
					r9Losses(t, seed, &tally)
				})
			}
		})
	}
	t.Logf("%d losses, %d writes in doubt (%d of them applied), %d old messages", tally[3].Load(), tally[0].Load(), tally[1].Load(), tally[2].Load())
	if !enough() {
		t.Error("too little")
	}
}

// C stops at each message of a write, after others that its origin forgot. Its drain cancels
// what it can; the slot ends, and the answer is true.
func TestR9d56c7StopsAtEveryMessage(t *testing.T) {
	stopped := map[fsapi.Errno]int{}
	for k := int64(1); k <= messages(t, 107500); k++ {
		c := newLedgerWorld(t, 107500+uint64(k), 100)
		c.writes(roleC, "one")
		c.writes(roleC, "two")
		c.net.settle()
		var count atomic.Int64
		drained := make(chan struct{})
		c.net.lose.set(func(f transport.Frame) bool { // loses nothing
			if f.Session == c.ac && count.Add(1) == k {
				go func() { c.clients[roleC].drain(); close(drained) }()
			}
			return false
		})
		told, err := c.r9Create(roleC, "file")
		if err != nil {
			t.Fatal(err)
		}
		<-drained
		c.until("A has nothing open", c.quiescent)
		c.writes(roleB, "of B")
		c.net.settle()
		c.r9True(fmt.Sprintf("message %d", k), []r9Told{told})
		stopped[told.code]++
	}
	t.Log(stopped)
	if stopped[fsapi.OK] == 0 || len(stopped) < 2 {
		t.Error("too little")
	}
}

// What memNet.glue let through since 6c7 is still refused, by the origin and with the end of
// the session: a grant for an operation that C never asked for. Only with the key, and only
// in a slot that is over, it is dropped. Without the key nothing is ever late.
func TestR9d56c7GrantForNobody(t *testing.T) {
	for _, key := range []bool{true, false} {
		for _, late := range []bool{true, false} {
			t.Run(fmt.Sprintf("key %v late %v", key, late), func(t *testing.T) {
				c := newClientWorldLimited(t, 107600, ClientOptions{ReadTimeout: time.Second, HolderWait: testHolderWait, Retirement: key}, ledgerLimits(100))
				c.writes(roleC, "one")
				c.writes(roleC, "two")
				c.net.settle()
				var forged []byte
				for _, f := range c.r9Sent(roleA, roleC) {
					r, err := record.DecodeNormal(f.Body)
					g, ok := r.Payload.(record.NormalGrant)
					if err != nil || !ok || g.Slot.Serial != 1 {
						continue
					}
					g.Operation = id(77)
					if r.Operation = g.Operation; !late {
						g.Slot.Serial, g.Predecessor = 9, &record.SelectedRef{Slot: g.Slot, Certificate: record.NormalRef{Stream: r.Stream, Sequence: 1, Kind: record.NormalSelectionKind, Creator: r.Creator, SHA256: record.Hash{1}}}
						g.Predecessor.Slot.Serial = 8
					}
					r.Payload = g
					if forged, err = record.EncodeNormal(r); err != nil {
						t.Fatal(err)
					}
				}
				if err := c.net.carriers[roleA].Data(t.Context(), c.nodes[roleC].launch, forged); err != nil {
					t.Fatal(err)
				}
				c.net.settle()
				ready, last := c.nodes[roleC].r.SessionReady(c.ac), c.net.carriers[roleC].LastError()
				if dropped := key && late; ready != dropped || !dropped && (!errors.Is(last, origin.ErrRefused) || !strings.Contains(last.Error(), "unknown operation")) {
					t.Fatalf("the session is ready: %v; %v", ready, last)
				}
			})
		}
	}
}
