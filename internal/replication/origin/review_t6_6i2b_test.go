package origin

// Review of C74 (c02306b3): a session that returns lifts no bar under a stopped right. See
// REVIEW-ad5-t6-4.md, part 17.

import (
	"errors"
	"slices"
	"sync"
	"testing"
)

// Every order of a stop, its news, the end of the session, a return, a second return and a revoke, with
// a try to decline after each. Once the right is stopped no return comes back, and once anything but the
// stop bars, nothing is declined until a return that came before the stop.
func TestReviewT66i2bEveryOrderOfStopRevokeAndReturn(t *testing.T) {
	events := []string{"stop", "news", "end", "return", "return again", "revoke"}
	orders, declined, back := 0, 0, 0
	var each func(order []string, rest []string)
	run := func(order []string, resume bool) {
		w := newWorld(t)
		w.o.cfg.Resume = resume
		right := w.rightOf(&floor{})
		w.o.cfg.Right = right
		w.staged(0xad, 1)
		stopped, revoked, away, done := false, false, false, false
		for i, e := range order {
			switch e {
			case "stop":
				right.Stop()
				if err := right.Drain(ctx); err != nil {
					t.Fatal(err)
				}
				stopped = true
			case "news":
				if stopped {
					_, _ = w.o.Submit(ctx, w.request(0xae))
				}
			case "end":
				w.o.Away(w.o.cfg.Session)
				away = away || !revoked
			case "revoke":
				w.o.Revoke(errors.New("released"))
				revoked = true
			default:
				was := w.o.cfg.Session
				err := w.o.Return(uid(byte(0xc1+i)), w.cut())
				if came := err == nil; came != (w.o.cfg.Session != was) || came && (stopped || revoked || !away) {
					t.Fatalf("%v at %s, resume %v: %v", order, e, resume, err)
				} else if came {
					away = false
					back++
				}
			}
			if i < len(order)-1 && i%2 == 0 {
				continue // tries at some points only, as one that succeeds ends the story
			}
			was := len(w.source.frames)
			_, err := w.o.Cancel(ctx, uid(0xad))
			wrote := len(w.source.frames) > was
			if wrote && (away || revoked) {
				t.Fatalf("%v after %s, resume %v: declined behind a bar: %v", order, e, resume, err)
			}
			if !wrote && !done && !away && !revoked {
				t.Fatalf("%v after %s, resume %v: only a stop is in the way: %v", order, e, resume, err)
			}
			if wrote {
				done = true
				declined++
			}
		}
		orders++
	}
	each = func(order, rest []string) {
		if len(rest) == 0 {
			run(order, false)
			run(order, true)
			return
		}
		for i := range rest {
			each(append(slices.Clone(order), rest[i]), slices.Delete(slices.Clone(rest), i, i+1))
		}
	}
	each(nil, events)
	if t.Logf("%d orders, %d declined, %d returns", orders, declined, back); declined == 0 || back == 0 {
		t.Fatal("too few")
	}
}

// A return beside a stop, a revoke and whoever hears of the stop. What a return did is done before the
// right is drained; from then on the session and the bar stay as they are.
func TestReviewT66i2bAReturnBesideAStop(t *testing.T) {
	came := 0
	for round := range 200 {
		w := newWorld(t)
		w.o.cfg.Resume = true
		right := w.rightOf(&floor{})
		w.o.cfg.Right = right
		w.staged(0xad, 1)
		first := w.o.cfg.Session
		w.o.Away(first)
		session := func() any { w.o.mu.Lock(); defer w.o.mu.Unlock(); return w.o.cfg.Session }
		var wg sync.WaitGroup
		begin := make(chan struct{})
		var atDrain any
		wg.Go(func() { <-begin; _ = w.o.Return(uid(0xc1), w.cut()) })
		wg.Go(func() { <-begin; _, _ = w.o.Submit(ctx, w.request(0xae)) })
		if round%3 == 0 {
			wg.Go(func() { <-begin; w.o.Revoke(errors.New("released")) })
		}
		wg.Go(func() {
			<-begin
			right.Stop()
			if err := right.Drain(ctx); err != nil {
				t.Error(err)
			}
			atDrain = session()
		})
		close(begin)
		wg.Wait()
		if now := session(); now != atDrain {
			t.Fatalf("round %d: the session came back after the right was drained", round)
		} else if now != first {
			came++
		}
		if err := w.o.Return(uid(0xc2), w.cut()); err == nil || session() != atDrain {
			t.Fatalf("round %d: a return under a stopped right: %v", round, err)
		}
		if _, err := right.Admit(); err == nil {
			t.Fatal(err)
		}
	}
	t.Logf("%d of 200 came back before the stop", came)
}
