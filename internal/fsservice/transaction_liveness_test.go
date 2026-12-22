package fsservice

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"runtime"
	"slices"
	"sync"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/txconformance"
)

// looseWire is the carrier contract at its weakest: the test decides which
// message moves when, how often, or never. Only the test's goroutine delivers.
type looseWire struct {
	mu    sync.Mutex
	queue []origintxn.Message
	f     *txFixture
}

// Send implements TransactionCarrier.
func (w *looseWire) Send(m origintxn.Message) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.queue = append(w.queue, m)
	return nil
}

// take removes message i, and reports false without one.
func (w *looseWire) take(i int) (origintxn.Message, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if i >= len(w.queue) {
		return origintxn.Message{}, false
	}
	m := w.queue[i]
	w.queue = slices.Delete(w.queue, i, i+1)
	return m, true
}

func (w *looseWire) waiting() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return len(w.queue)
}

// deliver moves one message. A role may refuse a late one; that is no failure.
func (w *looseWire) deliver(m origintxn.Message) {
	if m.To == w.f.config.Authority.Sequencer {
		_ = w.f.Deliver(m)
		return
	}
	_ = w.f.memory.Handle(m)
	for _, reply := range w.f.memory.Outbox() {
		_ = w.Send(reply)
	}
}

// barrierRuns reports that the barrier's goroutine will still send something.
func (w *looseWire) barrierRuns() bool {
	s := w.f.TransactionService
	s.mu.Lock()
	defer s.mu.Unlock()
	b, a := s.barrier, s.planner.active
	return !s.down() && b != nil && b.drained != nil && !b.stalled && a != nil && a.id.Request == b.id && a.acks == nil
}

// drain delivers in order, without loss, until nothing moves any more. each
// sees a message before it moves and reports whether to lose it.
func (w *looseWire) drain(each func(origintxn.Message) bool) {
	for {
		running := w.barrierRuns() // before the queue: it sends, then it ends
		m, ok := w.take(0)
		switch {
		case ok && (each == nil || !each(m)):
			w.deliver(m)
		case !ok && !running:
			return
		case !ok:
			runtime.Gosched()
		}
	}
}

func openLoose(t testing.TB) (*txFixture, *looseWire) {
	t.Helper()
	w := &looseWire{}
	h, err := newTxHarness(t, txconformance.DefaultFixture(), nil, func(c *TransactionConfig) { c.Carrier = w })
	if err != nil {
		t.Fatal(err)
	}
	session, err := fsapi.NewSessionRequest(fsapi.SessionID{Principal: fsapi.Principal{Realm: txconformance.Realm, Subject: "tester"}, Anchor: txconformance.AnchorVolume, Nonce: txconformance.SessionNonce}, txconformance.User)
	if err != nil {
		t.Fatal(err)
	}
	w.f = &txFixture{txHarness: h, session: session}
	return w.f, w
}

// register opens the session over a wire without faults.
func (w *looseWire) register() {
	w.f.t.Helper()
	c := w.f.RegisterSession(w.f.session)
	w.drain(nil)
	if out := wait(w.f.t, c); out.State != fsapi.SessionReady {
		w.f.t.Fatalf("session %+v", out)
	}
}

func finished[T fsapi.Reply[T]](c *fsapi.Completion[T]) bool {
	select {
	case <-c.Done():
		return true
	default:
		return false
	}
}

// toMemory counts the messages A sends B for one move.
func toMemory(t *testing.T) int {
	f, w := openLoose(t)
	w.register()
	n := 0
	c := f.Execute(f.move())
	w.drain(func(m origintxn.Message) bool {
		if m.To == f.config.Authority.OwnerPartner {
			n++
		}
		return false
	})
	if out := wait(t, c); out.State != fsapi.Committed {
		t.Fatalf("%+v", out)
	}
	return n
}

// A late repeat of an old answer makes the origin send its old choice again.
// It must not take the place of the current, lost message (review finding B).
func TestTransactionRetryResendsTheNewestMessage(t *testing.T) {
	total := toMemory(t)
	if total < 40 {
		t.Fatalf("only %d messages", total)
	}
	for i := range 2 * (total - 1) {
		lost, newest := 2+i/2, i%2 == 1 // the first answer, or the last one before the loss
		f, w := openLoose(t)
		w.register()
		before := f.before()
		var late *origintxn.Message
		n := 0
		c := f.Execute(f.move())
		w.drain(func(m origintxn.Message) bool {
			if (late == nil || newest) && m.Kind == origintxn.MsgPrepared {
				late = &m
			}
			if m.To == f.config.Authority.OwnerPartner {
				n++
				return n == lost
			}
			return false
		})
		if finished(c) || late == nil {
			t.Fatalf("message %d: not stalled", lost)
		}
		w.deliver(*late)
		w.drain(nil)
		for range 5 {
			f.Execute(f.move())
			w.drain(nil)
		}
		if !finished(c) {
			t.Errorf("message %d: still pending after 5 retries over a perfect wire", lost)
			continue
		}
		if out := wait(t, c); out.State != fsapi.Committed {
			t.Fatalf("message %d: %+v", lost, out)
		}
		if done, _ := f.effect(before); !done || f.verifier.published != 1 || f.Err() != nil || f.verifyGraph() != nil {
			t.Fatalf("message %d: done %v, published %d, %v", lost, done, f.verifier.published, f.Err())
		}
	}
}

// Cancel drives a stalled exchange like a retry does: its waiter needs no
// second caller (review finding N3).
func TestTransactionCancelResends(t *testing.T) {
	total := toMemory(t)
	states := map[fsapi.OutcomeState]int{}
	for lost := 1; lost <= total; lost++ {
		f, w := openLoose(t)
		w.register()
		n := 0
		f.Execute(f.move())
		w.drain(func(m origintxn.Message) bool {
			if m.To == f.config.Authority.OwnerPartner {
				n++
				return n == lost
			}
			return false
		})
		c := f.TransactionService.Cancel(f.identity(1))
		w.drain(nil)
		if !finished(c) {
			t.Errorf("message %d: the cancel waits for ever", lost)
			continue
		}
		states[wait(t, c).State]++
	}
	if !t.Failed() && (states[fsapi.Aborted] == 0 || states[fsapi.Committed] == 0 || len(states) != 2) {
		t.Fatalf("%v", states)
	}
}

// txPool are the requests of a random run. Each path can be the source or the
// destination of others, so requests depend on what committed before them.
func (f *txFixture) txPool(r *rand.Rand, number uint64) fsapi.ExecuteRequest {
	free := []txconformance.VolumePath{two("t/n"), one("m"), txconformance.Path(txconformance.AnchorVolume, "a")}
	used := []txconformance.VolumePath{one("d/f"), one("d/s"), two("t/existing"), one("d/sub")}
	pick := func(paths []txconformance.VolumePath) txconformance.VolumePath { return paths[r.IntN(len(paths))] }
	from, to := pick(used), pick(free)
	switch r.IntN(6) {
	case 0:
		from = pick(free)
	case 1:
		to = pick(used)
	}
	op, edit := fsapi.Rename, replace
	if r.IntN(4) == 0 {
		op, edit = fsapi.Link, nil
	}
	return f.request(number, op, from, to, txconformance.User, edit)
}

// After the faults stop, every session and request ends, once, and the view
// opens. Until then messages are lost, repeated and reordered at random, cache
// domains fail, and callers retry and cancel.
func TestTransactionRandomFaultsEnd(t *testing.T) {
	runs := 120
	if testing.Short() {
		runs = 40
	}
	const shards = 4
	for shard := range shards {
		t.Run(fmt.Sprint(shard), func(t *testing.T) {
			t.Parallel()
			randomFaults(t, shard, shards, runs)
		})
	}
}

func randomFaults(t *testing.T, first, step, runs int) {
	committed, lost := 0, 0
	for seed := first; seed < runs; seed += step {
		r := rand.New(rand.NewPCG(uint64(seed), 15))
		f, w := openLoose(t)
		disturb := func(steps int, call func()) {
			for range steps {
				i := w.waiting()
				if i == 0 || r.IntN(8) == 0 {
					call()
					continue
				}
				m, _ := w.take(r.IntN(i))
				switch r.IntN(10) {
				case 0, 1:
					lost++
				case 2, 3: // a repeat that arrives later, out of order
					_ = w.Send(m)
					w.deliver(m)
				default:
					w.deliver(m)
				}
			}
		}
		session := f.RegisterSession(f.session)
		disturb(r.IntN(40), func() { f.RegisterSession(f.session) })
		for round := 0; !finished(session); round++ {
			if round == 20 {
				t.Fatalf("seed %d: the session never opens", seed)
			}
			f.RegisterSession(f.session)
			w.drain(nil)
		}

		var requests []fsapi.ExecuteRequest
		for i := range 3 {
			requests = append(requests, f.txPool(r, uint64(i+1)))
		}
		disturb(100+r.IntN(400), func() {
			i := r.IntN(len(requests))
			switch n := r.IntN(60); {
			case n == 0:
				f.TransactionService.Cancel(f.identity(uint64(i + 1)))
			case n < 6:
				f.barriers[r.IntN(2)].set(func(context.Context) error { return errors.New("cache lost") }, false)
			case n < 16:
				f.barriers[0].set(nil, false)
				f.barriers[1].set(nil, false)
			default:
				f.Execute(requests[i])
			}
		})

		f.barriers[0].set(nil, false)
		f.barriers[1].set(nil, false)
		final := 0
		for i, request := range requests {
			var out fsapi.TransactionOutcome
			for round := 0; ; round++ {
				c := f.Execute(request)
				w.drain(nil)
				if finished(c) {
					if out = wait(t, c); out.State != fsapi.Pending {
						break
					}
				}
				if round == 20 {
					t.Fatalf("seed %d: request %d never ends: %+v", seed, i+1, wait(t, f.TransactionService.GetStatus(f.identity(uint64(i+1)))))
				}
			}
			if out.State == fsapi.Committed {
				final++
			} else if out.State != fsapi.Rejected && out.State != fsapi.Aborted {
				t.Fatalf("seed %d: request %d: %+v", seed, i+1, out)
			}
		}
		if _, err := f.Snapshot(); err != nil {
			t.Fatalf("seed %d: the view stays shut: %v", seed, err)
		}
		if err := f.verifyGraph(); err != nil || f.Err() != nil || f.verifier.published != final {
			t.Fatalf("seed %d: %d committed, %d published, %v %v", seed, final, f.verifier.published, err, f.Err())
		}
		committed += final
	}
	if n := runs / step; committed < n || lost < n {
		t.Fatalf("a weak run: %d commits, %d lost messages in %d seeds", committed, lost, n)
	}
	t.Logf("%d commits, %d lost messages in %d seeds", committed, lost, runs/step)
}
