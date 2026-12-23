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
	"git.buetow.org/homelabfs/internal/transport"
)

// Review of 9d5 slice 2a: more than one loss, and what the design promises about
// the time that others wait.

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
func TestR9d5LossDuringTheReturn(t *testing.T) {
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
					c.net.lose = func(f transport.Frame) bool {
						toC := f.Source == c.nodes[roleC].launch.Node || f.Destination == c.nodes[roleC].launch.Node
						return toC && (f.Session == first || count.Add(1) >= j)
					}
					second := c.net.open(roleA, roleC)
					c.net.settle()
					c.away(roleC, second)
					c.net.settle()
					c.net.lose = nil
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
func TestR9d5AInstallsAgain(t *testing.T) {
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
		c.net.lose = nil
		c.net.open(roleA, roleB)
		c.net.open(roleA, roleC)
		c.ends(fmt.Sprintf("cut %d", k), code)
	}
}

// Everything that C ever sent to A about its write is sent again on a new
// session, after two more slots: nothing changes, and the session lives.
func TestR9d5EverythingAgain(t *testing.T) {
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

// How long B waits, and whether it reads, while A's grant to C hangs in the
// connection. The design: a write waits at most about 1.1 slotHolderWait, and
// reads go on.
func TestR9d5HungGrantMakesOthersWait(t *testing.T) {
	const wait = time.Second
	c := newClientWorldWith(t, 3300, ClientOptions{ReadTimeout: 10 * wait, HolderWait: wait})
	c.writes(roleB, "before") // A answers no read before the first publication
	hung := make(chan struct{})
	var once sync.Once
	c.net.hang = func(f transport.Frame) bool {
		if f.Session == c.ac && isGrant(f) {
			once.Do(func() { close(hung) })
			return true
		}
		return false
	}
	if _, err := c.create(roleC, "held"); err != nil {
		t.Fatal(err)
	}
	<-hung
	root, err := c.clients[roleB].Root()
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	r, err := c.create(roleB, "behind")
	if err != nil {
		t.Fatal(err)
	}
	read, err := c.dispatch(roleB, fsapi.Command{Operation: fsapi.Getattr, Object: root})
	if err != nil {
		t.Fatal(err)
	}
	var both sync.WaitGroup
	for what, r := range map[string]*fsapi.Request{"read": read, "write": r} {
		both.Go(func() {
			result, err := r.Completion().Wait(t.Context())
			t.Logf("B's %s: %v, %v after %.2f slotHolderWait", what, result.Code, err, float64(time.Since(start))/float64(wait))
		})
	}
	both.Wait()
	c.nodes[roleC].r.CloseSession(c.ac)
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

// C's request waits at the head for room in A's journal: no grant is open. B's
// waits behind it. Is either bounded?
func TestR9d5BehindARequestWithoutRoom(t *testing.T) {
	c := newHolderWorld(t, 3400)
	c.writes(roleC, "before")
	ledger := &fullLedger{}
	c.machine(func(cl *closure) {
		inner := &fencedSource{source: cl.source.source}
		ledger.fencedSource = inner
		cl.source.source = ledger
	})
	ledger.full.Store(true)
	first := c.queue(roleC, "no room")
	second := c.queue(roleB, "behind")
	for i, r := range []*fsapi.Request{first, second} {
		ctx, cancel := context.WithTimeout(t.Context(), 20*testHolderWait)
		result, err := r.Completion().Wait(ctx)
		cancel()
		t.Logf("write %d after 20 slotHolderWait: %v, %v; A says: %v", i, result.Code, err, c.nodes[roleA].r.SlotWait())
	}
	ledger.full.Store(false)
	if a, b := c.code(first), c.code(second); a != fsapi.OK || b != fsapi.OK { // by A's own look: no message comes
		t.Fatalf("with room again: %v, %v", a, b)
	}
}

// Seeds of the author's world and judge with other fates: both sessions of A lost
// at once, and further losses at a random message of each return.
func TestR9d5TwoLosses(t *testing.T) {
	seeds, _ := strconv.Atoi(os.Getenv("R9SEEDS"))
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
	m.net.lose = func(f transport.Frame) bool {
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
	}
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
