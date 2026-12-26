package participant

// The takeover session at the node over a fake carrier (T6 slice 6i-4, task ad5;
// docs/spec/Takeover/16-the-steps-at-a-serving-node.md, "The session at the node").

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"reflect"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/fence"
	"git.buetow.org/homelabfs/internal/recovery/promise"
	"git.buetow.org/homelabfs/internal/secevent"
	"git.buetow.org/homelabfs/internal/transport"
)

var _ Carrier = (*transport.TakeoverSession)(nil)

// fakeCarrier is both ends of a session. What the node sends goes through the codec.
type fakeCarrier struct {
	Ends
	in     chan record.NormalControl
	bad    chan error // of Receive
	out    chan record.NormalControl
	done   chan struct{}
	once   sync.Once
	refuse error      // of Send
	ended  chan error // of Serve
	asks   byte
}

func (c *fakeCarrier) Receive(ctx context.Context) (record.NormalControl, error) {
	select {
	case m := <-c.in:
		return m, nil
	case err := <-c.bad:
		return record.NormalControl{}, err
	case <-c.done:
		return record.NormalControl{}, errors.New("closed")
	case <-ctx.Done():
		return record.NormalControl{}, ctx.Err()
	}
}

func (c *fakeCarrier) Send(ctx context.Context, authority record.Hash, closure record.UUID, payload any) error {
	if c.refuse != nil {
		return c.refuse
	}
	b, err := record.EncodeControl(record.NormalControl{Header: record.ControlHeader{Authority: authority, Closure: closure, Sender: c.Self, Receiver: c.Peer, Session: c.Session}, Payload: payload})
	if err != nil {
		return err
	}
	m, err := record.DecodeControl(b)
	if err != nil {
		return err
	}
	select {
	case c.out <- m:
		return nil
	case <-c.done:
		return errors.New("closed")
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (c *fakeCarrier) Done() <-chan struct{} { return c.done }
func (c *fakeCarrier) Close() error          { c.once.Do(func() { close(c.done) }); return nil }

// message is r as peer sends it, under a fresh Ask.
func (c *fakeCarrier) message(r Request) record.NormalControl {
	c.asks++
	ask := askOf(r)
	ask.Ask = id(c.asks)
	return record.NormalControl{Header: record.ControlHeader{Authority: r.Closes[0].Predecessor, Closure: r.Closure, Sender: c.Peer, Receiver: c.Self, Session: c.Session}, Payload: ask}
}

// got is the next reply, which the asker takes as one to m.
func (c *fakeCarrier) got(t testing.TB, m record.NormalControl) any {
	t.Helper()
	select {
	case back := <-c.out:
		if err := record.CheckStepReply(m, back); err != nil {
			t.Fatalf("%v: %+v", err, back)
		}
		return back.Payload
	case err := <-c.ended:
		t.Fatalf("the session ended: %v", err)
	case <-time.After(patience):
		t.Fatal("no reply")
	}
	return nil
}

func (c *fakeCarrier) asked(t testing.TB, r Request) any {
	t.Helper()
	m := c.message(r)
	c.in <- m
	return c.got(t, m)
}

func (c *fakeCarrier) refused(t testing.TB, r Request) record.StepRefusal {
	t.Helper()
	body, ok := c.asked(t, r).(record.StepRefusal)
	if !ok {
		t.Fatal("an answer")
	}
	return body
}

// over waits for the end of Serve.
func (c *fakeCarrier) over(t testing.TB) error {
	t.Helper()
	select {
	case err := <-c.ended:
		select {
		case <-c.done:
		default:
			t.Fatal("the session is still open")
		}
		return err
	case <-time.After(patience):
		t.Fatal("Serve does not end")
	}
	return nil
}

type told struct {
	mu     sync.Mutex
	log    bytes.Buffer
	events []secevent.Event
}

func (w *told) Write(b []byte) (int, error) { w.mu.Lock(); defer w.mu.Unlock(); return w.log.Write(b) }
func (w *told) lines() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return strings.Split(strings.TrimSpace(w.log.String()), "\n")
}
func (w *told) count() int { w.mu.Lock(); defer w.mu.Unlock(); return len(w.events) }

func sessionsOf(t testing.TB, door *Door) (*Sessions, *told) {
	t.Helper()
	w := &told{}
	s, err := NewSessions(door, slog.New(slog.NewTextHandler(w, nil)), func(e secevent.Event) { w.mu.Lock(); defer w.mu.Unlock(); w.events = append(w.events, e) })
	if err != nil {
		t.Fatal(err)
	}
	return s, w
}

var sessionIDs byte

// dialled is a session that peer opened to launch A1, and that the node serves.
func dialled(t testing.TB, s *Sessions, peer record.Launch) *fakeCarrier {
	t.Helper()
	sessionIDs++
	c := &fakeCarrier{Ends: Ends{Cluster: cluster, Session: record.UUID{6: 0x40, 8: 0x80, 14: 1, 15: sessionIDs}, Self: launch(nodeA, life1), Peer: peer},
		in: make(chan record.NormalControl), bad: make(chan error), out: make(chan record.NormalControl, 16), done: make(chan struct{}), ended: make(chan error, 1)}
	go func() { c.ended <- s.Serve(t.Context(), c.Ends, c) }()
	t.Cleanup(func() { _ = c.Close() })
	return c
}

// under is r with the closure of its first predecessor, as a controller sends it.
func under(t testing.TB, r Request) Request {
	t.Helper()
	for _, v := range []byte{0x20, 0x30} {
		if hashOf(t, authority(v)) == r.Closes[0].Predecessor {
			r.Closure = authority(v).Closure
		}
	}
	return r
}

func TestTheCodecTakesNoHeaderWithoutAClosure(t *testing.T) {
	c := &fakeCarrier{Ends: Ends{Self: launch(nodeA, life1), Peer: controller, Session: id(4)}}
	if _, err := record.EncodeControl(c.message(requestTo(t, StepGate, c.Self))); err == nil {
		t.Fatal("it does")
	}
}

func TestSessionsNeedADoorAndALog(t *testing.T) {
	_, _, door := behindDoor(t, noEmergency)
	for _, c := range []struct {
		door *Door
		log  *slog.Logger
	}{{nil, slog.New(slog.DiscardHandler)}, {door, nil}} {
		if _, err := NewSessions(c.door, c.log, nil); !errors.Is(err, ErrInvalid) {
			t.Fatal(err)
		}
	}
}

// The four steps, each asked again on the same session and on the next one, and each reply lost once: the
// answer is stored before it is sent, and every repeat gets the same bytes and stops nothing more.
func TestASessionBringsTheAnswers(t *testing.T) {
	root, _, door := behindDoor(t, noEmergency)
	s, w := sessionsOf(t, door)
	for _, step := range fourSteps {
		r := under(t, requestTo(t, step, launch(nodeA, life1)))
		lost := dialled(t, s, controller)
		lost.refuse = errors.New("the reply is lost")
		lost.in <- lost.message(r)
		if err := lost.over(t); !errors.Is(err, lost.refuse) || errors.Is(err, ErrProtocol) {
			t.Fatal(err)
		}
		calls := root.n
		var first []byte
		for range 2 {
			c := dialled(t, s, controller)
			for range 2 {
				got, ok := c.asked(t, r).(record.StepAnswer)
				if !ok {
					t.Fatalf("step %d: no answer", step)
				}
				a, _, err := ReadResponse(r, Response{By: c.Self, Answer: got.Answer})
				if err != nil || a.Results[0].Outcome != Done || first != nil && !bytes.Equal(first, got.Answer) {
					t.Fatalf("step %d: %+v, %v", step, a, err)
				}
				first = got.Answer
			}
			_ = c.Close()
			if err := c.over(t); err != nil {
				t.Fatalf("the other end closed it: %v", err)
			}
		}
		if root.n != calls {
			t.Fatalf("step %d: a repeat wrote", step)
		}
	}
	if w.count() != 0 || w.lines()[0] != "" {
		t.Fatalf("%d events, %q", w.count(), w.lines())
	}
}

// While a step runs, a second ask gets its BUSY at once, and the end of the session ends the wait. Whoever asked
// may use its bytes again (C77), and the answer that is complete when the disk returns is for the repeat.
func TestASessionReadsWhileAStepRuns(t *testing.T) {
	root, _, door := behindDoor(t, noEmergency)
	s, _ := sessionsOf(t, door)
	r := under(t, requestTo(t, StepPromise, launch(nodeA, life1)))
	hangs, let := make(chan struct{}), make(chan struct{})
	var once sync.Once
	root.set(func(int, string, string) error { once.Do(func() { close(hangs); <-let }); return nil })
	c := dialled(t, s, controller)
	first := c.message(r)
	c.in <- first
	<-hangs
	for range 3 {
		if body := c.refused(t, under(t, requestTo(t, StepGate, launch(nodeA, life1)))); body.Name() != "BUSY" || !strings.Contains(body.Detail, "step 33") {
			t.Fatalf("%+v", body)
		}
	}
	began := time.Now()
	_ = c.Close()
	if err := c.over(t); err != nil {
		t.Fatal(err)
	}
	if time.Since(began) > patience/2 {
		t.Fatal("it waited for the disk")
	}
	for _, x := range first.Payload.(record.StepAsk).Closes {
		clear(x.Promise)
	}
	close(let)
	door.ended(t)
	next := dialled(t, s, controller)
	if _, ok := next.asked(t, under(t, requestTo(t, StepPromise, launch(nodeA, life1)))).(record.StepAnswer); !ok {
		t.Fatal("the repeat has no answer")
	}
}

// What no controller sends ends the session with one security event, and nothing was looked at.
func TestWhatNoControllerSends(t *testing.T) {
	r := requestTo(t, StepGate, launch(nodeA, life1))
	edit := func(f func(*record.NormalControl)) func(*testing.T, *fakeCarrier) {
		return func(t *testing.T, c *fakeCarrier) {
			m := c.message(under(t, r))
			f(&m)
			c.in <- m
		}
	}
	ask := func(f func(*record.StepAsk)) func(*testing.T, *fakeCarrier) {
		return edit(func(m *record.NormalControl) { a := m.Payload.(record.StepAsk); f(&a); m.Payload = a })
	}
	for name, sends := range map[string]func(*testing.T, *fakeCarrier){
		"an answer":           edit(func(m *record.NormalControl) { m.Payload = record.StepAnswer{Ask: id(1)} }),
		"a refusal":           edit(func(m *record.NormalControl) { m.Payload = record.StepRefusal{Ask: id(1)} }),
		"nothing":             edit(func(m *record.NormalControl) { m.Payload = nil }),
		"to another launch":   edit(func(m *record.NormalControl) { m.Header.Receiver = launch(nodeA, life2) }),
		"of another launch":   edit(func(m *record.NormalControl) { m.Header.Sender = launch(nodeB, life2) }),
		"of another session":  edit(func(m *record.NormalControl) { m.Header.Session = id(0x44) }),
		"without a closure":   edit(func(m *record.NormalControl) { m.Header.Closure = record.UUID{} }),
		"another authority":   edit(func(m *record.NormalControl) { m.Header.Authority = r.Closes[1].Predecessor }),
		"no predecessor":      ask(func(a *record.StepAsk) { a.Closes = nil }),
		"no attempt":          ask(func(a *record.StepAsk) { a.Attempt = record.UUID{} }),
		"an unknown step":     ask(func(a *record.StepAsk) { a.Step = 21 }),
		"trigger PARTNER":     ask(func(a *record.StepAsk) { a.Trigger = 2 }),
		"a promise at D3":     ask(func(a *record.StepAsk) { a.Closes[0].Promise = []byte{1} }),
		"no promise at C1":    ask(func(a *record.StepAsk) { a.Step = StepPromise }),
		"a predecessor twice": ask(func(a *record.StepAsk) { a.Closes[1] = a.Closes[0] }),
		"a body that does not decode": func(_ *testing.T, c *fakeCarrier) {
			_, err := record.DecodeControl([]byte("HFSNCTL"))
			c.bad <- err
		},
	} {
		etcd := nine()
		root, d, door := asked(t, etcd)
		s, w := sessionsOf(t, door)
		c, calls := dialled(t, s, controller), root.n
		sends(t, c)
		if err := c.over(t); !errors.Is(err, ErrProtocol) {
			t.Fatalf("%s: %v", name, err)
		}
		if len(c.out) != 0 || root.n != calls || len(etcd.reads) != 0 || d.closed() != 0 {
			t.Fatalf("%s: %d replies, %d reads", name, len(c.out), len(etcd.reads))
		}
		if w.count() != 1 || w.events[0].Reason != secevent.TakeoverAskRefused || w.events[0].Peer != controller.Node || w.events[0].PeerIncarnation != controller.Incarnation || w.events[0].Cluster != cluster {
			t.Fatalf("%s: %+v", name, w.events)
		}
	}
}

// An error of the connection is no message, so there is no event for it. The end of the node is none either.
func TestASessionThatBreaks(t *testing.T) {
	_, _, door := behindDoor(t, noEmergency)
	s, w := sessionsOf(t, door)
	c, broken := dialled(t, s, controller), errors.New("connection reset")
	c.bad <- broken
	if err := c.over(t); !errors.Is(err, broken) || errors.Is(err, ErrProtocol) {
		t.Fatal(err)
	}
	ctx, end := context.WithCancel(t.Context())
	c = &fakeCarrier{Ends: c.Ends, done: make(chan struct{}), ended: make(chan error, 1)}
	go func() { c.ended <- s.Serve(ctx, c.Ends, c) }()
	end()
	if err := c.over(t); !errors.Is(err, context.Canceled) || w.count() != 0 {
		t.Fatal(err, w.count())
	}
}

// An ask that has no reply yet comes again under its own name, or more of them than a controller has at once:
// the session ends, and the step that runs goes on to its end.
func TestTooManyAsksWithoutAReply(t *testing.T) {
	for _, twice := range []bool{true, false} {
		root, _, door := behindDoor(t, noEmergency)
		s, w := sessionsOf(t, door)
		hangs, let := make(chan struct{}), make(chan struct{})
		var once sync.Once
		root.set(func(int, string, string) error { once.Do(func() { close(hangs); <-let }); return nil })
		r := under(t, requestTo(t, StepGate, launch(nodeA, life1)))
		c := dialled(t, s, controller)
		c.out = nil // nobody takes a reply, so all stay open
		m := c.message(r)
		c.in <- m
		<-hangs
		if !twice {
			for range maxOpenAsks - 1 {
				c.in <- c.message(r)
			}
			m = c.message(r)
		}
		c.in <- m
		if err := c.over(t); !errors.Is(err, ErrProtocol) || w.count() != 1 {
			t.Fatalf("twice %v: %v, %d events", twice, err, w.count())
		}
		close(let)
		door.ended(t)
		if _, err := askDoor(t, door, r); err != nil {
			t.Fatal(err)
		}
	}
}

// The closure in the header is compared with what the node knows, but only for the controller of the attempt.
// Anybody else is told the same whatever it says. A node that does not know the predecessor says that.
func TestTheClosureInTheHeader(t *testing.T) {
	for _, step := range fourSteps {
		root, d, door := behindDoor(t, noEmergency)
		s, w := sessionsOf(t, door)
		wrong := under(t, requestTo(t, step, launch(nodeA, life1)))
		wrong.Closure = id(0x77)
		other := dialled(t, s, launch(nodeC, life1))
		if body := other.refused(t, wrong); body.Name() != "PERSON(refused)" {
			t.Fatal(body.Name())
		}
		leave, err := door.place.enter(wrong.Key)
		if err != nil {
			t.Fatal(err)
		}
		c := dialled(t, s, controller)
		if body := c.refused(t, wrong); body.Name() != "BUSY" { // nothing of the node was looked at
			t.Fatal(body.Name())
		}
		leave()
		calls := root.n
		c.in <- c.message(wrong)
		if err := c.over(t); !errors.Is(err, ErrProtocol) || w.count() != 1 || root.n != calls || d.closed() != 0 {
			t.Fatalf("step %d: %v, %d events, %d closed", step, err, w.count(), d.closed())
		}
		if a := door.Asked()[wrong.Key.Attempt]; a.Refused == nil || a.Refused.Name() != "BUSY" {
			t.Fatalf("the status shows %+v", a) // and not an answer
		}
		clear(d.node.closures)
		if body := dialled(t, s, controller).refused(t, wrong); body.Name() != "PERSON(unknown-predecessor)" {
			t.Fatal(body.Name())
		}
	}
}

// Whoever has no right gets the same bytes, but for the Ask, in every state of the node, whatever the closure in
// its header is. The log of the node has the refusal by its full name.
func TestASessionTellsNobodyMore(t *testing.T) {
	for name, make := range map[string]func(*testing.T, *Door, Request){
		"fresh":      func(*testing.T, *Door, Request) {},
		"no steps":   func(_ *testing.T, door *Door, _ Request) { door.node = nil },
		"installing": func(_ *testing.T, door *Door, _ Request) { _, _ = door.Shut(record.Hash{}) },
		"busy":       func(_ *testing.T, door *Door, r Request) { _, _ = door.place.enter(r.Key) },
		"answered":   func(t *testing.T, door *Door, r Request) { _, _ = askDoor(t, door, r) },
		"emergency": func(_ *testing.T, door *Door, _ Request) {
			door.barred = func() error { return errors.New("emergency") }
		},
		"an install waits": func(_ *testing.T, door *Door, r Request) {
			l, _ := door.place.enter(r.Key)
			_, _ = door.Shut(record.Hash{1})
			l()
		},
	} {
		for _, away := range []bool{false, true} {
			etcd := nine()
			_, _, door := asked(t, etcd)
			s, w := sessionsOf(t, door)
			r := under(t, requestTo(t, StepGate, launch(nodeA, life1)))
			make(t, door, r)
			want := record.StepRefusal{Attempt: r.Key.Attempt, Step: r.Key.Code, Verdict: record.StepPerson, Reason: record.StepPersonRefused}
			if away {
				etcd.err, want.Verdict, want.Reason = coord.ErrUnavailable, record.StepNotYet, record.StepNotShown
			}
			for _, closure := range []record.UUID{r.Closure, id(0x77)} {
				r.Closure = closure
				c := dialled(t, s, launch(nodeB, life2)) // the next launch of the controller
				got := c.refused(t, r)
				if got.Ask = (record.UUID{}); !reflect.DeepEqual(got, want) {
					t.Fatalf("%s, away %v: %+v", name, away, got)
				}
			}
			says := "is the controller of attempt"
			if away {
				says = "NOT_YET(coordination)"
			}
			if l := w.lines(); len(l) != 1 || !strings.Contains(l[0], says) || w.count() != 0 {
				t.Fatalf("%s, away %v: %q", name, away, l)
			}
		}
	}
}

// Every refusal that a node can give reaches its asker by name, as a body that the codec takes.
func TestEveryRefusalFitsTheSession(t *testing.T) {
	_, _, door := behindDoor(t, noEmergency)
	s, _ := sessionsOf(t, door)
	r := under(t, requestTo(t, StepRights, launch(nodeA, life1)))
	never := func(reason Reason) error {
		return &Refusal{Reason: reason, Predecessor: r.Closes[1].Predecessor, Epoch: 4, Term: 5, Kept: 6}
	}
	errs := map[string]error{
		"BUSY": ErrBusy, "NOT_YET(coordination)": ErrNotYet, "NOT_YET(startup-floor)": errors.Join(ErrNotYet, promise.ErrIncomplete), "NOT_YET(work)": context.DeadlineExceeded,
		"NOT_YET(no-room)": errors.Join(errNotStored, syscall.ENOSPC), "OTHER_LAUNCH": ErrOtherLaunch,
		"PERSON(damage)": ErrCorrupt, "PERSON(newer-format)": ErrNewer, "PERSON(store-full)": ErrFull, "PERSON(store-failed)": fence.ErrFailed, "PERSON(promise-gone)": ErrPromiseGone,
		"PERSON(other-request)": ErrOtherRequest, "PERSON(unknown-predecessor)": ErrUnknownPredecessor, "PERSON(coordination-denied)": errDenied, "PERSON(coordination-unreadable)": errUnread,
		"PERSON(revision-ahead)": &RevisionAhead{Own: 3}, "PERSON(other)": errors.New("line one\nline two\x00\xff"), "PERSON(emergency)": ErrEmergency, "PERSON(write-uncertain)": ErrUncertain,
	}
	for reason := ReasonRevision; reason <= Reason(record.StepNeverReserved); reason++ {
		if reason != Reason(record.StepNeverController) { // which nobody is told (C42)
			errs["NEVER("+reason.String()+")"] = never(reason)
		}
	}
	for name, err := range errs {
		c := &fakeCarrier{Ends: Ends{Self: launch(nodeA, life1), Peer: controller, Session: id(4)}, out: make(chan record.NormalControl, 1), done: make(chan struct{})}
		if name == "OTHER_LAUNCH" {
			c.Self = launch(nodeA, life2)
		}
		m := c.message(r)
		ask := m.Payload.(record.StepAsk)
		told, sent := s.refusal(m.Header, ask, &shownError{error: err})
		if sent != nil {
			t.Fatalf("%s: %v", name, sent)
		}
		if err := c.Send(t.Context(), m.Header.Authority, m.Header.Closure, told); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got := c.got(t, m).(record.StepRefusal); got.Name() != name || got.Waiting != 0 { // nobody said since when
			t.Fatalf("%s for %d ms, want %s", got.Name(), got.Waiting, name)
		}
	}
	hour := time.Now().Add(-time.Hour)
	if got, _ := (Refused{Err: &shownError{ErrNotYet, hour}, Waiting: time.Second}).Reply(askOf(r)); got.Waiting != 1000 {
		t.Fatalf("%d ms", got.Waiting)
	}
	if len(errs) != 19+9 {
		t.Fatalf("%d refusals", len(errs))
	}
}

// Messages are lost, come twice or late, and sessions end at any call to the disk. Each reply fits its ask, a key
// has one answer for ever, and in the end every step is answered. An answer only ever comes behind its record.
func TestASessionBesideEveryFault(t *testing.T) {
	answers, refusals, cut := 0, 0, 0
	for seed := range uint64(25) {
		rng := rand.New(rand.NewPCG(seed, 4))
		root, d, door := behindDoor(t, noEmergency)
		s, w := sessionsOf(t, door)
		var mu sync.Mutex
		var closeAt int
		var now *fakeCarrier
		root.set(func(n int, _, _ string) error {
			mu.Lock()
			defer mu.Unlock()
			if n == closeAt {
				cut++
				_ = now.Close()
			}
			return nil
		})
		stored := map[uint16][]byte{}
		var late []record.NormalControl
		for move := 0; len(stored) < len(fourSteps) || move < 40; move++ {
			c := dialled(t, s, controller)
			mu.Lock()
			now, closeAt = c, 0
			if rng.IntN(2) == 0 {
				closeAt = root.n + 1 + rng.IntN(12)
			}
			mu.Unlock()
			step := fourSteps[rng.IntN(4)]
			m := c.message(under(t, requestTo(t, step, launch(nodeA, life1))))
			sends := []record.NormalControl{m}
			switch rng.IntN(5) {
			case 0: // the ask is lost
				sends = nil
			case 1: // it comes twice
				sends = append(sends, m)
			case 2: // one of an earlier session comes late
				if len(late) > 0 {
					sends = append(sends, late[rng.IntN(len(late))])
				}
			}
			late = append(late, m)
			for _, x := range sends {
				select {
				case c.in <- x:
				case <-c.done:
				}
			}
			if len(sends) > 0 {
				select {
				case back := <-c.out:
					if err := record.CheckStepReply(m, back); err != nil {
						t.Fatalf("seed %d: %v", seed, err)
					}
					if a, ok := back.Payload.(record.StepAnswer); !ok {
						refusals++
					} else if old := stored[step]; old != nil && !bytes.Equal(old, a.Answer) || !bytes.Equal(kept(d, step), a.Answer) {
						t.Fatalf("seed %d: another answer, or one that is not stored", seed)
					} else {
						answers++
						stored[step] = a.Answer
					}
				case <-c.done:
				}
			}
			_ = c.Close()
			_ = c.over(t)
			door.ended(t)
		}
		if n := w.count(); n > 40+len(late) {
			t.Fatal(n)
		}
	}
	if t.Logf("%d answers, %d refusals, %d sessions cut", answers, refusals, cut); answers < 100 || cut < 20 {
		t.Fatal("too few of a kind")
	}
}

// Two controllers on two sessions, whose attempts supersede each other, and one without a right. Each gets the
// replies to its own asks only. Beside the others every ask can be BUSY; when they are silent, the last attempt gets
// an answer to each step.
func TestTwoAskersOnTheirSessions(t *testing.T) {
	etcd, _, _, door := contested(t)
	s, w := sessionsOf(t, door)
	self := launch(nodeA, life1)
	owners := []record.Launch{launch(nodeB, life1), launch(nodeC, life1)}
	counters := []uint64{etcd.reserve(t, id(40), owners[0]), etcd.reserve(t, id(41), owners[1])}
	var all sync.WaitGroup
	var alone func()
	for i, from := range append(owners, launch(nodeC, life2)) {
		n := min(i, 1)
		requests := map[uint16]Request{}
		for _, step := range fourSteps {
			requests[step] = under(t, attemptAt(t, byte(40+n), step, self, counters[n]))
		}
		c := dialled(t, s, from)
		all.Go(func() {
			for range 60 {
				for _, step := range fourSteps {
					m := c.message(requests[step])
					c.in <- m
					back := <-c.out
					if err := record.CheckStepReply(m, back); err != nil {
						t.Error(err)
					}
					switch p := back.Payload.(type) {
					case record.StepAnswer:
						if _, _, err := ReadResponse(requests[step], Response{By: self, Answer: p.Answer}); err != nil || i == 2 {
							t.Errorf("asker %d gets an answer: %v", i, err)
						}
					case record.StepRefusal:
						name := p.Name()
						if i == 2 && name != "PERSON(refused)" && name != "NOT_YET(not-shown)" || i < 2 && !slices.Contains([]string{"BUSY", "NEVER(not-reserved)", "NOT_YET(not-shown)"}, name) {
							t.Errorf("asker %d is told %s", i, name)
						}
					}
				}
			}
		})
		if i == 1 {
			alone = func() { isAnswered(t, c, requests) }
		}
	}
	all.Wait()
	alone()
	if w.count() != 0 {
		t.Fatal(w.events)
	}
}

// isAnswered asks each step once, when nobody else does.
func isAnswered(t *testing.T, c *fakeCarrier, requests map[uint16]Request) {
	t.Helper()
	for _, step := range fourSteps {
		c.in <- c.message(requests[step])
		back := <-c.out
		if _, ok := back.Payload.(record.StepAnswer); !ok {
			t.Errorf("the last attempt got no answer to step %#x: %+v", step, back.Payload)
		}
	}
}

// The time of an ask counts from its receipt. One that is over then begins nothing.
func TestAnAskCountsFromItsReceipt(t *testing.T) {
	root, _, door := behindDoor(t, noEmergency)
	s, _ := sessionsOf(t, door)
	c := &fakeCarrier{Ends: Ends{Cluster: cluster, Self: launch(nodeA, life1), Peer: controller, Session: id(4)}}
	m := c.message(under(t, requestTo(t, StepGate, launch(nodeA, life1))))
	v := &session{Sessions: s, Ends: c.Ends}
	if _, err := v.reply(t.Context(), m.Header, m.Payload.(record.StepAsk), time.Now()); err != nil {
		t.Fatal(err)
	}
	m, calls := c.message(under(t, requestTo(t, StepPreserve, launch(nodeA, life1)))), root.n
	got, err := v.reply(t.Context(), m.Header, m.Payload.(record.StepAsk), time.Now().Add(-door.limit))
	if body, ok := got.(record.StepRefusal); err != nil || !ok || body.Name() != "NOT_YET(work)" || root.n != calls {
		t.Fatalf("%+v, %v, %d calls", got, err, root.n-calls)
	}
}

// NOT_YET says since when the node waits for the same thing: from the first refusal for it on.
func TestNotYetSaysSinceWhen(t *testing.T) {
	etcd := nine()
	_, _, door := asked(t, etcd)
	s, _ := sessionsOf(t, door)
	r := under(t, requestTo(t, StepGate, launch(nodeA, life1)))
	c := dialled(t, s, controller)
	away := false
	door.askers.etcd = attemptsOnly{etcd, &away}
	away = true
	if body := c.refused(t, r); body.Name() != "NOT_YET(coordination)" || body.Waiting > 1000 {
		t.Fatalf("%+v", body)
	}
	door.asked.Lock()
	a := door.asked.by[r.Key.Attempt]
	a.Since = a.Since.Add(-time.Hour)
	door.asked.by[r.Key.Attempt] = a
	door.asked.Unlock()
	if body := c.refused(t, r); body.Name() != "NOT_YET(coordination)" || body.Waiting < 3_600_000 || body.Waiting > 3_700_000 {
		t.Fatalf("%+v", body)
	}
}

// attemptsOnly is an etcd that loses the reservations.
type attemptsOnly struct {
	*reservedAll
	away *bool
}

func (e attemptsOnly) GetReservation(ctx context.Context, v fsapi.UUID) (coord.ReservationRecord, error) {
	if *e.away {
		return coord.ReservationRecord{}, coord.ErrUnavailable
	}
	return e.reservedAll.GetReservation(ctx, v)
}

// The same refusal of the same asker is logged once a minute, and no more than so many in a minute at all.
func TestARefusalIsLoggedOnceAMinute(t *testing.T) {
	_, _, door := behindDoor(t, noEmergency)
	s, w := sessionsOf(t, door)
	ask := askOf(requestTo(t, StepGate, launch(nodeA, life1)))
	say := func(from record.Launch, err error) {
		s.say(from, ask, record.StepRefusal{Verdict: record.StepPerson, Reason: record.StepPersonRefused}, err)
	}
	for range 3 {
		say(controller, ErrBusy)
		say(controller, ErrFull)
		say(launch(nodeC, life1), ErrFull)
	}
	if l := w.lines(); len(l) != 3 || !strings.Contains(l[1], "PERSON(store-full)") || !strings.Contains(l[1], "PERSON(refused)") {
		t.Fatalf("%q", l)
	}
	said := s.said[controller.Node]
	passes := func() {
		for k := range said.said {
			said.said[k] = time.Now().Add(-sayAgain)
		}
	}
	passes()
	if say(controller, ErrBusy); len(w.lines()) != 4 || len(said.said) != 1 {
		t.Fatalf("%d lines, %d kept", len(w.lines()), len(said.said))
	}
	for n := range 2 * maxSaid {
		say(record.Launch{Node: controller.Node, Incarnation: record.UUID{1: byte(n >> 8), 2: byte(n), 6: 0x40, 8: 0x80}}, ErrBusy)
	}
	l := w.lines()
	if len(l) != 3+maxSaid+1 || len(said.said) != maxSaid || !strings.Contains(l[len(l)-1], "\"left out so far\"=1") {
		t.Fatalf("%d lines, %d kept, %q", len(l), len(said.said), l[len(l)-1])
	}
	if say(launch(nodeC, life1), ErrBusy); len(w.lines()) != len(l)+1 { // the lines of another node are its own
		t.Fatal("nothing is said of another node")
	}
	passes() // and the next line of the node says how many there were since
	if say(controller, ErrFull); len(w.lines()) != len(l)+2 {
		t.Fatalf("%q", w.lines()[len(l)+1:])
	}
	said.saidOut = time.Now().Add(-sayAgain)
	if say(controller, ErrBusy); len(w.lines()) != len(l)+4 || !strings.Contains(w.lines()[len(l)+3], fmt.Sprintf("\"left out so far\"=%d", maxSaid)) {
		t.Fatalf("%q", w.lines()[len(l)+2:])
	}
}

// A door of another launch than the session's says nothing on it.
func TestAnAnswerOfAnotherLaunch(t *testing.T) {
	_, _, door := behindDoor(t, noEmergency)
	s, w := sessionsOf(t, door)
	c := &fakeCarrier{Ends: Ends{Cluster: cluster, Self: launch(nodeA, life2), Peer: controller, Session: id(4)}}
	m := c.message(under(t, requestTo(t, StepGate, launch(nodeA, life1))))
	v := &session{Sessions: s, Ends: c.Ends}
	if got, err := v.reply(t.Context(), m.Header, m.Payload.(record.StepAsk), time.Now()); err == nil || got != nil || errors.Is(err, ErrProtocol) || w.count() != 0 {
		t.Fatalf("%+v, %v", got, err)
	}
}

func kept(d daemon, step uint16) []byte {
	d.node.store.mu.Lock()
	defer d.node.store.mu.Unlock()
	return d.node.store.answers[key(9, step, nodeA)]
}

// hangsUp is an asker that has closed the session by the time its message is read.
type hangsUp struct{ *fakeCarrier }

func (c hangsUp) Receive(ctx context.Context) (record.NormalControl, error) {
	m, err := c.fakeCarrier.Receive(ctx)
	_ = c.Close()
	return m, err
}

// Whoever sends what no controller sends and hangs up at once is told of all the same.
func TestTheEndHidesNoBadMessage(t *testing.T) {
	_, _, door := behindDoor(t, noEmergency)
	s, w := sessionsOf(t, door)
	for n, sends := range []func(*fakeCarrier){
		func(c *fakeCarrier) {
			m := c.message(under(t, requestTo(t, StepGate, c.Self)))
			m.Header.Sender = launch(nodeC, life1)
			c.in <- m
		},
		func(c *fakeCarrier) { _, err := record.DecodeControl([]byte("HFSNCTL")); c.bad <- err },
	} {
		c := &fakeCarrier{Ends: Ends{Cluster: cluster, Self: launch(nodeA, life1), Peer: controller, Session: id(4)}, in: make(chan record.NormalControl), bad: make(chan error), done: make(chan struct{}), ended: make(chan error, 1)}
		go func() { c.ended <- s.Serve(t.Context(), c.Ends, hangsUp{c}) }()
		sends(c)
		if err := c.over(t); !errors.Is(err, ErrProtocol) || w.count() != n+1 {
			t.Fatalf("case %d: %v, %d events", n, err, w.count())
		}
	}
}

// The session ends at each call to the disk, and the next message is read into the bytes of the ask, one of
// another attempt (C77). The step does what it was asked for, and the repeat gets that.
func TestASessionWhoseBytesAreUsedAgain(t *testing.T) {
	plain, used := repeatsThatWrite(t, false), repeatsThatWrite(t, true)
	if plain != used || plain == 0 {
		t.Fatalf("%d repeats had to write, and %d after the bytes were used again", plain, used)
	}
}

// repeatsThatWrite counts the ends of a session after which the repeat had something left to do.
func repeatsThatWrite(t *testing.T, used bool) (n int) {
	t.Helper()
	for _, step := range []uint16{StepPromise, StepRights} {
		at := 1
		for all := false; !all; at++ {
			root, d, door := behindDoor(t, noEmergency)
			door.limit = 3 * time.Second
			s, _ := sessionsOf(t, door)
			hangs, let := make(chan struct{}), make(chan struct{})
			root.set(func(n int, _, _ string) error {
				if n == at {
					close(hangs)
					<-let
				}
				return nil
			})
			c := dialled(t, s, controller)
			m := c.message(under(t, requestTo(t, step, launch(nodeA, life1))))
			c.in <- m
			select {
			case <-hangs:
				_ = c.Close()
			case back := <-c.out:
				if _, all = back.Payload.(record.StepAnswer); !all {
					t.Fatalf("%+v", back)
				}
				_ = c.Close()
			}
			if err := c.over(t); err != nil {
				t.Fatal(err)
			}
			closes := m.Payload.(record.StepAsk).Closes
			for i, x := range closes {
				if !used {
					break
				}
				copy(x.Promise, promiseBytes(t, x.Predecessor, 8, 3))
				closes[i] = record.StepClose{}
			}
			close(let)
			door.ended(t)
			door.limit = time.Minute
			for _, v := range []byte{0x20, 0x30} {
				if f, err := d.promises.Floor(promise.Lineage{Cluster: cluster, Generation: id(3), Volume: id(v)}); err != nil || f.Promise != nil && f.Promise.Transition != id(9) {
					t.Fatalf("step %d, call %d: a promise of another attempt is kept: %+v, %v", step, at, f.Promise, err)
				}
			}
			same := under(t, requestTo(t, step, launch(nodeA, life1)))
			calls := root.n
			got, ok := dialled(t, s, controller).asked(t, same).(record.StepAnswer)
			if !ok {
				t.Fatalf("step %d, call %d: the repeat gets no answer", step, at)
			}
			if a, _, err := ReadResponse(same, Response{By: same.To, Answer: got.Answer}); err != nil || a.Results[0].Outcome != Done || a.Results[1].Outcome != Done {
				t.Fatalf("step %d, call %d: %+v, %v", step, at, a, err)
			}
			if root.n != calls {
				n++
			}
		}
		if at < 5 {
			t.Fatalf("step %d has %d calls", step, at)
		}
	}
	return n
}

// An ask with a wrong closure leaves no trace beside others of its attempt either, in whatever order they end (C84).
func TestABadAskLeavesNoTraceBesideOthers(t *testing.T) {
	_, _, door := behindDoor(t, noEmergency)
	r := requestTo(t, StepGate, launch(nodeA, life1))
	shown := func() (Asked, bool) { a, ok := door.Asked()[r.Key.Attempt]; return a, ok }
	clear(door.asked.by)
	bad, good := door.ask(r), door.ask(r)
	bad(ErrInvalid)
	if a, ok := shown(); !ok || a.Refused != nil || a.Last.IsZero() {
		t.Fatalf("one still runs: %+v, %v", a, ok)
	}
	good(ErrBusy)
	before, _ := shown()
	if before.Refused == nil || before.Refused.Name() != "BUSY" {
		t.Fatalf("%+v", before)
	}
	bad = door.ask(r)
	if a, _ := shown(); a.Refused != nil || !a.Last.After(before.Last) {
		t.Fatalf("while it runs nobody knows what it is: %+v", a)
	}
	bad(ErrInvalid)
	if a, _ := shown(); a != before {
		t.Fatalf("%+v, and it was %+v", a, before)
	}
	older, newer := door.ask(r), door.ask(r) // the older one ends last
	newer(nil)
	at := door.asked.by[r.Key.Attempt]
	older(nil)
	if a, _ := shown(); a.Last != at.Last || a.Refused != nil {
		t.Fatalf("%+v", a)
	}
}
