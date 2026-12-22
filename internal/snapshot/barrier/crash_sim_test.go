package barrier

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/snapshot"
)

var simSeeds = []uint64{1, 2, 3, 5, 8, 13, 21, 34}

// drive runs one barrier to its end, stopping at the first ErrCrash. ackN
// limits the hold-acks sent (len(entries) acks them all); a short count ends
// the barrier by the hold deadline instead.
func drive(w *world, set record.UUID, ackN int) error {
	allow := encodeAllowlist(w.t, allowlist())
	if _, err := w.m.Request(w.ctx, encodeRequest(w.t, request(w.t, set, allow)), allow); err != nil {
		return err
	}
	if _, err := w.m.Advance(w.ctx); err != nil {
		return err
	}
	for _, e := range allowlist().Entries[:ackN] {
		if _, err := w.m.HoldAck(w.ctx, ack(w.t, set, e)); err != nil {
			return err
		}
	}
	w.now += 60001 * time.Millisecond
	_, err := w.m.Advance(w.ctx)
	return err
}

// TestCrashAtEveryStepBoundary crashes A right after each durable or RAM
// step boundary of a barrier and restarts it on the same simulated disk.
// The restart never captures a second time and never releases early: a set
// that had not reached RELEASED ends ABORTED(restart), and a set that
// reached CUT keeps its SNAPSHOT pins.
func TestCrashAtEveryStepBoundary(t *testing.T) {
	all := len(allowlist().Entries)
	paths := []struct {
		name string
		acks int
	}{{"all acks", all}, {"missing ack", all - 1}}
	reached := map[Point]bool{}
	for _, path := range paths {
		for _, point := range AllPoints {
			for _, seed := range simSeeds {
				t.Run(fmt.Sprintf("%s/%s/seed%d", path.name, point, seed), func(t *testing.T) {
					if crashAt(t, seed, point, path.acks) {
						reached[point] = true
					}
				})
			}
		}
	}
	for _, p := range AllPoints {
		if !reached[p] {
			t.Errorf("no path crashed at %s", p)
		}
	}
}

func crashAt(t *testing.T, seed uint64, point Point, acks int) bool {
	w := newWorld(t, seed)
	set := id(0x51)
	hit := 0
	w.crash = func(p Point) bool {
		if p == point {
			hit++
			return hit == 1
		}
		return false
	}
	w.m.cfg.Crash = w.crash
	err := drive(w, set, acks)
	if !errors.Is(err, ErrCrash) {
		if hit == 0 {
			return false // this path never reaches the point (for example PointAck with every ack after an abort)
		}
		t.Fatalf("drive: %v", err)
	}
	before := phases(w.records(set))
	w.restart()
	after := w.records(set)
	if w.capture.calls > 1 {
		t.Fatalf("captured %d times", w.capture.calls)
	}
	last := after[len(after)-1]
	if !last.Phase.Terminal() {
		t.Fatalf("set not terminal after restart: %s", phases(after))
	}
	released := last.Phase == snapshot.PhaseReleased
	if released != (point == PointReleased) {
		t.Fatalf("crash at %s: records before %s, after %s", point, before, phases(after))
	}
	if !released && point != PointAborted && last.Reason != snapshot.ReasonRestart {
		t.Fatalf("crash at %s did not end in ABORTED(restart): %s", point, phases(after))
	}
	cut := false
	for _, b := range after {
		cut = cut || b.Phase == snapshot.PhaseCut
	}
	if cut != (snapshotPins(w.pins.Pins()) == 2) {
		t.Fatalf("crash at %s: CUT %v but pins %+v", point, cut, w.pins.Pins())
	}
	assertQuiescent(t, w, set, after)
	return true
}

// assertQuiescent checks that the restarted machine has nothing to resume:
// Advance captures nothing, a hold-ack is refused and changes nothing, and a
// second restart writes nothing.
func assertQuiescent(t *testing.T, w *world, set record.UUID, records []snapshot.Barrier) {
	t.Helper()
	calls := w.capture.calls
	if _, err := w.m.Advance(w.ctx); refusal(err) != RefuseNoBarrier {
		t.Fatalf("advance after restart: %v", err)
	}
	if _, err := w.m.HoldAck(w.ctx, ack(t, set, allowlist().Entries[0])); err == nil {
		t.Fatal("a hold-ack after restart was accepted")
	}
	if w.gate.closed {
		t.Fatal("a restart resumed the gate")
	}
	n := len(w.m.log.Entries())
	w.restart()
	if len(w.m.log.Entries()) != n || len(w.records(set)) != len(records) || w.capture.calls != calls {
		t.Fatal("a second restart wrote records or captured")
	}
}

// TestCrashDuringRecovery crashes the restarted A right after it wrote the
// restart abort and before it reopened the gate: the pins were held before
// the abort, and the next restart installs them again and writes no second
// abort.
func TestCrashDuringRecovery(t *testing.T) {
	for _, seed := range simSeeds {
		w := newWorld(t, seed)
		set := id(0x51)
		w.m.cfg.Crash = func(p Point) bool { return p == PointPinned }
		if err := drive(w, set, 0); !errors.Is(err, ErrCrash) {
			t.Fatalf("drive: %v", err)
		}
		w.sim.Crash()
		w.pins = &testPins{}
		w.crash = func(p Point) bool { return p == PointRecovered }
		l, err := OpenLog(w.ctx, w.sim, "barrier.log", stream(nodeA))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := Open(w.ctx, l, w.config()); !errors.Is(err, ErrCrash) {
			t.Fatalf("recovery crash: %v", err)
		}
		if snapshotPins(w.pins.Pins()) != 2 {
			t.Fatal("no pins at the injected crash")
		}
		w.restart()
		if got := phases(w.records(set)); got != "REQUESTED,CUT,ABORTED(restart)" || snapshotPins(w.pins.Pins()) != 2 {
			t.Fatalf("seed %d: records %s pins %+v", seed, got, w.pins.Pins())
		}
	}
}
