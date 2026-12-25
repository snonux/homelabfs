package origin

import (
	"context"
	"errors"
	"math/rand/v2"
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/fence"
)

// Review of T6 slice 6e (1ab9f6a7), with a right.

// With a right that nobody stops, the random lives are those of the origin before the slice too.
func TestReviewT66eAnOpenRightInRandomLives(t *testing.T) {
	for kind, want := range reviewBefore {
		got, _ := reviewSum(t, kind, func(r *traced, c *Config) { c.Right = r.rightOf(&floor{}) })
		if got != want {
			t.Errorf("kind %d: %s, want %s", kind, got, want)
		}
	}
}

// The right is stopped by another goroutine at a random time in a random life, while others
// wait. When Drain has ended, no frame is written but a DECLINE, nothing more is done, and
// everybody who waits is told.
func TestReviewT66eAStopFromOutside(t *testing.T) {
	late, inside := 0, 0
	for seed := range uint64(60) {
		kind := int(seed % 3)
		rng := rand.New(rand.NewPCG(seed, 67))
		var right *fence.Participant
		var r *traced
		at, line, frames, hit := 20+rng.IntN(150), 0, -1, false
		var mu sync.Mutex
		var done []record.UUID
		stopped := make(chan struct{})
		r = reviewLife(t, seed+1000, kind, func(q *traced, c *Config) {
			r, right = q, q.rightOf(&floor{})
			c.Right = right
			q.each = func(in bool) {
				if line++; line >= at && !hit && (in || seed%4 == 0) {
					hit = true
					if taken(right) {
						inside++
					}
					go func() {
						defer close(stopped)
						right.Stop()
						if err := right.Drain(ctx); err != nil {
							t.Error(err)
						}
						q.o.mu.Lock() // what is written and done when D3 would answer
						defer q.o.mu.Unlock()
						mu.Lock()
						defer mu.Unlock()
						q.source.mu.Lock()
						frames = len(q.source.frames)
						q.source.mu.Unlock()
						for id, op := range q.o.ops {
							if op.state == Replied {
								done = append(done, id)
							}
						}
					}()
					<-right.Stopped()
				}
			}
		})
		if !hit {
			continue
		}
		<-stopped
		late++
		for _, f := range r.source.frames[frames:] {
			if !declines(t, f) {
				t.Fatalf("seed %d: a frame after Drain", seed)
			}
		}
		was := map[record.UUID]bool{}
		for _, id := range done {
			was[id] = true
		}
		for b := byte(0xa0); b < 0xa8; b++ {
			st, err := within(t, func() (Status, error) { return r.o.Wait(ctx, uid(b)) })
			if st.State == Replied && !was[uid(b)] {
				t.Fatalf("seed %d: %x was done after Drain", seed, b)
			}
			if err == nil && st.State != Replied && !st.Withdrawn && st.Denied == nil && !r.o.ops[uid(b)].refused {
				t.Fatalf("seed %d: %x: %+v without an error", seed, b, st)
			}
		}
	}
	if t.Logf("%d lives with a stop, %d inside a step", late, inside); late < 40 || inside < 10 {
		t.Fatal("hardly any stop")
	}
}

// Many steps, waiters, looks at the status and a Drain of the node at once, beside the stop. For
// the race detector and for a deadlock.
func TestReviewT66eEverythingAtOnce(t *testing.T) {
	for i := range 40 {
		w := newWorld(t)
		right := w.rightOf(&floor{})
		w.o.cfg.Right, w.o.cfg.Resume = right, true
		grant, _ := w.staged(0xad, 1)
		prepared, _ := w.accept(0xad, 1, grant, 1, grant, 0)
		var all sync.WaitGroup
		for _, f := range []func(){
			func() { _ = w.o.HandleAcceptance(ctx, prepared) },
			func() { _, _ = w.o.Wait(ctx, uid(0xad)) },
			func() {
				_, _ = w.o.SubmitBarrier(ctx, uid(0xb1), FileSync)
				_, _ = w.o.WaitBarrier(ctx, uid(0xb1))
			},
			func() { // Submit is not beside Return: it reads the session without the lock (finding 45)
				_, _ = w.o.Submit(ctx, w.request(0xae))
				_ = w.o.Blocked()
				w.o.Away(uid(0xc0))
				_ = w.o.Return(uid(0xc1), nil)
				_ = w.o.Resume(ctx)
			},
			func() { _, _ = w.o.Drain(ctx) },
			func() { time.Sleep(time.Duration(i%5) * 10 * time.Microsecond); right.Stop() },
			func() { time.Sleep(time.Duration(i%7) * 10 * time.Microsecond); w.o.Revoke(errors.New("released")) },
		} {
			all.Go(f)
		}
		if _, err := within(t, func() (int, error) { all.Wait(); return 0, right.Drain(ctx) }); err != nil {
			t.Fatal(err)
		}
		if w.o.Blocked() == nil || w.o.entered {
			t.Fatal("open after the stop")
		}
		n := 0
		for _, f := range w.source.frames {
			if r, _ := record.DecodeNormal(f); r.Payload != nil {
				if _, ok := r.Payload.(record.OriginChoice); ok {
					n++
				}
			}
		}
		if n > 1 {
			t.Fatal("two choices for one grant")
		}
	}
}

// Finding 44, shown while it is open: a reason that comes after the stop does not bar the
// DECLINE any more. The order of the two decides, and part 14 says that a stopped origin writes
// one "only where it did before".
func TestReviewT66eShowsADeclineAfterStopAndRevoke(t *testing.T) {
	for _, first := range []string{"revoke", "stop"} {
		w := newWorld(t)
		right := w.rightOf(&floor{})
		w.o.cfg.Right = right
		w.staged(0xad, 1)
		right.Stop()
		if first == "stop" {
			_, _ = w.o.Submit(ctx, w.request(0xae)) // the origin hears of it
		}
		w.o.Revoke(errors.New("role state released"))
		_, err := w.o.Cancel(ctx, uid(0xad))
		wrote := len(w.source.frames) - 1
		if first == "revoke" && (wrote != 0 || !errors.Is(err, ErrBlocked)) {
			t.Fatalf("revoked first: %d frames, %v", wrote, err)
		}
		if first == "stop" && (wrote != 1 || err != nil) {
			t.Fatalf("finding 44 is closed: %d frames, %v; turn this test round", wrote, err)
		}
	}
}

// The same for a sync that failed: the stopped origin goes on with the next DECLINE, at the
// position of the frame whose fate nobody knows.
func TestReviewT66eShowsADeclineAfterAnUncertainOne(t *testing.T) {
	for _, stop := range []bool{false, true} {
		w := newWorld(t)
		right := w.rightOf(&floor{})
		w.o.cfg.Right = right
		w.staged(0xad, 1)
		w.previous = &record.SelectedRef{Slot: w.slot(1), Certificate: record.NormalRef{Stream: w.aStream, Sequence: 99, Creator: w.authority.Sequencer, Kind: record.NormalSelectionKind}}
		w.staged(0xae, 2)
		if stop {
			right.Stop()
			_, _ = w.o.Submit(ctx, w.request(0xaf))
		}
		n := 0
		w.source.fail = func(record.NormalRecord) bool { n++; return n == 1 }
		_, first := w.o.Cancel(ctx, uid(0xad))
		_, second := w.o.Cancel(ctx, uid(0xae))
		if !errors.Is(first, ErrUncertain) {
			t.Fatal(first)
		}
		if !stop && (n != 1 || !errors.Is(second, ErrUncertain)) {
			t.Fatalf("without a stop: %d appends, %v", n, second)
		}
		if stop && (n != 2 || second != nil) {
			t.Fatalf("finding 44 is closed: %d appends, %v; turn this test round", n, second)
		}
	}
}

// A send that hangs holds a waiter as a hanging sync does: part 14 names the sync alone.
func TestReviewT66eAHangingSendHoldsTheWaiter(t *testing.T) {
	w := newWorld(t)
	right := w.rightOf(&floor{})
	w.o.cfg.Right = right
	grant, _ := w.staged(0xad, 1)
	sending, end := make(chan struct{}), make(chan struct{})
	w.o.cfg.Peer = &reviewSlowPeer{Peer: w.peer, sending: sending, end: end}
	prepared, _ := w.accept(0xad, 1, grant, 1, grant, 0)
	go func() { _ = w.o.HandleAcceptance(ctx, prepared) }()
	<-sending
	right.Stop()
	heard := make(chan error, 1)
	go func() { _, err := w.o.Wait(ctx, uid(0xad)); heard <- err }()
	select {
	case err := <-heard:
		t.Fatalf("told while the step runs: %v", err)
	case <-time.After(30 * time.Millisecond):
	}
	c, cancel := context.WithTimeout(ctx, 10*time.Millisecond)
	defer cancel()
	if right.Drain(c) == nil {
		t.Fatal("drained while the step runs")
	}
	close(end)
	if err, _ := within(t, func() (error, error) { return <-heard, nil }); !errors.Is(err, ErrStopped) {
		t.Fatal(err)
	}
}

type reviewSlowPeer struct {
	Peer
	sending, end chan struct{}
	once         sync.Once
}

func (p *reviewSlowPeer) Data(c context.Context, to record.Launch, frame []byte) error {
	p.once.Do(func() { close(p.sending) })
	<-p.end
	return p.Peer.Data(c, to, frame)
}
