package normalnode

import (
	"context"
	"fmt"
	"math/rand/v2"
	"os"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/sim"
	"git.buetow.org/homelabfs/internal/transport"
)

// Slice 2a of task 9d5, from its review: more than one lost session, a loss during
// the return, repeated frames, and a request that waits for room.

// nextSession is the ID that memNet.open gives the next session.
func (c *clientWorld) nextSession() fsapi.UUID {
	return sim.UUID(c.seed, fmt.Sprintf("session/%d", c.sessions+1))
}

func (c *clientWorld) sessionOf(i int) fsapi.UUID {
	return c.net.b.sessions[[2]int{min(roleA, i), max(roleA, i)}]
}

// ends wants a world in which nothing is open: both writers go on, and the
// write "file" is in the ledger once, or not at all if its caller has no success.
func (c *clientWorld) ends(what string, code fsapi.Errno) (applied bool) {
	c.t.Helper()
	c.until(what+": A has nothing open", c.quiescent)
	c.writes(roleB, "of B")
	c.writes(roleC, "of C")
	c.net.settle()
	names := c.slots()
	n := len(slices.DeleteFunc(slices.Clone(names), func(s string) bool { return s != "file" }))
	if n > 1 || n == 0 && code == fsapi.OK || code != fsapi.OK && code != fsapi.IO {
		c.t.Fatalf("%s: %v, slots %q", what, code, names)
	}
	return n == 1
}

// C's session is lost at message k of its write, and the next one at message j
// of the return (manifests and READY included). The third stays.
func TestClientLossDuringTheReturn(t *testing.T) {
	total := messages(t, 3000)
	var applied, not atomic.Int64
	t.Run("cuts", func(t *testing.T) {
		for k := int64(1); k <= total; k++ {
			for j := int64(1); j <= 14; j++ {
				t.Run(fmt.Sprintf("%d-%d", k, j), func(t *testing.T) {
					t.Parallel()
					c := newHolderWorld(t, 3000+uint64(100*k+j))
					at := c.lost(c.ac, k)
					r, err := c.create(roleC, "file")
					if err != nil {
						t.Fatal(err)
					}
					<-at
					c.away(roleC, c.ac)
					code := c.code(r)
					c.net.settle()
					var count atomic.Int64
					first := c.ac
					c.net.lose.set(func(f transport.Frame) bool {
						toC := f.Source == c.nodes[roleC].launch.Node || f.Destination == c.nodes[roleC].launch.Node
						return toC && (f.Session == first || count.Add(1) >= j)
					})
					second := c.net.open(roleA, roleC)
					c.net.settle()
					c.away(roleC, second)
					c.net.settle()
					c.net.lose.set(nil)
					c.net.open(roleA, roleC)
					if c.ends(fmt.Sprintf("cut %d, then %d", k, j), code) {
						applied.Add(1)
					} else {
						not.Add(1)
					}
				})
			}
		}
	})
	t.Logf("%d messages: %d applied, %d without effect", total, applied.Load(), not.Load())
}

// A installs the identical authority again while C's slot is open at message k:
// it drops every session and keeps its closure.
func TestClientAInstallsAgain(t *testing.T) {
	total := messages(t, 3100)
	for k := int64(1); k <= total; k++ {
		c := newHolderWorld(t, 3100+uint64(k))
		at := c.lost(c.ac, k)
		r, err := c.create(roleC, "file")
		if err != nil {
			t.Fatal(err)
		}
		<-at
		ab := c.sessionOf(roleB)
		if err := c.nodes[roleA].r.Install(c.authority); err != nil {
			t.Fatal(err)
		}
		c.nodes[roleC].r.CloseSession(c.ac)
		c.nodes[roleB].r.CloseSession(ab)
		code := c.code(r)
		c.net.settle()
		c.net.lose.set(nil)
		c.net.open(roleA, roleB)
		c.net.open(roleA, roleC)
		c.ends(fmt.Sprintf("cut %d", k), code)
	}
}

// Everything that C ever sent to A about its write is sent again on a new
// session, after two more slots: nothing changes, and the session lives.
func TestClientEverythingAgain(t *testing.T) {
	c := newHolderWorld(t, 3200)
	c.writes(roleC, "file")
	c.net.settle()
	c.net.mu.Lock()
	sent := slices.Clone(c.net.sent)
	c.net.mu.Unlock()
	c.writes(roleB, "b")
	c.writes(roleC, "c")
	c.away(roleC, c.ac)
	c.net.settle()
	id := c.net.open(roleA, roleC)
	before := c.slots()
	carrier, a := c.net.carriers[roleC], c.nodes[roleA].launch
	n := 0
	for _, f := range sent {
		if f.Source != c.nodes[roleC].launch.Node {
			continue
		}
		var err error
		if f.Kind == transport.Data {
			err = carrier.Data(t.Context(), a, f.Body)
		} else if m, derr := record.DecodeControl(f.Body); derr == nil {
			d, ok := m.Payload.(record.Durable)
			if !ok {
				continue
			}
			err = c.net.send(roleC, roleA, d)
		}
		if err != nil {
			t.Fatal(err)
		}
		n++
		c.net.settle()
	}
	if !c.nodes[roleA].r.SessionReady(id) || !c.nodes[roleC].r.SessionReady(id) {
		t.Errorf("a repeated frame ended the session; A: %v; C: %v", c.net.carriers[roleA].LastError(), carrier.LastError())
	}
	if after := c.slots(); n < 6 || !slices.Equal(before, after) {
		t.Fatalf("%d sent again: %q, then %q", n, before, after)
	}
}

// fullLedger is A's journal without room for a new grant.
type fullLedger struct {
	*fencedSource
	full atomic.Bool
}

func (f *fullLedger) Admits(frame []byte) error {
	if f.full.Load() {
		return segment.ErrNoRoom
	}
	return f.fencedSource.Admits(frame)
}

// fillLedger leaves A's journal without room until its flag is cleared.
func (c *clientWorld) fillLedger() *fullLedger {
	ledger := &fullLedger{}
	ledger.full.Store(true)
	c.machine(func(cl *closure) {
		ledger.fencedSource = &fencedSource{source: cl.source.source}
		cl.source.source = ledger
	})
	return ledger
}

// lookClock is the clock of A's looks at the open slot. It moves only when a test
// moves it, and counts the looks: each one reads it once.
type lookClock struct {
	start  time.Time
	passed atomic.Int64
	looks  atomic.Int64
}

func (l *lookClock) now() time.Time {
	l.looks.Add(1)
	return l.start.Add(time.Duration(l.passed.Load()))
}

// C's request waits at the head for room in A's journal: no grant is open. B's
// waits behind it. Neither wait has a bound (docs/design/Core-client-io.md, "Still
// open"); with room again both writes succeed by themselves, if C ends its slot
// within slotHolderWait. The clock stands from then on, so here it always does; for
// a C that does not, see TestClientBehindASlotWaitsTheWholeBound.
func TestClientBehindARequestWithoutRoom(t *testing.T) {
	const wait = time.Second // it bounds each Send too, by the real clock, so it is not shorter
	clock := &lookClock{start: time.Now()}
	c := newClientWorldWith(t, 3400, ClientOptions{ReadTimeout: time.Second, HolderWait: wait, now: clock.now})
	c.writes(roleC, "before")
	ledger := c.fillLedger()
	first := c.queue(roleC, "no room")
	second := c.queue(roleB, "behind")
	for range 5 {
		clock.passed.Add(int64(4 * wait))
		looks := clock.looks.Load()
		c.until("A looks again", func() bool { return clock.looks.Load() >= looks+2 }) // the second began after the step
	}
	c.net.settle()
	for i, r := range []*fsapi.Request{first, second} {
		ctx, cancel := context.WithTimeout(t.Context(), testHolderWait) // time for an answer that must not be there
		result, err := r.Completion().Wait(ctx)
		cancel()
		if err == nil {
			t.Fatalf("write %d ended without room: %v", i, result.Code)
		}
	}
	ledger.full.Store(false)
	if a, b := c.code(first), c.code(second); a != fsapi.OK || b != fsapi.OK { // by A's own look: no message comes
		t.Fatalf("with room again: %v, %v", a, b)
	}
}

// The room comes back in a step of A that holds the stream lock for longer than
// slotHolderWait, while A's look waits for that lock. The slot that C gets then is new:
// B, behind it, is denied only after the whole wait, however old the look's tick is.
// The denied write has no effect, and C's goes on. Load only makes the measured wait
// longer, so it fails no sound run.
func TestClientBehindASlotWaitsTheWholeBound(t *testing.T) {
	const wait = time.Second
	c := newClientWorldWith(t, 3450, ClientOptions{ReadTimeout: time.Second, HolderWait: wait})
	c.writes(roleC, "before")
	ledger := c.fillLedger()
	c.net.settle()
	held, resume := c.keepGrant(roleC)
	first := c.queue(roleC, "no room")
	second := c.queue(roleB, "behind")
	cl := c.closureOfA()
	var opened time.Time
	if err := cl.serial.Sequence(t.Context(), func(ctx context.Context) error {
		time.Sleep(2 * wait) // a look comes every tenth of wait
		ledger.full.Store(false)
		opened = time.Now()
		_, err := cl.pump(ctx, record.UUID{})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	c.until("C's grant", func() bool { return len(held) == 1 })
	grant := <-held
	code := c.code(second)
	if waited := time.Since(opened); code != fsapi.Unavailable || waited < wait {
		t.Fatalf("behind a slot that never ends: %v after %v, want %v after %v", code, waited, fsapi.Unavailable, wait)
	}
	resume(grant)
	if code := c.code(first); code != fsapi.OK {
		t.Fatalf("the write that A granted: %v", code)
	}
	c.until("the status ends", func() bool { return c.nodes[roleA].r.SlotWait() == nil })
	c.writes(roleB, "after")
	if names := c.slots(); !slices.Equal(names, []string{"before", "no room", "after"}) {
		t.Fatalf("slots %q", names)
	}
}

// Seeds of the author's world and judge with other fates: both sessions of A lost
// at once, and further losses at a random message of each return.
func TestClientTwoLosses(t *testing.T) {
	seeds, _ := strconv.Atoi(os.Getenv("HFS_CLIENT_SEEDS"))
	if seeds == 0 {
		seeds = 96
	}
	var tally modelTally
	var losses atomic.Int64
	t.Run("seeds", func(t *testing.T) {
		for seed := range uint64(seeds) {
			t.Run(fmt.Sprint(seed), func(t *testing.T) {
				t.Parallel()
				m := newModel(t, 10000+seed)
				m.fate = fateBack
				rng := rand.New(rand.NewPCG(seed, 7))
				both := seed%2 == 0
				m.twoLosses(rng, both, &losses)
				m.finish()
				m.judge(&tally)
				m.wantOrder()
			})
		}
	})
	t.Logf("%d seeds, %d losses: %d writes done, %d in doubt (%d of them applied), %d calls refused, %d reads", tally.runs.Load(), losses.Load(),
		tally.ok.Load(), tally.doubt.Load(), tally.applied.Load(), tally.refused.Load(), tally.reads.Load())
}

func (m *model) twoLosses(rng *rand.Rand, both bool, losses *atomic.Int64) {
	var mu sync.Mutex
	dead := map[fsapi.UUID]bool{}
	left := map[fsapi.UUID]int{} // messages until a session is lost
	other := m.sessionOf(m.other)
	m.net.lose.set(func(f transport.Frame) bool {
		if m.network(f) {
			if both {
				mu.Lock()
				dead[other] = true
				mu.Unlock()
			}
			return true
		}
		mu.Lock()
		defer mu.Unlock()
		if n, ok := left[f.Session]; ok {
			if n == 0 {
				dead[f.Session] = true
			} else {
				left[f.Session] = n - 1
			}
		}
		return dead[f.Session]
	})
	var done sync.WaitGroup
	for _, node := range []int{roleB, roleC} {
		for _, read := range []bool{false, true} {
			ops := m.script(node, read)
			done.Go(func() {
				for i, op := range ops {
					if i >= modelScript && m.isHit() {
						return
					}
					if m.issue(op); op.result.Code == fsapi.Unavailable {
						time.Sleep(modelHolderWait / 4)
					}
				}
			})
		}
	}
	select {
	case <-m.reached:
	case <-time.After(20 * time.Second):
		m.t.Fatal("the step was never reached")
	}
	nodes := []int{m.holder}
	if both {
		nodes = append(nodes, m.other)
		rng.Shuffle(2, func(i, j int) { nodes[i], nodes[j] = nodes[j], nodes[i] })
	}
	rounds := 1 + rng.IntN(3)
	for round := range rounds + 1 {
		for _, n := range nodes {
			m.away(n, m.sessionOf(n))
			losses.Add(1)
		}
		m.net.settle()
		time.Sleep(time.Duration(rng.Int64N(int64(modelHolderWait))))
		for _, n := range nodes {
			if round < rounds { // the ID that open will use next
				mu.Lock()
				left[m.nextSession()] = rng.IntN(24)
				mu.Unlock()
			}
			m.net.open(roleA, n)
		}
		time.Sleep(time.Duration(rng.Int64N(int64(modelHolderWait))))
	}
	done.Wait()
}

// wantOrder: a write in doubt that took effect lies before every write that was
// given after its answer.
func (m *model) wantOrder() {
	slot, _ := m.ledger()
	for _, x := range m.ops {
		if x.read || slot[x.token] == 0 {
			continue
		}
		for _, y := range m.ops {
			if !y.read && slot[y.token] != 0 && y.start > x.end && slot[y.token] < slot[x.token] {
				m.t.Errorf("%q (%v) in slot %d, but the later %q in slot %d", x.token, x.result.Code, slot[x.token], y.token, slot[y.token])
			}
		}
	}
}
