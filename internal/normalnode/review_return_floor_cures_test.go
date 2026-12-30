package normalnode

import (
	"errors"
	"testing"
	"time"
)

// Review of the cures of 9d5: a flush has begun before A's latch and waits for the stream, which
// the step with the seal has. It writes nothing behind the seal once it gets its turn.
func TestReviewFlushThatWaitsForTheSealWritesNothing(t *testing.T) {
	w := newReleaseWorld(t, 9961)
	w.writes(roleC, "one")
	w.net.settle()
	c := w.lifetime(142)
	if err := w.feed(roleC, nil); err != nil {
		t.Fatal(err)
	}
	own, flushed := c.round.own, make(chan error, 1)
	next := own.Next()
	if err := own.Exclusive(t.Context(), func() error {
		go func() { flushed <- c.round.flush(t.Context()) }()
		time.Sleep(50 * time.Millisecond) // it is at the lock
		c.repl.excluded.Store(&restartLatch{node: w.nodes[roleC].launch.Node})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := <-flushed; err != nil || own.Next() != next {
		t.Fatalf("%d frames behind the seal: %v", own.Next()-next, err)
	}
	c.repl.excluded.Store(nil)
	if w.confirms(c); own.Next() == next {
		t.Fatal("it wrote nothing after the return either")
	}
}

// Review of the cures of 9d5: a return hides no failure that is still there, and no pass that hangs.
func TestReviewReturnHidesNoLaterFailure(t *testing.T) {
	p := &checkpointer{}
	p.passed(errInjected, p.returns)
	p.cameBack()
	if p.passed(errInjected, p.returns); !errors.Is(p.failure(), errInjected) {
		t.Error("the same failure after the return is not said")
	}
	p.obs.Err, p.obs.Since = errPassLate, time.Now()
	if p.cameBack(); !errors.Is(p.obs.Err, errPassLate) {
		t.Error("the return hides a pass that hangs")
	}
	p.obs.Since = time.Time{}
	if p.cameBack(); p.obs.Err != nil {
		t.Error("late, and no pass runs")
	}
}
