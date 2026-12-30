//go:build linux

package daemoncli

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/normalnode"
)

// slowReader makes one look of C at the coordinator slow, in place of a slow disk:
// both stand between A's reply to STATUS and C's report, or after A took C.
type slowReader struct {
	*coord.Client
	when  func() bool
	delay time.Duration
	slept atomic.Bool
}

func (r *slowReader) Observe(ctx context.Context, v record.UUID) (coord.Observation, error) {
	if r.when() && r.slept.CompareAndSwap(false, true) {
		select {
		case <-ctx.Done():
		case <-time.After(r.delay):
		}
	}
	return r.Client.Observe(ctx, v)
}

func reviewSlowReturn(t *testing.T, afterA bool, factor float64) {
	x, m, o := restartLab(t)
	file := x.create(0, "file")
	if st := x.write(0, file, "kept"); st != 0 {
		t.Fatal(st)
	}
	auth := x.serves[0].node.Replication().Authorizer()
	c := nodeOf(t, x.configs[2])
	old, _ := auth.Expected(c)
	x.stopOne(2)
	x.await("A's word", func() bool { return strings.Contains(x.logs[0].String(), "node C is gone") })
	d := orderedConnection(t, m, coord.Daemon)
	looks := 0
	r := &slowReader{Client: d, delay: time.Duration(factor * float64(o.timeout)), when: func() bool {
		if afterA {
			pin, ok := auth.Expected(c)
			return ok && pin != old
		}
		looks++
		return looks > 1 // the first is the hint before the handshake, if it uses Observe
	}}
	o.grants, o.activations, o.restart = d, r, true
	o.replicaBoot = func() string { return strings.Repeat("0", 31) + "8" }
	began := time.Now()
	x.startOne(2, o)
	t.Logf("slept %v; the pass took %v with a time limit of %v", r.slept.Load(), time.Since(began), o.timeout)
	for _, l := range strings.Split(x.logs[2].String(), "\n") {
		if strings.Contains(l, "restart") {
			t.Log("C: " + l)
		}
	}
	waits, st := x.reviewWaits(file, 10*time.Second)
	if waits || st != 0 {
		t.Errorf("a slow return is lost: waits=%v status=%d", waits, st)
	}
}

func TestReview2SlowBeforeTheReport(t *testing.T) { reviewSlowReturn(t, false, 1.5) }
func TestReview2SlowAfterA(t *testing.T)          { reviewSlowReturn(t, true, 1.5) }

var _ normalnode.ActivationReader = (*slowReader)(nil)

// A gives up on C, which asked for its return and then stopped. It must not say that C is
// back. A start of C that never asked A leaves A waiting: TestReviewLaunchThatNeverReachedA.
func TestReview2AGivesUpWithoutSayingBack(t *testing.T) {
	x, m, o := restartLab(t)
	x.create(0, "file")
	x.stopOne(2)
	x.await("A's word", func() bool { return strings.Contains(x.logs[0].String(), "node C is gone") })
	looks := 0
	d := orderedConnection(t, m, coord.Daemon)
	r := &slowReader{Client: d, delay: 10 * o.timeout, when: func() bool { looks++; return looks > 1 }}
	o.grants, o.activations, o.restart = d, r, true
	o.replicaBoot = func() string { return strings.Repeat("0", 31) + "8" }
	x.startOne(2, o)
	// The stop waits for that look, longer than A waits for the return. In a real stop C is gone at once.
	x.await("C between A's answer and its report", r.slept.Load)
	x.stopOne(2)
	x.limit = 8 * o.timeout
	x.await("the end at A", func() bool { return strings.Contains(x.logs[0].String(), labOver) })
	if _, said, _ := strings.Cut(x.logs[0].String(), "node C is gone"); strings.Contains(said, "node C is back") {
		t.Errorf("A says that C is back, and it is not: %s", said)
	}
}
