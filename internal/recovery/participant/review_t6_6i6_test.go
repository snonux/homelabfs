package participant

// Review of T6 slice 6i-6 (777a4bba). See REVIEW-ad5-t6-5.md, part 22.

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// The attempt that has the reservation gets an answer to each step while two others go on asking, one that lost its
// reservation and one without a right. They ask until it has them all, so nothing here depends on how fast the
// machine is. TestTwoAskersOnTheirSessions says nothing of this since 6i-6: there everybody may be BUSY until the end.
func TestReviewT66i6AnAskerIsAnsweredBesideTheOthers(t *testing.T) {
	etcd, _, _, door := contested(t)
	s, w := sessionsOf(t, door)
	self := launch(nodeA, life1)
	owners := []record.Launch{launch(nodeB, life1), launch(nodeC, life1)}
	counters := []uint64{etcd.reserve(t, id(40), owners[0]), etcd.reserve(t, id(41), owners[1])}
	requestsOf := func(n int) (out []Request) {
		for _, step := range fourSteps {
			out = append(out, under(t, attemptAt(t, byte(40+n), step, self, counters[n])))
		}
		return out
	}
	var answered atomic.Bool
	var others sync.WaitGroup
	for i, from := range []record.Launch{owners[0], launch(nodeC, life2)} {
		c, requests := dialled(t, s, from), requestsOf(i)
		others.Go(func() {
			for !answered.Load() {
				for _, r := range requests {
					c.in <- c.message(r)
					if back := <-c.out; back.Payload != nil {
						if _, ok := back.Payload.(record.StepAnswer); ok {
							t.Errorf("asker %d gets an answer", i)
						}
					}
				}
			}
		})
	}
	c, busy := dialled(t, s, owners[1]), 0
	deadline := time.Now().Add(2 * time.Minute)
	for _, r := range requestsOf(1) {
		for {
			c.in <- c.message(r)
			if _, ok := (<-c.out).Payload.(record.StepAnswer); ok {
				break
			}
			if busy++; time.Now().After(deadline) {
				t.Errorf("no answer to step %#x", r.Key.Code)
				break
			}
		}
	}
	answered.Store(true)
	others.Wait()
	if t.Logf("told to ask again %d times", busy); w.count() != 0 {
		t.Fatal(w.events)
	}
}
