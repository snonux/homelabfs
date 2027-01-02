package normalnode

import (
	"errors"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// Attack (review of cb5): a set proves its checkpoint but retires nothing. The loop measures the room of the view from the proven slot,
// so behind the set it thinks that there is room, though the view still has every claim. A full view then waits for the next tick of the
// interval (a minute in a daemon, 64 after failures). Without the set the loop makes room within about a second.
func TestReviewCb5FullViewBehindASetGetsRoomSoon(t *testing.T) {
	for _, set := range []bool{false, true} {
		name := map[bool]string{false: "control, no set", true: "a set"}[set]
		t.Run(name, func(t *testing.T) {
			w := newRetireWorld(t, 8930, 16)
			n, gate := withGate(w.clientWorld, w.p)
			w.p.o.Interval = time.Hour
			file := w.file(roleC, "file")
			w.file(roleB, "of B")
			for range 43 { // a burst between two looks of the loop, which come once a second
				if code := w.write(file); code != fsapi.OK {
					t.Fatal(code)
				}
			}
			w.net.settle()
			w.copies.feedAll()
			if set {
				if err := gate.Close(t.Context(), w.authority.Closure); err != nil {
					t.Fatal(err)
				}
				if _, err := n.CheckpointCapturer(gate.generation).Capture(t.Context(), w.authority.Closure); err != nil {
					t.Fatal(err)
				}
				if err := gate.Open(t.Context(), w.authority.Closure); err != nil {
					t.Fatal(err)
				}
			}
			more, code := w.fillAgain(file)
			t.Logf("%d writes more, then %v; %d claims, proven at %d", more, code, len(w.claims()), w.p.observed().ProvenCut)
			go w.p.runBeside(w.p.ctx, nil)
			began := time.Now()
			for time.Since(began) < 6*time.Second {
				if len(w.live()) < 16 {
					t.Logf("room after %v", time.Since(began))
					return
				}
				time.Sleep(20 * time.Millisecond)
			}
			t.Fatalf("no room within a minute: %d claims, %+v", len(w.claims()), w.p.observed())
		})
	}
}

// The same behind a disk that failed before: the failure of the last pass stays, as no pass of the loop follows the set, so a full view
// says NoSpace and not "later", though the disk works again and the set of it was CAPTURED.
func TestReviewCb5FullViewBehindASetAfterAFailure(t *testing.T) {
	for _, set := range []bool{false, true} {
		name := map[bool]string{false: "control, no set", true: "a set"}[set]
		t.Run(name, func(t *testing.T) {
			w := newRetireWorld(t, 8940, 16)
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
			fail := func(string) error { return errInjected }
			w.disk.step.Store(&fail)
			go w.p.runBeside(w.p.ctx, nil)
			w.until("the pass failed", func() bool { return errors.Is(w.p.observed().Err, errInjected) })
			w.disk.step.Store(nil)
			if set {
				if err := gate.Close(t.Context(), w.authority.Closure); err != nil {
					t.Fatal(err)
				}
				if _, err := n.CheckpointCapturer(gate.generation).Capture(t.Context(), w.authority.Closure); err != nil {
					t.Fatal(err)
				}
				if err := gate.Open(t.Context(), w.authority.Closure); err != nil {
					t.Fatal(err)
				}
			}
			began := time.Now()
			for time.Since(began) < 8*time.Second {
				if len(w.live()) < 16 {
					t.Logf("room after %v", time.Since(began))
					return
				}
				time.Sleep(20 * time.Millisecond)
			}
			more, code := w.fillAgain(file)
			t.Fatalf("no room within 8 s; %d writes more, then %v; %+v", more, code, w.p.observed())
		})
	}
}

// A view that is full when the barrier closes the gate. The loop spends its one look for this newest slot on a turn under the barrier, which
// does nothing. The set ends without a capture, and nothing asks for the next turn before the interval is over.
func TestReviewCb5FullViewBehindAnAbortedSet(t *testing.T) {
	for _, set := range []bool{false, true} {
		name := map[bool]string{false: "control, no set", true: "a set"}[set]
		t.Run(name, func(t *testing.T) {
			w := newRetireWorld(t, 8945, 16)
			_, gate := withGate(w.clientWorld, w.p)
			w.p.o.Interval = time.Hour
			_, code := w.full()
			if code != fsapi.Unavailable {
				t.Fatal(code)
			}
			if set {
				if err := gate.Close(t.Context(), w.authority.Closure); err != nil {
					t.Fatal(err)
				}
			}
			go w.p.runBeside(w.p.ctx, nil)
			time.Sleep(2500 * time.Millisecond) // the loop looks once a second
			if err := gate.Open(t.Context(), w.authority.Closure); err != nil {
				t.Fatal(err)
			}
			// far below the interval of an hour; on a loaded machine it took more than 6 s with the race detector
			for began := time.Now(); time.Since(began) < time.Minute; time.Sleep(20 * time.Millisecond) {
				if len(w.live()) < 16 {
					t.Logf("room after %v", time.Since(began))
					return
				}
			}
			t.Fatalf("no room within 6 s: %d claims, %+v", len(w.claims()), w.p.observed())
		})
	}
}
