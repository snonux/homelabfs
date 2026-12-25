package participant

// Review of T6 slice 6i-4 with C80 (be944be7): the takeover session at the node. "Shows" in a name: it passes
// while its finding is open. See REVIEW-ad5-t6-5.md, part 19.

import (
	"context"
	"errors"
	"math/rand/v2"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// slowEtcd answers a look only once let is closed, or with obeys once the look is given up.
type slowEtcd struct {
	*reservedAll
	looks atomic.Int64
	came  chan struct{} // gets one for each look
	let   chan struct{}
	obeys bool
}

func (e *slowEtcd) GetAttempt(ctx context.Context, id fsapi.UUID) (coord.AttemptRecord, error) {
	e.looks.Add(1)
	e.came <- struct{}{}
	if e.obeys {
		<-ctx.Done()
	} else {
		<-e.let
	}
	return e.reservedAll.GetAttempt(ctx, id)
}

// servers counts the goroutines of sessions.
func servers() int {
	buf := make([]byte, 4<<20)
	n := 0
	for g := range strings.SplitSeq(string(buf[:runtime.Stack(buf, true)]), "\n\n") {
		if strings.Contains(g, "participant.(*Sessions).") || strings.Contains(g, "participant.(*session).") {
			n++
		}
	}
	return n
}

// Finding 80. The controller sends a header with a wrong closure and hangs up. The door finds the closure wrong,
// but the end of the session was heard first, and only the first cause counts: Serve returns nil, and there is
// neither an event nor a line in the log. The same message without the hanging up ends as it should.
func TestReviewT66i4ShowsAWrongClosureThatIsHiddenByTheEnd(t *testing.T) {
	for _, hangsUp := range []bool{false, true} {
		etcd := &slowEtcd{reservedAll: nine(), came: make(chan struct{}, 1), let: make(chan struct{}), obeys: hangsUp}
		_, _, door := asked(t, etcd.reservedAll)
		door.askers.etcd = etcd
		door.askers.last, door.limit = time.Hour, 100*time.Hour // the last words of the look are waited for
		s, w := sessionsOf(t, door)
		r := under(t, requestTo(t, StepGate, launch(nodeA, life1)))
		r.Closure = id(0x77)
		c := dialled(t, s, controller)
		c.in <- c.message(r)
		<-etcd.came
		if hangsUp {
			_ = c.Close() // which ends the look, and etcd's word comes behind it
		} else {
			close(etcd.let)
		}
		err := c.over(t)
		if !hangsUp {
			if !errors.Is(err, ErrProtocol) || w.count() != 1 {
				t.Fatalf("%v, %d events", err, w.count())
			}
			continue
		}
		if err != nil || w.count() != 0 || w.lines()[0] != "" {
			t.Fatalf("CURED? %v, %d events, log %q: turn this test round", err, w.count(), w.lines())
		}
	}
}

// lateBad has a reply that cannot be sent, and then a bad message that was read already.
type lateBad struct{ *fakeCarrier }

func (c lateBad) Receive(ctx context.Context) (record.NormalControl, error) {
	select {
	case m := <-c.in:
		return m, nil
	case <-ctx.Done(): // the reply is lost, and this message came in just then
	}
	_, err := record.DecodeControl([]byte("HFSNCTL"))
	return record.NormalControl{}, err
}

// Finding 80 again: a reply that cannot be sent hides the bad message that is read beside it.
func TestReviewT66i4ShowsABadMessageBehindALostReply(t *testing.T) {
	_, _, door := behindDoor(t, noEmergency)
	s, w := sessionsOf(t, door)
	c := &fakeCarrier{Ends: Ends{Cluster: cluster, Self: launch(nodeA, life1), Peer: controller, Session: id(4)}, in: make(chan record.NormalControl), done: make(chan struct{}), ended: make(chan error, 1), refuse: errors.New("lost")}
	go func() { c.ended <- s.Serve(t.Context(), c.Ends, lateBad{c}) }()
	c.in <- c.message(under(t, requestTo(t, StepGate, c.Self)))
	if err := c.over(t); !errors.Is(err, c.refuse) || errors.Is(err, ErrProtocol) || w.count() != 0 {
		t.Fatalf("CURED? %v, %d events: turn this test round", err, w.count())
	}
}

// Finding 82. A launch is what the peer's greeting claims, and the log counts by launch. A node without any right
// that comes back under 256 names has all the lines of a minute, and what the true controller is told is in no log.
func TestReviewT66i4ShowsOneNodeThatTakesTheWholeLog(t *testing.T) {
	_, _, door := behindDoor(t, noEmergency)
	s, w := sessionsOf(t, door)
	r := under(t, requestTo(t, StepGate, launch(nodeA, life1)))
	for n := range maxSaid {
		c := dialled(t, s, record.Launch{Node: id(nodeC), Incarnation: record.UUID{1: byte(n >> 8), 2: byte(n), 6: 0x40, 8: 0x80}})
		if body := c.refused(t, r); body.Name() != "PERSON(refused)" {
			t.Fatal(body.Name())
		}
		_ = c.Close()
	}
	leave, err := door.place.enter(r.Key)
	if err != nil {
		t.Fatal(err)
	}
	defer leave()
	if body := dialled(t, s, controller).refused(t, r); body.Name() != "BUSY" {
		t.Fatal(body.Name())
	}
	if l := w.lines(); len(l) != maxSaid || strings.Contains(l[len(l)-1], "BUSY") {
		t.Fatalf("CURED? %d lines, the last %q: turn this test round", len(l), l[len(l)-1])
	}
}

// Finding 83. The first ask of an attempt has a wrong closure. The node shows an attempt that was asked and has
// no refusal, which is what it shows after an answer.
func TestReviewT66i4ShowsAWrongClosureThatLooksAnswered(t *testing.T) {
	_, d, door := behindDoor(t, noEmergency)
	s, _ := sessionsOf(t, door)
	r := under(t, requestTo(t, StepGate, launch(nodeA, life1)))
	r.Closure = id(0x77)
	clear(door.asked.by) // of the helper's own ask
	c := dialled(t, s, controller)
	c.in <- c.message(r)
	if err := c.over(t); !errors.Is(err, ErrProtocol) {
		t.Fatal(err)
	}
	a, there := door.Asked()[r.Key.Attempt]
	if kept(d, StepGate) != nil {
		t.Fatal("it was answered")
	}
	if !there || a.Refused != nil || a.Last.IsZero() {
		t.Fatalf("CURED? %v, %+v: turn this test round", there, a)
	}
}

// The right is asked for each message, not once for the session: the controller of attempt 40 asks about 41,
// which is another's, between two asks of its own, and as another launch of its node.
func TestReviewT66i4TheRightOfEachMessage(t *testing.T) {
	etcd, _, _, door := contested(t)
	s, w := sessionsOf(t, door)
	self, one, two := launch(nodeA, life1), launch(nodeB, life1), launch(nodeC, life1)
	etcd.reserve(t, id(41), two)
	mine := under(t, attemptAt(t, 40, StepGate, self, etcd.reserve(t, id(40), one)))
	his := under(t, attemptAt(t, 41, StepGate, self, 2))
	owner := dialled(t, s, two)
	if name := owner.refused(t, his).Name(); name != "NEVER(not-reserved)" { // his attempt is known here now
		t.Fatal(name)
	}
	c := dialled(t, s, one)
	for range 3 {
		if _, ok := c.asked(t, mine).(record.StepAnswer); !ok {
			t.Fatal("no answer")
		}
		if body := c.refused(t, his); body.Name() != "PERSON(refused)" || body.Detail != "" {
			t.Fatalf("%+v", body)
		}
	}
	etcd.mu.Lock()
	etcd.away = true
	etcd.mu.Unlock()
	if body := c.refused(t, his); body.Name() != "NOT_YET(not-shown)" || body.Detail != "" { // though it is known in RAM
		t.Fatalf("%+v", body)
	}
	m := c.message(mine)
	m.Header.Sender = launch(nodeB, life2)
	c.in <- m
	if err := c.over(t); !errors.Is(err, ErrProtocol) || w.count() != 1 {
		t.Fatalf("%v, %d events", err, w.count())
	}
}

// What one asker costs: it opens a session, sends all the asks that it may, and comes again on the next one, 60
// times, while the step or the look that it began hangs. One look and one step at a time, and nothing of a
// session that has ended is left but these.
func TestReviewT66i4ManySessionsOfOneAsker(t *testing.T) {
	for _, right := range []bool{true, false} {
		etcd := &slowEtcd{reservedAll: nine(), came: make(chan struct{}, 1000), let: make(chan struct{})}
		root, _, door := asked(t, etcd.reservedAll)
		s, w := sessionsOf(t, door)
		r := under(t, requestTo(t, StepGate, launch(nodeA, life1)))
		from, let := controller, make(chan struct{})
		if right {
			if err := door.askers.right(t.Context(), from, r.Key.Attempt); err != nil {
				t.Fatal(err)
			}
			hangs := make(chan struct{})
			var once sync.Once
			root.set(func(int, string, string) error { once.Do(func() { close(hangs); <-let }); return nil })
			first := dialled(t, s, from)
			first.in <- first.message(r)
			<-hangs
			_ = first.Close()
			if err := first.over(t); err != nil {
				t.Fatal(err)
			}
		} else {
			from = launch(nodeC, life1)
			door.askers.etcd = etcd
		}
		for n := range 60 {
			c := dialled(t, s, from)
			for range maxOpenAsks {
				c.in <- c.message(r)
			}
			if right {
				for range maxOpenAsks {
					if back := (<-c.out).Payload.(record.StepRefusal); back.Name() != "BUSY" {
						t.Fatal(back.Name())
					}
				}
			}
			_ = c.Close()
			if err := c.over(t); errors.Is(err, ErrProtocol) { // or a reply that came too late for it
				t.Fatalf("session %d: %v", n, err)
			}
		}
		if n := servers(); n != 0 {
			t.Fatalf("right %v: %d goroutines of sessions that have ended", right, n)
		}
		for end := time.Now().Add(patience); steppers() > 1; time.Sleep(time.Millisecond) {
			if time.Now().After(end) {
				t.Fatalf("right %v: %d goroutines behind the door", right, steppers())
			}
		}
		if n := etcd.looks.Load(); right && n != 0 || !right && n != 1 {
			t.Fatalf("right %v: %d looks", right, n)
		}
		if w.count() != 0 {
			t.Fatal(w.events)
		}
		close(let)
		close(etcd.let)
		noSteppers(t)
	}
}

// Sessions end at any time, by the asker, by a bad message or with the daemon, beside steps, installs of both
// ways and each other, 40 lives. Two controllers and one without a right have two sessions at once each, and all
// use the same names for their asks. Each reply is one to an open ask of that very session; nothing is sent once
// Serve has returned; each bad message is told; and at the end no goroutine, no place and no mark is left.
func TestReviewT66i4SessionsThatEndAtAnyTime(t *testing.T) {
	var answers, refusals, bad, installs atomic.Int64
	for seed := range uint64(40) {
		etcd, root, _, door := contested(t)
		root.set(func(n int, _, _ string) error { time.Sleep(time.Duration(n%4) * 50 * time.Microsecond); return nil })
		s, w := sessionsOf(t, door)
		self := launch(nodeA, life1)
		askers := []record.Launch{launch(nodeB, life1), launch(nodeC, life1), launch(nodeC, life2)}
		counters := []uint64{etcd.reserve(t, id(40), askers[0]), etcd.reserve(t, id(41), askers[1])}
		ctx, end := context.WithCancel(t.Context())
		var opens sync.Mutex
		var nextID byte
		type ended struct {
			c *fakeCarrier
			n int
		}
		var gone []ended
		var told atomic.Int64
		open := func(peer record.Launch) *fakeCarrier {
			opens.Lock()
			defer opens.Unlock()
			nextID++
			c := &fakeCarrier{Ends: Ends{Cluster: cluster, Session: record.UUID{6: 0x40, 8: 0x80, 15: nextID}, Self: self, Peer: peer},
				in: make(chan record.NormalControl), bad: make(chan error), out: make(chan record.NormalControl, 16), done: make(chan struct{}), ended: make(chan error, 1)}
			go func() {
				err := s.Serve(ctx, c.Ends, c)
				opens.Lock()
				gone = append(gone, ended{c, len(c.out)})
				opens.Unlock()
				c.ended <- err
			}()
			return c
		}
		var all, installers sync.WaitGroup
		for i, from := range askers {
			var requests []Request
			for _, step := range fourSteps {
				requests = append(requests, under(t, attemptAt(t, byte(40+min(i, 1)), step, self, counters[min(i, 1)])))
			}
			for twin := range uint64(2) {
				rng := rand.New(rand.NewPCG(seed, uint64(i)<<8|twin))
				all.Go(func() {
					for range 5 {
						c := open(from)
						waits := map[record.UUID]record.NormalControl{}
						send := func(m record.NormalControl) bool {
							select {
							case c.in <- m:
								return true
							case <-c.done:
								return false
							}
						}
						for range 1 + rng.IntN(maxOpenAsks-1) {
							m := c.message(requests[rng.IntN(4)])
							if send(m) {
								waits[m.Payload.(record.StepAsk).Ask] = m
							}
						}
						hurry, wrong := rng.IntN(3) == 0, false
						if rng.IntN(4) == 0 {
							m := c.message(requests[0])
							m.Header.Session = id(0x44)
							if wrong = send(m); wrong {
								bad.Add(1)
							}
						}
						for len(waits) > 0 && !hurry && !wrong {
							select {
							case back := <-c.out:
								var name record.UUID
								switch p := back.Payload.(type) {
								case record.StepAnswer:
									if name = p.Ask; i == 2 {
										t.Error("one without the right gets an answer")
									}
									answers.Add(1)
								case record.StepRefusal:
									if name = p.Ask; i == 2 && (p.Name() != "PERSON(refused)" && p.Name() != "NOT_YET(not-shown)" || p.Detail != "" || p.Waiting != 0) {
										t.Errorf("one without the right is told %+v", p)
									}
									refusals.Add(1)
								}
								m, ok := waits[name]
								if err := record.CheckStepReply(m, back); !ok || err != nil {
									t.Errorf("seed %d: a reply to no open ask of this session: %v", seed, err)
								}
								delete(waits, name)
							case <-c.done:
								hurry = true
							}
						}
						if !wrong {
							_ = c.Close()
						}
						select {
						case err := <-c.ended:
							if errors.Is(err, ErrProtocol) != wrong {
								t.Errorf("seed %d: a bad message %v, and %v", seed, wrong, err)
							}
							if wrong {
								told.Add(1)
							}
						case <-time.After(patience):
							t.Error("Serve does not end")
						}
					}
				})
			}
		}
		stop := make(chan struct{})
		for _, way := range []struct {
			shut   func(record.Hash) (func(bool), error)
			giveUp func(record.Hash)
		}{{door.Shut, door.GiveUp}, {door.ShutOwn, door.GiveUpOwn}} {
			installers.Go(func() {
				defer way.giveUp(record.Hash{1})
				for {
					select {
					case <-stop:
						return
					case <-time.After(200 * time.Microsecond):
					}
					if done, err := way.shut(record.Hash{1}); err == nil {
						done(false)
						installs.Add(1)
					}
				}
			})
		}
		if seed%4 == 0 { // the daemon ends in the middle
			if err := door.End(); err != nil {
				t.Fatal(err)
			}
		}
		all.Wait()
		close(stop)
		installers.Wait()
		end()
		door.ended(t)
		noSteppers(t)
		if n := servers(); n != 0 {
			t.Fatalf("seed %d: %d goroutines of sessions", seed, n)
		}
		door.place.Lock()
		left, taken := len(door.place.marks), !door.place.since.IsZero()
		door.place.Unlock()
		if left != 0 || taken || w.count() != int(told.Load()) {
			t.Fatalf("seed %d: %d marks, taken %v, %d events for %d bad messages", seed, left, taken, w.count(), told.Load())
		}
		opens.Lock()
		for _, g := range gone {
			if len(g.c.out) > g.n {
				t.Fatalf("seed %d: a reply after the end of Serve", seed)
			}
		}
		opens.Unlock()
	}
	t.Logf("%d answers, %d refusals, %d bad messages, %d turns of installs", answers.Load(), refusals.Load(), bad.Load(), installs.Load())
	if answers.Load() == 0 || refusals.Load() == 0 || bad.Load() == 0 || installs.Load() == 0 {
		t.Fatal("none of a kind")
	}
}

// The marks of the two ways against a model of them, 400 lives of 200 moves (C80): what the one does to its mark
// touches the other's only by an install that succeeds, which takes all. One that nobody repeats goes by its time.
func TestReviewT66i4TheTwoWaysAgainstAModel(t *testing.T) {
	kept := 0
	for seed := range uint64(400) {
		rng := rand.New(rand.NewPCG(seed, 6400))
		door := &Door{}
		p := &door.place
		p.marks, p.markFor = map[waiter]mark{}, time.Hour
		key := requestTo(t, StepGate, launch(nodeA, life1)).Key
		waits := map[waiter]bool{}
		for move := range 200 {
			w := waiter{record.Hash{byte(1 + rng.IntN(2))}, rng.IntN(2) == 0}
			shut, giveUp := door.Shut, door.GiveUp
			if w.own {
				shut, giveUp = door.ShutOwn, door.GiveUpOwn
			}
			switch rng.IntN(6) {
			case 0, 1: // it comes beside a step, or finds that it is kept out by a mark
				leave, err := p.enter(key)
				if (err == nil) != (len(waits) == 0) {
					t.Fatalf("seed %d, move %d: %v beside %v", seed, move, err, waits)
				}
				if err != nil {
					kept++
					continue
				}
				if _, err := shut(w.by); !errors.Is(err, ErrAsked) {
					t.Fatal(err)
				}
				waits[w] = true
				if other := (waiter{w.by, !w.own}); rng.IntN(2) == 0 {
					if _, err := shutBy(door, other); !errors.Is(err, ErrAsked) {
						t.Fatal(err)
					}
					waits[other] = true
				}
				leave()
			case 2:
				done, err := shut(w.by)
				if err != nil {
					t.Fatal(err)
				}
				delete(waits, w)
				in := rng.IntN(8) == 0
				if done(in); in {
					clear(waits)
				}
			case 3, 4:
				giveUp(w.by)
				delete(waits, w)
			case 5:
				if m, ok := p.marks[w]; ok {
					m.until = time.Now()
					p.marks[w] = m
					if leave, err := p.enter(key); err == nil {
						leave()
					}
					delete(waits, w)
				}
			}
			for w := range waits {
				if _, ok := p.marks[w]; !ok {
					t.Fatalf("seed %d, move %d: the mark %v is lost", seed, move, w)
				}
			}
		}
	}
	if kept == 0 {
		t.Fatal("no mark kept anybody out")
	}
}

func shutBy(d *Door, w waiter) (func(bool), error) {
	if w.own {
		return d.ShutOwn(w.by)
	}
	return d.Shut(w.by)
}
