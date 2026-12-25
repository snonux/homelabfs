package normalnode

import (
	"encoding/binary"
	"runtime"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/sim"
)

// Review of r15 slice 4d-4c (bbcc224f), my own attacks. Report: REVIEW-r15-4d4c-look.md.

// P1 again, and now each time. If the release of a Machine's pins were two steps (drop what
// the Machine left; then mark it as gone), a step of the Machine between them would leave a
// pin for good. The window has no hook, but the mutex has a rule that opens it: a waiter
// that could not get a sync.Mutex for a millisecond is handed it at the next Unlock, before
// the goroutine that unlocks can take it again. So:
//
//   - the test has the lock of the stop, and a step of the Machine waits for it;
//   - the test unlocks and releases the pins at once, so the release gets the lock first;
//   - the release has very many pins to drop, which takes milliseconds: the step wakes,
//     finds the lock taken and asks for the hand-over;
//   - a release in two steps unlocks between them, the step gets the lock there and sets
//     its pin, and the mark comes too late for it.
//
// With the release in one step no order of the two leaves a pin, so this test cannot fail
// for a reason of timing. Against the two-step release (the code of 4d-4b put back, only
// to try this test) it failed in each of 30 runs, in every round, also under -race.
func TestLook4d4cAPinBetweenTheTwoStepsOfARelease(t *testing.T) {
	if runtime.GOMAXPROCS(0) < 2 {
		t.Skip("the step of the Machine needs a processor of its own while the release drops")
	}
	const many = 200000
	streams := make(map[record.UUID]record.OriginStream, many)
	first := make(map[record.UUID]uint64, many)
	for i := range many {
		var v record.UUID
		v[0] = 66
		binary.BigEndian.PutUint64(v[8:], uint64(i)+1)
		streams[v] = record.OriginStream{Volume: v, Origin: sim.UUID(66, "origin"), Journal: sim.UUID(66, "journal")}
		first[v] = 3
	}
	late := sim.UUID(66, "the volume of the step")
	lateStream := record.OriginStream{Volume: late, Origin: sim.UUID(66, "origin"), Journal: sim.UUID(66, "journal")}
	streams[late] = lateStream
	for round := range 3 {
		var stop CertificateStop
		set, release := stop.Stop(func(v record.UUID) record.OriginStream { return streams[v] })
		set(first)
		stop.mu.Lock()
		done := make(chan struct{})
		go func() {
			set(map[record.UUID]uint64{late: 7}) // a step of the Machine
			close(done)
		}()
		time.Sleep(20 * time.Millisecond) // the step waits, for longer than the mutex lets a waiter starve
		stop.mu.Unlock()
		release()
		<-done
		if pins := stop.pins(lateStream); len(pins) != 0 {
			t.Fatalf("round %d: a pin that was set between the steps of the release stayed: %+v", round, pins)
		}
		if n := len(stop.from); n != 0 {
			t.Fatalf("round %d: %d pins stayed behind the release", round, n)
		}
	}
}
