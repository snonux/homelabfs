package daemoncli

import (
	"fmt"
	"math/rand/v2"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// Review of 9d5 slice 2a over real daemons.

// C writes without a pause (and B too, or not) and stops cleanly at a random
// moment. The slot must end: B goes on.
func TestR9d5bWriterStops(t *testing.T) {
	for _, busyB := range []bool{true, false} {
		tally := map[string]int{}
		for i := range r9Trials(t, 12) {
			s := newClientCluster(t)
			s.run(retentionServeOptions)
			file := s.must(2, createCommand(s.root(2), "file")).Attr.Object
			var stop atomic.Bool
			var wg sync.WaitGroup
			lastC, lastB := "-", "-"
			wg.Go(func() {
				for ok := true; ok && !stop.Load(); ok = lastC == "ok" {
					lastC = s.r9Write(2, file, 8*time.Second)
				}
			})
			if busyB {
				wg.Go(func() {
					for ok := true; ok && !stop.Load(); ok = lastB == "ok" {
						lastB = s.r9Write(1, file, 8*time.Second)
					}
				})
			}
			time.Sleep(time.Duration(100+37*i%100) * time.Millisecond)
			if i%2 == 0 {
				stop.Store(true)
			}
			began := time.Now()
			s.stopOne(2)
			took := time.Since(began)
			stop.Store(true)
			wg.Wait()
			after := s.r9Write(1, file, 8*time.Second)
			if after != "ok" || took > 2*time.Second {
				t.Errorf("trial %d: C stopped in %v; C: %s; B: %s, after: %s; A: %v", i, took, lastC, lastB, after, s.serves[0].node.Carrier().LastError())
			}
			tally[fmt.Sprintf("C %s, B %s, after %s", lastC, lastB, after)]++
			s.stop()
		}
		t.Logf("B busy %v: %v", busyB, tally)
	}
}

// Both B and C write without a pause while A's sessions with either or both are
// cut at random moments. Every call ends in a bounded time, and both go on.
func TestR9d5bCutsUnderLoad(t *testing.T) {
	s := newClientCluster(t)
	s.run(retentionServeOptions)
	file := s.must(2, createCommand(s.root(2), "file")).Attr.Object
	var stop atomic.Bool
	var wg sync.WaitGroup
	var tally [3]map[string]int
	var longest [3]time.Duration
	for m := 1; m <= 2; m++ {
		tally[m] = map[string]int{}
		wg.Go(func() {
			for !stop.Load() {
				began := time.Now()
				tally[m][s.r9Write(m, file, 20*time.Second)]++
				longest[m] = max(longest[m], time.Since(began))
				time.Sleep(60 * time.Millisecond)
			}
		})
	}
	id := s.serves[0].node.Identity()
	for i := range 8 {
		time.Sleep(time.Duration(100+rand.IntN(200)) * time.Millisecond)
		for m := 1; m <= 2; m++ {
			if i%3 == 0 || i%3 == m {
				if err := s.serves[m].node.Transport().ExpectIncarnation(id.Node, id.Incarnation); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
	stop.Store(true)
	wg.Wait()
	s.await("A has no late slot", func() bool { return s.serves[0].node.Replication().SlotWait() == nil })
	t.Logf("B %v, longest %v; C %v, longest %v", tally[1], longest[1], tally[2], longest[2])
	for m := 1; m <= 2; m++ {
		s.await("writes go on", func() bool {
			code := s.r9Write(m, file, 8*time.Second)
			return code == "ok" || code == fsapi.NoSpace.Error()
		})
	}
}
