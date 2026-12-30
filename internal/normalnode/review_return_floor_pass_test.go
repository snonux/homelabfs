package normalnode

import (
	"context"
	"errors"
	"testing"
	"time"
)

// reviewWholeAbove wants A's memory to have each frame of both streams above its floor, and that
// its floor is a prefix of C's journal.
func (w *retireMount) reviewWholeAbove(what string) {
	t := w.retireWorld.t
	t.Helper()
	cl, b := w.closureOfA(), w.floor()
	whole := w.reviewWhole()
	reviewAbove(t, whole, &b.Floor)
	for _, f := range whole[b.At():] {
		if _, ok := cl.frames.Frame(f.Ref); !ok {
			t.Fatalf("%s: A lacks frame %d of C's stream above its floor at %d", what, f.Ref.Sequence, b.At())
		}
	}
}

// Review of 9d5: a step of a return interrupts a pass at each of its writes: while it publishes,
// before it proves, before the turn. A's memory reaches from its floor on at each moment, the
// pass says why it ended, and the next one does what it had to.
func TestReviewReturnInterruptsAPassAtEachWrite(t *testing.T) {
	gaveWay, whole := 0, 0
	for at := 0; ; at++ {
		w, f := newReturnMount(t, 90950, 8)
		for range 9 {
			w.writesSynced(f, "more")
		}
		w.net.settle()
		if err := errors.Join(w.copies.feed(roleC, nil), w.closureOfA().releasePublished()); err != nil {
			t.Fatal(err)
		}
		before := w.floor().Floor
		lease := &w.nodes[roleA].r.lease
		taken := make(chan error, 1)
		n, hit := 0, false
		hook := func(string) error {
			if n++; n-1 != at || hit {
				return nil
			}
			hit = true
			lease.mu.Lock()
			h := lease.holder
			lease.mu.Unlock()
			go func() {
				ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
				defer cancel()
				_, release, err := lease.takeOver(ctx)
				if err == nil {
					w.reviewWholeAbove("inside the step")
					release()
				}
				taken <- err
			}()
			<-h.ctx.Done()
			return nil
		}
		w.disk.step.Store(&hook)
		err := w.p.pass(t.Context())
		w.disk.step.Store(nil)
		if !hit {
			if at < 5 {
				t.Fatalf("a pass has %d writes", at)
			}
			break
		}
		if e := <-taken; e != nil {
			t.Fatalf("write %d: the step gets no lease: %v", at, e)
		}
		switch {
		case err == nil:
			whole++
		case errors.Is(err, errReturning):
			gaveWay++
		default:
			t.Fatalf("write %d: %v", at, err)
		}
		w.reviewWholeAbove("after the step")
		for range 3 {
			if err = w.p.pass(t.Context()); err != nil {
				t.Fatalf("write %d: the pass after that: %v", at, err)
			}
		}
		if now := w.floor().Floor; now.Slot <= before.Slot || w.p.contradiction != nil {
			t.Errorf("write %d: the floor stays at slot %d after more passes; kept: %v", at, now.Slot, w.p.observed().Kept)
		}
		w.reviewWholeAbove("after the next pass")
	}
	t.Logf("%d passes gave way, %d ended all the same", gaveWay, whole)
}

// Review of 9d5: while C is away each pass fails, and the loop is within the next one when C is
// back: that pass waits for the lease of the return's last step. What failed before must go
// all the same, or a full view says NoSpace after the return, and the end of the pass from
// before the return does not clear it either.
func TestReviewReturnClearsAFailureBesideAPass(t *testing.T) {
	p := &checkpointer{}
	p.passed(errInjected, p.returns)
	began := p.returns
	p.obs.Since = time.Now() // timed has begun
	p.cameBack()
	if err := p.failure(); err != nil {
		t.Errorf("right behind the return: %v", err)
	}
	p.obs.Since = time.Time{}
	p.passed(errors.Join(errReturning, errInjected), began)
	if err := p.failure(); err != nil {
		t.Errorf("after the pass that began before it: %v", err)
	}
}
