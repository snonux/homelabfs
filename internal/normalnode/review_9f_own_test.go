package normalnode

import (
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/fence"
	"git.buetow.org/homelabfs/internal/replication/origin"
)

// asks9f asks the origin of role for the create of name, and waits until all is quiet.
func (r *runWorld) asks9f(role int, name string) ownAsk {
	r.t.Helper()
	r.a.handsOver.Store(true)
	q, p := r.net.b.claim(role, name)
	q.Document.Internal.Intent = createIntent(p)
	r.net.mu.Lock()
	r.net.plans[q.Operation] = p
	r.net.mu.Unlock()
	o, err := r.nodes[role].r.Origin()
	if err != nil {
		r.t.Fatal(err)
	}
	_, err = o.Submit(r.t.Context(), q)
	r.net.settle()
	return ownAsk{operation: q.Operation, origin: o, err: err}
}

// reopen9f ends the session between A and role at both ends and opens the next.
func (r *runWorld) reopen9f(role int) {
	id := r.net.b.sessions[[2]int{roleA, role}]
	r.nodes[roleA].r.CloseSession(id)
	r.nodes[role].r.CloseSession(id)
	r.net.settle()
	r.net.open(roleA, role)
	r.net.settle()
}

// loses9f loses the next PUBLISHED of A to role.
func (r *runWorld) loses9f(role int) *drop9e {
	log := r.closure().published
	at := &drop9e{Network: log.next, self: r.nodes[role].r.local}
	at.lose.Store(true)
	log.next = at
	return at
}

// unanswered9f is an own write of A whose PUBLISHED was lost.
func (r *runWorld) unanswered9f(name string) ownAsk {
	r.t.Helper()
	at := r.loses9f(roleA)
	w := r.asks(name)
	if s := w.status(); at.lose.Load() || s.State != origin.Resulted {
		r.t.Fatalf("the write is %+v", s)
	}
	return w
}

// A is stopped before its origin gets the answer, or between the acceptance and PUBLISHED. Without the right to choose the origin says nothing; a
// write that is published, and whose origin has its right, may be reported. The session with B lives in each case, and nobody waits for ever.
func TestReview9fAStopBesideTheAnswer(t *testing.T) {
	for name, kinds := range map[string][]fence.Kind{"choice": {fence.OriginChoice}, "sequencer": {fence.SequencerGate}, "both": ofA} {
		for _, between := range []bool{false, true} {
			t.Run(fmt.Sprint(name, " between ", between), func(t *testing.T) {
				r := newRunWorldWith(t, 9600, func(_ int, c *RoleConfig) { withRunRights(c); c.planner = resumingPlanner })
				r.readyChecked()
				w := r.unanswered9f("own")
				a, log := r.nodes[roleA].r, r.closure().published
				if between {
					base, once := log.base, sync.Once{}
					log.base = func() uint64 { once.Do(func() { stopAll(t, a, kinds...) }); return base() }
				} else {
					stopAll(t, a, kinds...)
				}
				for range 3 {
					r.reopen()
				}
				s := w.status()
				t.Logf("%+v; %v", s, w.origin.Blocked())
				if name != "sequencer" && s.State == origin.Replied {
					t.Errorf("an origin without its right gave the write its end")
				}
				within9c(t, "the wait", func() { _, _ = w.origin.Wait(t.Context(), w.operation) })
				if _, ok := w.origin.Outcome(w.operation); ok != (s.State == origin.Replied) {
					t.Error("the outcome and the state differ")
				}
				if !r.sessionReady(r.net.b.sessions[[2]int{roleA, roleB}]) {
					t.Errorf("no session with B: %v", r.net.carriers[roleA].LastError())
				}
			})
		}
	}
}

// A's table has the answer of a write that was declined, of one over a second install of the same authority, and of several in doubt at once.
func TestReview9fTheTableHasEachAnswer(t *testing.T) {
	r := newRunWorldWith(t, 9610, func(_ int, c *RoleConfig) { c.planner = resumingPlanner })
	r.readyChecked()
	at := r.loses9f(roleA)
	w, _ := r.heldAcceptance(t, 1)
	if s, err := w.origin.Cancel(t.Context(), w.operation); err != nil {
		t.Fatal(s, err)
	}
	r.net.settle()
	if s := w.status(); at.lose.Load() || s.State != origin.Resulted {
		t.Fatalf("the declined write is %+v", s)
	}
	all := []ownAsk{w, r.unanswered9f("second"), r.unanswered9f("third")}
	if n := len(w.origin.Unanswered()); n != 3 {
		t.Fatal(n, "in doubt")
	}
	cl := r.closure()
	for _, result := range w.origin.Unanswered() {
		if a, err := cl.published.resultAt(result); a == nil || err != nil {
			t.Errorf("no answer: %v", err)
		}
	}
	k := cl.view.Selected().Slot
	k.Serial++
	for ref := range cl.framesBelow(k) {
		cl.frames.Forget(ref)
	}
	r.installAgain(t)
	if r.closure() != cl {
		t.Error("another closure")
	}
	for n, w := range all {
		s := w.status()
		if s.State != origin.Replied || s.NoEffect != (n == 0) {
			t.Errorf("write %d: %+v", n, s)
		}
	}
	if err := r.published(r.asks("next"), "next"); err != nil {
		t.Error(err)
	}
	r.carriersWell()
}

// The session with B is another one by the time that the answer, taken on the session with C, reaches A's origin: that is no fault of C's session.
func TestReview9fAnAnswerBesideANewSession(t *testing.T) {
	r := newRunWorldWith(t, 9620, func(_ int, c *RoleConfig) { c.planner = resumingPlanner })
	r.readyChecked()
	w := r.unanswered9f("own")
	log := r.closure().published
	base, once := log.base, atomic.Bool{}
	log.base = func() uint64 {
		if once.CompareAndSwap(false, true) {
			r.reopen()
		}
		return base()
	}
	a, id := r.nodes[roleA].r, r.net.b.sessions[[2]int{roleA, roleC}]
	if err := a.resumeOrigin(t.Context(), id); err != nil {
		t.Errorf("this ends the session with C: %v", err)
	}
	once.Store(true) // the hook waits for all to be quiet, so it may not run in a session's own step
	r.reopen()
	if s := w.status(); s.State != origin.Replied {
		t.Errorf("the write is %+v", s)
	}
}

// PUBLISHED of a write of each node is lost, and all nodes agree on a start above it. Also in the second life, whose generations have a base.
func TestReview9fAStartAboveEachNodesWrite(t *testing.T) {
	startAboveEachNodesWrite(t, newBelowWorld(t, 9630, 24))
}

// The same with both keys: A keeps the three answers for as long as they are awaited, and all behind them, and lets them go then.
func TestAnAwaitedAnswerStays(t *testing.T) {
	startAboveEachNodesWrite(t, newNamedWorld(t, 9631, 24, 200))
}

func startAboveEachNodesWrite(t *testing.T, w *cutWorld) {
	edit := w.edit
	w.edit = func(m int, s *startsConfig) { edit(m, s); s.frames = 1 }
	for life := range 2 {
		w.serveBelow(life + 1)
		var all [roles]ownAsk
		cl := w.closure()
		for _, role := range []int{roleB, roleC, roleA} {
			at := w.loses9f(role)
			all[role] = w.asks9f(role, fmt.Sprintf("life %d of %d", life, role))
			if s := all[role].status(); at.lose.Load() || s.State != origin.Resulted {
				t.Fatalf("life %d: the write of node %d is %+v, %v", life, role, s, all[role].err)
			}
		}
		next := cl.view.Selected().Slot
		next.Serial++
		w.known(4)
		for range 3 { // a start that comes before A heard that all agree on the last one leaves the frames to the next
			w.known(4)
			for end := time.Now().Add(time.Second); len(cl.framesBelow(next)) > 2 && time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
			}
			if len(cl.framesBelow(next)) <= 2 {
				break
			}
		}
		for role, ask := range all {
			for _, result := range ask.origin.Unanswered() {
				if _, held := cl.frames.Frame(result); held {
					t.Errorf("A still has the result of node %d", role)
				}
			}
		}
		agreed, _ := w.stores[roleA].Agreed()
		t.Logf("life %d: base %d, slot %d, start %d, %d frames left", life, cl.published.generations(), next.Serial-1, agreed.Serial, len(cl.framesBelow(next)))
		for range 2 {
			w.reopen9f(roleC)
			w.reopen9f(roleB)
		}
		for role, ask := range all {
			if s := ask.status(); s.State != origin.Replied {
				t.Errorf("life %d: the write of node %d is %+v; %v", life, role, s, w.net.carriers[roleA].LastError())
			}
		}
		for _, role := range []int{roleB, roleC} {
			if !w.sessionReady(w.net.b.sessions[[2]int{roleA, role}]) {
				t.Errorf("life %d: no session with node %d: %v", life, role, w.net.carriers[roleA].LastError())
			}
		}
		if w.authority.NamesObjects() {
			left := func() int { return len(cl.published.serials) }
			if cl.published.complete(next.Serial-1) == nil {
				t.Errorf("life %d: the last awaited answer went", life)
			}
			w.known(4)
			w.until("the end of the answers that all have", func() bool { return left() < 12 && cl.published.PublishedBelow() > next.Serial })
			t.Logf("life %d: %d answers left", life, left())
		}
		if life == 0 {
			w.stop2()
			w.cut(true)
			w.recovered()
			w.stop()
		}
	}
}

// Resumes on the sessions with B and C beside own writes, new sessions with B and lost answers: nothing stands still, and each write has its one end.
func TestReview9fResumesBesideWrites(t *testing.T) {
	r := newRunWorldWith(t, 9640, func(_ int, c *RoleConfig) { withRunRights(c); c.planner = resumingPlanner })
	r.readyChecked()
	a := r.nodes[roleA].r
	var ids [2]atomic.Value // of the sessions with C and B now
	ids[0].Store(r.net.b.sessions[[2]int{roleA, roleC}])
	ids[1].Store(r.net.b.sessions[[2]int{roleA, roleB}])
	stop := make(chan struct{})
	var wg sync.WaitGroup
	var bad, ran atomic.Int64
	for k := range 4 {
		wg.Go(func() {
			for {
				select {
				case <-stop:
					return
				default:
				}
				if err := a.resumeOrigin(t.Context(), ids[k%2].Load().(record.UUID)); err != nil {
					if !errors.Is(err, origin.ErrRefused) || bad.Add(1) == 1 {
						t.Logf("a resume: %v", err)
					}
				}
				ran.Add(1)
				time.Sleep(50 * time.Microsecond)
			}
		})
	}
	within9c(t, "the writes", func() {
		for n := range 40 {
			at := r.loses9f(roleA)
			w := r.asks(fmt.Sprint("own ", n))
			if n%4 == 3 {
				r.reopen()
				ids[1].Store(r.net.b.sessions[[2]int{roleA, roleB}])
			}
			for end := time.Now().Add(3 * time.Second); w.status().State != origin.Replied && time.Now().Before(end); time.Sleep(time.Millisecond) {
			}
			if s := w.status(); s.State != origin.Replied {
				t.Errorf("write %d: %+v", n, s)
			}
			r.closure().published.next = at.Network
		}
	})
	close(stop)
	wg.Wait()
	t.Logf("%d resumes, %d refused", ran.Load(), bad.Load())
}
