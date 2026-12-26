package normalnode

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/fence"
	"git.buetow.org/homelabfs/internal/transport"
)

// Review of T6 slice 6f-1 (1ac0be59). "Shows" in a name: it passes while its finding is open.

func stopAndDrain(t *testing.T, p *fence.Participant) {
	t.Helper()
	p.Stop()
	ctx, cancel := context.WithTimeout(t.Context(), gcWait)
	defer cancel()
	if err := p.Drain(ctx); err != nil {
		t.Fatal(err)
	}
}

// gates says of each right of A's node whether it is stopped and still held, and whether A's stream
// is locked, with the stacks of all goroutines. It waits for nothing.
func (g *gateLife) gates(cl *closure) string {
	var b strings.Builder
	now, cancel := context.WithCancel(context.Background())
	cancel()
	for _, kind := range []fence.Kind{fence.SequencerGate, fence.OriginChoice} {
		p, stopped := rightOf(g.t, g.nodes[roleA].r, kind), false
		select {
		case <-p.Stopped():
			stopped = true
		default:
		}
		held := false
		for range 100 { // with nobody inside, Drain ends whatever its context says
			if held = p.Drain(now) != nil; !held {
				break
			}
		}
		fmt.Fprintf(&b, "%v: stopped %v, held %v\n", kind, stopped, held)
	}
	mu := cl.serial.mu
	free := mu.TryLock()
	if free {
		mu.Unlock()
	}
	fmt.Fprintf(&b, "A's stream is locked: %v\n", !free)
	for _, stack := range goroutines() {
		b.WriteString("\n" + stack + "\n")
	}
	return b.String()
}

// B and C write, read and look names up all at once, while A sweeps and makes checkpoints. The
// right of A is stopped somewhere in it. After Drain the stream of A does not grow and A sends nothing but denials, no call ends
// with OK that began later, every call ends, a write is OK only with a published slot, and one that
// was told Unavailable has none.
//
// On a slow machine most calls give up before A has sent much, and 20 of them may be over before the
// frame of the stop. So each writer goes on until it had a round that began after Drain, and more
// seeds follow if too few writes came before the stops.
func TestReviewT66fAStopAmongMany(t *testing.T) {
	const writers, each = 4, 5
	denied, done := 0, 0
	for seed := uint64(1); seed <= 10 || done < 10 && seed <= 40; seed++ {
		g := newGateLife(t, 7100+seed, withRights)
		g.writes(roleC, "one")
		g.clients[roleB].timeout, g.clients[roleC].timeout = 50*time.Millisecond, 50*time.Millisecond // nobody answers after the stop
		cl, right := g.closureOfA(), rightOf(t, g.nodes[roleA].r, fence.SequencerGate)
		at, frames := int64(2+seed*9), atomic.Int64{}
		drained := make(chan struct{})
		var over, giveUp atomic.Bool
		var end atomic.Uint64
		var line atomic.Int64
		g.mu.Lock()
		g.each = func() {
			if frames.Add(1) != at {
				return
			}
			right.Stop()
			go func() {
				defer close(drained)
				if err := right.Drain(context.Background()); err != nil {
					t.Error(err)
				}
				end.Store(cl.serial.Next())
				line.Store(int64(len(g.all())))
				over.Store(true)
			}()
		}
		g.mu.Unlock()
		var mu sync.Mutex
		codes := map[string]fsapi.Errno{}
		var calls, helpers sync.WaitGroup
		for w := range writers {
			calls.Add(1)
			go func() {
				defer calls.Done()
				node := []int{roleB, roleC}[w%2]
				after := false // a round began after Drain
				for i := 0; (i < each || !after) && !giveUp.Load(); i++ {
					if i >= each {
						time.Sleep(time.Millisecond) // a call that is not taken ends at once
					}
					name, late := fmt.Sprintf("w%d-%d", w, i), over.Load()
					after = late
					code := fsapi.Unavailable // no session with A: the call is not taken
					if r, err := g.create(node, name); err == nil {
						code = g.code(r)
					}
					if late && code == fsapi.OK {
						t.Errorf("seed %d: a write that began after Drain is OK", seed)
					}
					mu.Lock()
					codes[name] = code
					mu.Unlock()
					late = over.Load()
					if code := g.read(node); late && code == fsapi.OK {
						t.Errorf("seed %d: a read that began after Drain is OK", seed)
					}
				}
			}()
		}
		quit := make(chan struct{})
		for _, step := range []func(){
			func() { _ = cl.checkHolder(time.Now, time.Hour) },
			func() { _ = g.p.pass(t.Context()) },
		} {
			helpers.Add(1)
			go func() {
				defer helpers.Done()
				for {
					select {
					case <-quit:
						return
					case <-time.After(time.Millisecond):
						step()
					}
				}
			}()
		}
		select {
		case <-drained:
		case <-time.After(gcWait):
			state, said := g.gates(cl), "Drain has not ended"
			giveUp.Store(true)
			select {
			case <-drained:
				said = "Drain ended after the limit: it is slow, not stuck"
			case <-right.Stopped():
				select {
				case <-drained:
					said = "Drain ended after the limit: it is slow, not stuck"
				case <-time.After(gcWait):
				}
			default:
				said = "the right was never stopped, so nobody called Drain"
			}
			t.Errorf("seed %d: %d frames, the stop is at %d: %s\n%s", seed, frames.Load(), at, said, state)
			close(quit)
			calls.Wait() // each call has a limit of its own
			t.FailNow()
		}
		calls.Wait()
		close(quit)
		helpers.Wait()
		g.net.settle()
		if next := cl.serial.Next(); next != end.Load() {
			t.Errorf("seed %d: A's stream went from %d to %d after Drain", seed, end.Load(), next)
		}
		for _, said := range g.all()[line.Load():] {
			if !harmless(said) && !strings.Contains(said, "ReadReply") { // finding 50
				t.Errorf("seed %d: after Drain %q", seed, said)
			}
		}
		slots := map[string]bool{}
		for _, c := range g.everyClaim() {
			slots[c.Stage.Operations[0].Entries[0].After.Name] = c.Evidence != nil
		}
		for name, code := range codes {
			published, claimed := slots[name]
			switch code {
			case fsapi.OK:
				if done++; !published {
					t.Errorf("seed %d: %s is OK without a slot", seed, name)
				}
			case fsapi.Unavailable:
				if denied++; claimed {
					t.Errorf("seed %d: %s has a grant and was told Unavailable", seed, name)
				}
			case fsapi.IO:
			default:
				t.Errorf("seed %d: %s ended with %v", seed, name, code)
			}
		}
	}
	if denied < 30 || done < 10 {
		t.Fatalf("%d denied and %d done say little", denied, done)
	}
}

// Finding 49: the receiver of A's daemon writes its checkpoints into A's own stream beside the gate.
func TestReviewT66fShowsAStoppedStreamThatGrows(t *testing.T) {
	c := newCatchUpWorldWith(t, 7200, CatchUpOptions{Interval: time.Millisecond}, catchUpLimits, func(c *catchUpWorld) {
		r := c.w.nodes[roleA].r
		r.roles.reset(record.Hash{}) // the closure of the first install has no gate
		giveRights(r)
		c.w.install()
	})
	c.openAll()
	a := c.w.nodes[roleA].r
	stopAndDrain(t, rightOf(t, a, fence.SequencerGate))
	cl, err := a.roles.closureFor(a.hash)
	if err != nil {
		t.Fatal(err)
	}
	if err := cl.serial.stopped(); err == nil {
		t.Fatal("the gate is open")
	}
	c.tick()
	next := c.own(roleA).Next()
	c.write(roleC, 3)
	c.until("finding 49: A's stopped stream grows; if it does not, turn this test round", func() bool { return c.own(roleA).Next() > next })
}

// Finding 50: an answer that was read under the right leaves A after Drain, however late.
func TestReviewT66fShowsAReadAnswerAfterTheDrain(t *testing.T) {
	c := newClientWorldLimited(t, 7300, ClientOptions{ReadTimeout: gcWait}, simLimits, withRights)
	c.writes(roleC, "first")
	held, on := make(chan struct{}), make(chan struct{})
	var once sync.Once
	c.net.refuse.set(func(f transport.Frame) error {
		if b, err := record.DecodeControl(f.Body); err == nil {
			if _, ok := b.Payload.(record.ReadReply); ok {
				once.Do(func() { close(held); <-on })
			}
		}
		return nil
	})
	r, err := c.dispatch(roleC, fsapi.Command{Operation: fsapi.Lookup, Parent: c.rootOf(roleC), Name: "first", Unreferenced: true})
	if err != nil {
		t.Fatal(err)
	}
	<-held
	stopAndDrain(t, rightOf(t, c.nodes[roleA].r, fence.SequencerGate)) // it does not wait for the answer
	close(on)
	if code := c.code(r); code != fsapi.OK {
		t.Fatalf("finding 50 is closed: %v; turn this test round", code)
	}
}

// Finding 51, cured by C52 and turned round: a stop that comes after the last look finds the right
// held, and Drain waits for the rename of the pointer and for its sync. Nothing moves after it.
func TestReviewT66fNoPointerMovesAfterTheDrain(t *testing.T) {
	g := newGateLife(t, 7400, withRights)
	g.fed(3)
	right := rightOf(t, g.nodes[roleA].r, fence.SequencerGate)
	pointers, waited := 0, 0
	drained := make(chan error, 1)
	step := func(op string) error {
		if strings.HasPrefix(op, "rename ") && strings.HasSuffix(op, "/CURRENT") {
			if pointers++; pointers == 2 { // the first is that of an empty store
				right.Stop()
				go func() { drained <- right.Drain(t.Context()) }()
			}
		}
		if pointers == 2 && waited < 2 { // the rename, and then the sync of the directory
			waited++
			select {
			case err := <-drained:
				t.Errorf("drained at %s: %v", op, err)
				drained <- err
			case <-time.After(30 * time.Millisecond):
			}
		}
		return nil
	}
	g.disk.step.Store(&step)
	err := g.p.pass(t.Context())
	g.disk.step.Store(nil)
	if pointers != 2 || waited != 2 {
		t.Fatalf("%d pointers, %d steps: %v", pointers, waited, err)
	}
	select {
	case err := <-drained:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(gcWait):
		t.Fatal("the right was not given back")
	}
	if n := g.p.observed().Published; n != 1 {
		t.Fatalf("%d published, %v", n, err)
	}
	if n := len(g.live()); n != 3 {
		t.Fatal("claims were given up after the stop:", n)
	}
}

// Finding 52, closed: a B with rights and runs builds its roles on PartnerMemory (slice 6f-2). After
// Stop and Drain it accepts nothing, so no transaction of A commits.
func TestReviewT66fNoRunsAtABWithRights(t *testing.T) {
	r := newRunWorldWith(t, 7500, func(role int, c *RoleConfig) {
		if role == roleB {
			withRights(c)
		}
	})
	b := r.nodes[roleB].r
	if !b.Installed() || b.roles.order.end.Load() == nil {
		t.Fatal("B has no roles for runs")
	}
	r.ready()
	stopAndDrain(t, rightOf(t, b, fence.PartnerMemory))
	if out := answered(r, r.rename(1, "one", "two")); out.State != fsapi.Indeterminate && (out.State != fsapi.Rejected || out.Code != fsapi.AuthorityUnavailable) {
		t.Fatalf("%+v", out)
	}
	if got := r.names(); got != "one" {
		t.Fatalf("the transaction shows: %s", got)
	}
}
