package normalnode

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// ofASet closes the gate, captures and opens it.
func (w *retireWorld) ofASet(n *Node, gate SnapshotGate) {
	w.t.Helper()
	if err := gate.Close(w.t.Context(), w.authority.Closure); err != nil {
		w.t.Fatal(err)
	}
	_, err := n.CheckpointCapturer(gate.generation).Capture(w.t.Context(), w.authority.Closure)
	if err = errors.Join(err, gate.Open(w.t.Context(), w.authority.Closure)); err != nil {
		w.t.Fatal(err)
	}
}

// roomWithin waits until the view has fewer than claims claims. The loop promises fewer than twice the slots that make a checkpoint due: what is
// written while its turn runs stays for the next one.
func (w *retireWorld) roomWithin(d time.Duration, claims int) bool {
	for began := time.Now(); time.Since(began) < d; time.Sleep(20 * time.Millisecond) {
		if len(w.live()) < claims {
			w.t.Logf("room after %v", time.Since(began))
			return true
		}
	}
	return false
}

// Attack (second look at cb5): the turn that the loop owes behind a set fails once, for a copy that cannot be listed. The debt is gone with
// it, and the set moved the mark from which the room is measured.
func TestReviewCb5TheOwedTurnFailsOnce(t *testing.T) {
	for _, set := range []bool{false, true} {
		t.Run(map[bool]string{false: "control, no set", true: "a set"}[set], func(t *testing.T) {
			w := newRetireWorld(t, 8960, 16)
			n, gate := withGate(w.clientWorld, w.p)
			w.p.o.Interval = time.Hour
			file := w.file(roleC, "file")
			w.file(roleB, "of B")
			for range 43 {
				if code := w.write(file); code != fsapi.OK {
					t.Fatal(code)
				}
			}
			w.net.settle()
			w.copies.feedAll()
			if set {
				w.ofASet(n, gate)
			}
			streams, failed := w.p.o.Streams, atomic.Bool{}
			w.p.o.Streams = func(ctx context.Context, a record.NormalAuthority) ([]CheckpointStream, error) {
				if failed.CompareAndSwap(false, true) {
					return nil, errInjected
				}
				return streams(ctx, a)
			}
			go w.p.runBeside(w.p.ctx, nil)
			w.until("the turn failed", func() bool { return errors.Is(w.p.observed().Err, errInjected) })
			more, code := w.fillAgain(file)
			if !w.roomWithin(6*time.Second, 2*16) {
				t.Fatalf("no room within 6 s; %d writes more, then %v; %+v", more, code, w.p.observed())
			}
			if code := w.write(file); code != fsapi.OK {
				t.Fatalf("a write behind it: %v", code)
			}
		})
	}
}

// The turn behind a set ends well but keeps the claims, as a copy is a moment behind. The room still counts from before the set, so a view that
// gets full asks for another turn, long before the interval.
func TestAGoodTurnBehindASetThatKeepsTheClaims(t *testing.T) {
	w := newRetireWorld(t, 8963, 16)
	n, gate := withGate(w.clientWorld, w.p)
	w.p.o.Interval = time.Hour
	file := w.file(roleC, "file")
	w.file(roleB, "of B")
	for range 43 {
		if code := w.write(file); code != fsapi.OK {
			t.Fatal(code)
		}
	}
	w.net.settle()
	w.copies.feedAll()
	w.ofASet(n, gate)
	w.p.owes.Store(false) // as the loop does right before the turn
	w.without(func() {
		if err := w.p.timed(t.Context()); err != nil {
			t.Fatal(err)
		}
	})
	if o := w.p.observed(); !errors.Is(o.Kept, errKept) || len(w.live()) != 45 {
		t.Fatalf("%d claims, %+v", len(w.live()), o)
	}
	go w.p.runBeside(w.p.ctx, nil)
	more, code := w.fillAgain(file)
	if !w.roomWithin(6*time.Second, 2*16) {
		t.Fatalf("no room within 6 s; %d writes more, then %v; %+v", more, code, w.p.observed())
	}
	if code := w.write(file); code != fsapi.OK {
		t.Fatalf("a write behind it: %v", code)
	}
}

// The loop runs while sets come and go faster than it looks: each set ends, and the view gets its room.
func TestReviewCb5ShortHoldsBesideTheLoop(t *testing.T) {
	w := newRetireWorld(t, 8961, 16)
	n, gate := withGate(w.clientWorld, w.p)
	w.p.o.Interval = time.Hour
	w.fed(20)
	go w.p.runBeside(w.p.ctx, nil)
	for end := time.Now().Add(2500 * time.Millisecond); time.Now().Before(end); time.Sleep(3 * time.Millisecond) {
		w.ofASet(n, gate)
	}
	if !w.roomWithin(3*time.Second, 16) {
		t.Fatalf("%+v", w.p.observed())
	}
	time.Sleep(1200 * time.Millisecond)
	before := w.p.observed().Passes
	time.Sleep(2500 * time.Millisecond)
	if now := w.p.observed().Passes; now != before || now > 6 {
		t.Fatalf("the loop spins: %d turns, then %d", before, now)
	}
}

// The gate closes between the look of the loop and its turn: the turn does nothing and stays owed. No turn comes while the set is held, and
// a stop of the node does not wait for the release.
func TestReviewCb5TheGateClosesBeforeTheTurn(t *testing.T) {
	w := newRetireWorld(t, 8962, 16)
	_, gate := withGate(w.clientWorld, w.p)
	w.p.o.Interval = time.Millisecond
	w.fed(20)
	if err := gate.Close(t.Context(), w.authority.Closure); err != nil {
		t.Fatal(err)
	}
	w.mustPass(w.p)
	if !w.p.owes.Load() || len(w.live()) != 20 {
		t.Fatal("not owed, or the turn did something")
	}
	go w.p.runBeside(w.p.ctx, nil)
	time.Sleep(2200 * time.Millisecond)
	if o := w.p.observed(); o.Passes != 0 || len(w.live()) != 20 {
		t.Fatalf("a turn under the barrier: %+v", o)
	}
	began := time.Now()
	w.p.cancel()
	select {
	case <-w.p.done:
	case <-time.After(5 * time.Second):
	}
	if d := time.Since(began); d > time.Second {
		t.Fatalf("the stop took %v", d)
	}
}
