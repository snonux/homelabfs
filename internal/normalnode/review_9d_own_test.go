package normalnode

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/recovery"
	"git.buetow.org/homelabfs/internal/replication/origin"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
)

// atSelf9d calls beside before A's Machine gives out one kind of message of A to itself, inside the stream lock.
type atSelf9d struct {
	sequencer.Network
	self   record.Launch
	kind   string
	beside func()
	met    atomic.Bool
}

func (c *atSelf9d) at(to record.Launch, kind string) {
	if to == c.self && kind == c.kind && c.met.CompareAndSwap(false, true) {
		c.beside()
	}
}

func (c *atSelf9d) Reply(ctx context.Context, to record.Launch, r record.RequestReply) error {
	c.at(to, "reply")
	return c.Network.Reply(ctx, to, r)
}

func (c *atSelf9d) Grant(ctx context.Context, to record.Launch, frame []byte) error {
	c.at(to, "grant")
	return c.Network.Grant(ctx, to, frame)
}

func (c *atSelf9d) Selected(ctx context.Context, to record.Launch, frame []byte) error {
	c.at(to, "selected")
	return c.Network.Selected(ctx, to, frame)
}

func (c *atSelf9d) Published(ctx context.Context, to record.Launch, p record.Published) error {
	c.at(to, "published")
	return c.Network.Published(ctx, to, p)
}

// denier9d is A's planner, which refuses while no is set.
type denier9d struct {
	sequencer.ExactPlanner
	no *atomic.Bool
}

func (d denier9d) PlanExact(ctx context.Context, o *logicalview.Observation, cred fsapi.Cred, c fsapi.Command, claim fsapi.UUID, allocation fsapi.ObjectID, same func(record.Intent) error) (fsservice.Planned, error) {
	if d.no.Load() {
		return fsservice.Planned{}, fsapi.Exists
	}
	return d.ExactPlanner.PlanExact(ctx, o, cred, c, claim, allocation, same)
}

// gated9d gives A a readiness gate, and returns how it is shut and opened.
func (r *runWorld) gated9d() (shut, open func()) {
	a := r.nodes[roleA].r
	g := NewReadinessGate()
	open = func() {
		if err := g.Report(a.hash, recovery.Status{Closure: r.authority.Closure, Phase: recovery.Serving, RecoveryReady: true}); err != nil {
			r.t.Error(err)
		}
	}
	open()
	a.mu.Lock()
	a.gate = g
	a.mu.Unlock()
	return func() { g.Forget(r.authority.Closure) }, open
}

// At each kind of message of A to itself something begins that makes the node not ready or takes the session: the readiness gate shuts, the session
// with B ends, or the same authority is installed again. Behind it, over the next session, the write has its one end, and the next writes go on.
func TestReview9dEachMessageToItselfBesideAnEnd(t *testing.T) {
	for _, kind := range []string{"grant", "selected", "published", "reply"} {
		for _, what := range []string{"gate", "session", "install"} {
			t.Run(kind+" "+what, func(t *testing.T) {
				var no atomic.Bool
				r := newRunWorldWith(t, 9400, func(_ int, c *RoleConfig) {
					c.planner = func(p *fsservice.LogicalPlanner) sequencer.Planner { return denier9d{p, &no} }
				})
				r.readyChecked()
				if err := r.published(r.asks("first"), "first"); err != nil {
					t.Fatal(err)
				}
				a := r.nodes[roleA].r
				a.mu.Lock()
				a.clients = true // as with the client path, which transactions need: A is ready without B
				a.mu.Unlock()
				shut, open := func() {}, func() {}
				done := make(chan struct{})
				id := r.net.b.sessions[[2]int{roleA, roleB}]
				beside := func() { close(done) }
				switch what {
				case "gate":
					shut, open = r.gated9d()
					beside = func() { shut(); close(done) }
				case "session":
					beside = func() {
						go func() { a.CloseSession(id); close(done) }()
						time.Sleep(50 * time.Millisecond)
					}
				case "install":
					beside = func() {
						go func() {
							if err := a.Install(r.authority); err != nil {
								t.Error(err)
							}
							close(done)
						}()
						time.Sleep(50 * time.Millisecond)
					}
				}
				log := r.closure().published
				at := &atSelf9d{Network: log.next, self: a.local, kind: kind, beside: beside}
				log.next = at
				no.Store(kind == "reply")
				var w ownAsk
				within9c(t, "the write", func() { w = r.asks("own"); <-done; r.net.settle() })
				no.Store(false)
				if !at.met.Load() {
					t.Fatal("no such message")
				}
				was, lives := w.status(), r.sessionReady(id)
				last := r.net.carriers[roleA].LastError()
				open()
				within9c(t, "what follows", func() {
					if what == "install" {
						r.installAgain(t)
					} else if !lives {
						r.reopen()
					}
					r.net.settle()
					for n := range 3 { // the look by the clock, which the client path has
						if err := a.checkSlotHolder(func() time.Time { return time.Now().Add(time.Duration(n) * time.Second) }, time.Minute); err != nil {
							t.Error(err)
						}
						r.net.settle()
					}
				})
				s := w.status()
				t.Logf("at the end of the message %v, the session lives %v (%v); behind it %v, denied %v, the session lives %v", was.State, lives, last, s.State, s.Denied != nil, r.sessionReady(r.net.b.sessions[[2]int{roleA, roleB}]))
				if kind == "reply" {
					ctx, end := context.WithTimeout(t.Context(), 300*time.Millisecond)
					defer end()
					if _, err := w.origin.Wait(ctx, w.operation); err != nil {
						t.Errorf("who waits for the denied write waits on: %v; the session lives %v", err, r.sessionReady(id))
					}
				} else if s.State != origin.Replied || r.shows("own") == s.NoEffect {
					t.Errorf("the write has no end: %+v", s)
				}
				for n := range 2 {
					if err := r.published(r.asks(fmt.Sprint("next ", n)), fmt.Sprint("next ", n)); err != nil {
						t.Errorf("the next write: %v", err)
					}
				}
				r.create("of C")
				if !r.shows("of C") {
					t.Error("the next write of C is not shown")
				}
			})
		}
	}
}

// The session with B ends at some moment of an own write of A, as a lost connection does, again and again, and no hook is in the way. Over the
// next session each write has its end, and the session stays.
func TestReview9dSessionsThatEndWithinOwnWrites(t *testing.T) {
	r := newRunWorldWith(t, 9410, func(_ int, c *RoleConfig) { c.planner = resumingPlanner })
	r.readyChecked()
	a := r.nodes[roleA].r
	a.mu.Lock()
	a.clients = true
	a.mu.Unlock()
	rng, ends := rand.New(rand.NewPCG(9410, 1)), map[origin.State]int{}
	for n := range 15 {
		start := time.Now()
		if err := r.published(r.asks(fmt.Sprint("whole ", n)), fmt.Sprint("whole ", n)); err != nil {
			t.Fatalf("round %d: %v; the writes before ended the session at %v", n, err, ends)
		}
		took := time.Since(start)
		id := r.net.b.sessions[[2]int{roleA, roleB}]
		done := make(chan struct{})
		go func() {
			time.Sleep(time.Duration(rng.Int64N(int64(took))))
			a.CloseSession(id)
			close(done)
		}()
		var w ownAsk
		within9c(t, "the write", func() { w = r.asks(fmt.Sprint("cut ", n)); <-done; r.net.settle() })
		was := w.status().State
		ends[was]++
		r.reopen()
		if s := w.status(); w.err == nil && s.State != origin.Replied && !s.Withdrawn || !r.sessionReady(r.net.b.sessions[[2]int{roleA, roleB}]) {
			t.Fatalf("round %d: the write was at %v as the session ended, and behind the next one it is %+v; the session lives %v; A's carrier: %v", n, was, s,
				r.sessionReady(r.net.b.sessions[[2]int{roleA, roleB}]), r.net.carriers[roleA].LastError())
		}
	}
	t.Log(ends)
}

// Another authority follows on the same A, in the same process. From the end of the one to the first session of the next A has no header for itself,
// and what was made under the one ends nothing under the next.
func TestReview9dAHeaderOfTheAuthorityBefore(t *testing.T) {
	w := newLookWorld(t, 9420)
	if !w.begin() || !w.work(2) {
		t.Fatal("dark")
	}
	a := w.nodes[roleA].r
	old, err := a.ownHeader()
	if err != nil || old.Authority != a.hash {
		t.Fatalf("under the first authority: %+v, %v", old, err)
	}
	asked := 0
	none := func(when string) {
		asked++
		if h, err := a.ownHeader(); !errors.Is(err, ErrNotReady) {
			t.Errorf("%s A has the header %+v, %v", when, h, err)
		}
	}
	w.authority = w.two
	w.net.settle()
	ran := w.between(w.two, func() { none("behind the end of the roles, before the lock") })
	w.lineage = append(w.lineage, w.two)
	err = a.Install(w.two)
	w.lineage = w.lineage[:len(w.lineage)-1]
	a.before = nil
	none("before the first session")
	if err != nil || !*ran || asked != 2 {
		t.Fatalf("the second authority: %v; %v, %d", err, *ran, asked)
	}
	if !w.begin() {
		t.Fatal("dark")
	}
	w.net.settle()
	now, err := a.ownHeader()
	if err != nil || now.Authority != a.hash || now.Authority == old.Authority || now.Session == old.Session {
		t.Fatalf("under the second authority: %+v, %v", now, err)
	}
	c := w.net.carriers[roleA]
	for _, payload := range []any{record.Published{}, record.CancelReply{}, record.RequestReply{}, record.Cancel{}} {
		if err := c.handOver(ownMessage{control: &record.NormalControl{Header: old, Payload: payload}}); err != nil {
			t.Fatal(err)
		}
	}
	if err := c.handOver(ownMessage{data: []byte("no frame"), header: old}); err != nil {
		t.Fatal(err)
	}
	w.net.settle()
	if !w.sessionReady(now.Session) {
		t.Errorf("a message of the authority before ended a session: %v", c.LastError())
	}
	if err := w.published(w.asks("behind it"), "behind it"); err != nil {
		t.Error(err)
	}
	if err := a.Close(); err != nil {
		t.Log(err)
	}
	none("behind the end of the node")
}
