package barrier

import (
	"context"
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/snapshot"
)

// Tests of the transition abort (task 9b5): a set never completes after its
// authority changed.

var errChanged = errors.New("another authority is installed")

// The authority changes right after each step boundary, seen only through
// Config.Current: the set ends ABORTED(transition), never RELEASED, admission
// reopens and the pins of a cut set stay.
func TestAuthorityChangeEndsTheBarrier(t *testing.T) {
	for _, c := range []struct {
		at   Point
		want string
		pins int
	}{
		{PointRequested, "REQUESTED,ABORTED(transition)", 0},
		{PointGated, "REQUESTED,ABORTED(transition)", 0},
		{PointCaptured, "REQUESTED,ABORTED(transition)", 0},
		{PointCut, "REQUESTED,CUT,ABORTED(transition)", 2},
		{PointPinned, "REQUESTED,CUT,ABORTED(transition)", 2},
		{PointAck, "REQUESTED,CUT,ABORTED(transition)", 2},
	} {
		t.Run(string(c.at), func(t *testing.T) {
			w := newWorld(t, 1)
			set := id(0x51)
			var changed error
			w.m.cfg.Current = func() error { return changed }
			w.m.cfg.Crash = func(p Point) bool { // observes the boundary, crashes nothing
				if p == c.at {
					changed = errChanged
				}
				return false
			}
			w.start(set)
			if _, err := w.m.Advance(w.ctx); err != nil {
				t.Fatal(err)
			}
			if _, err := w.ackAll(set); refusal(err) != RefuseAborted {
				t.Fatalf("acks: %v", err)
			}
			if got := phases(w.records(set)); got != c.want || w.gate.closed || snapshotPins(w.pins.Pins()) != c.pins {
				t.Fatalf("records %s, gate closed %v, pins %d", got, w.gate.closed, snapshotPins(w.pins.Pins()))
			}
			allow := encodeAllowlist(t, allowlist())
			if _, err := w.m.Request(w.ctx, encodeRequest(t, request(t, id(0x52), allow)), allow); refusal(err) != RefuseAuthorityChanged {
				t.Fatalf("request under the old authority: %v", err)
			}
		})
	}
}

// The change is seen only by the check between the last hold-ack and
// RELEASED.
func TestAuthorityChangeAfterTheLastAck(t *testing.T) {
	w := newWorld(t, 1)
	set := id(0x51)
	w.held(set)
	acks := 0
	w.m.cfg.Crash = func(p Point) bool {
		if p == PointAck {
			acks++
		}
		return false
	}
	w.m.cfg.Current = func() error {
		if acks == len(allowlist().Entries) {
			return errChanged
		}
		return nil
	}
	if _, err := w.ackAll(set); refusal(err) != RefuseAborted || acks != len(allowlist().Entries) {
		t.Fatalf("last ack: %v after %d", err, acks)
	}
	if got := phases(w.records(set)); got != "REQUESTED,CUT,ABORTED(transition)" || w.gate.closed {
		t.Fatalf("records %s, gate closed %v", got, w.gate.closed)
	}
}

// Supersede ends a barrier in every waiting step, preempting a gate close and
// a capture that would run to their deadline.
func TestSupersedeEndsTheBarrier(t *testing.T) {
	set := id(0x51)
	for _, c := range []struct {
		name   string
		set    func(*serviceWorld)
		phase  string
		pinned bool
	}{
		{"gate", func(w *serviceWorld) { w.gate.block = make(chan struct{}) }, "REQUESTED", false},
		{"capture", func(w *serviceWorld) { w.capture.block = true }, "GATED", false},
		{"held", func(*serviceWorld) {}, "HELD", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := newServiceWorld(t)
			c.set(w)
			w.open(nil)
			w.start(set, long)
			w.await(set, c.phase)
			if err := w.s.Supersede(t.Context()); err != nil {
				t.Fatal(err)
			}
			w.wantAbort(w.await(set, "ABORTED"), "transition", c.pinned)
			if w.gate.isClosed() {
				t.Fatal("admission stayed closed")
			}
			if _, err := w.request(t.Context(), id(0x52), long); refusal(err) != RefuseAuthorityChanged {
				t.Fatalf("request after Supersede: %v", err)
			}
			if err := w.s.Supersede(t.Context()); err != nil {
				t.Fatalf("second Supersede: %v", err)
			}
		})
	}
}

// Supersede reports a record that could not be written; the retry ends the
// barrier, and the next service finds nothing to end with reason restart.
func TestSupersedeIsRetried(t *testing.T) {
	w := newServiceWorld(t)
	w.open(nil)
	set := id(0x51)
	w.start(set, long)
	w.await(set, "HELD")
	w.s.lock <- struct{}{}
	w.log.f = &faultFile{File: w.log.f, failSync: 1}
	<-w.s.lock
	if err := w.s.Supersede(t.Context()); !errors.Is(err, errFault) || !w.gate.isClosed() {
		t.Fatalf("supersede without its record: %v, gate closed %v", err, w.gate.isClosed())
	}
	if err := w.s.Supersede(t.Context()); err != nil {
		t.Fatal(err)
	}
	w.restartService()
	w.wantAbort(w.await(set, "ABORTED"), "transition", true)
}

// ctx bounds only the wait for the machine; a pin failure does not hide the
// durable abort.
func TestSupersedeBoundsAndPins(t *testing.T) {
	w := newServiceWorld(t)
	w.open(nil)
	set := id(0x51)
	w.start(set, long)
	w.await(set, "HELD")
	w.s.lock <- struct{}{}
	done, cancel := context.WithCancel(t.Context())
	cancel()
	err := w.s.Supersede(done)
	w.pins.fail = 1
	<-w.s.lock
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("supersede while a step runs: %v", err)
	}
	if err := w.s.Supersede(t.Context()); err != nil {
		t.Fatal(err)
	}
	w.wantAbort(w.await(set, "ABORTED"), "transition", true)
	eventually(t, "the driver installs the pins", func() bool { return w.pins.held() == 2 })
}

// A node that is not the sequencer reinstalls the pins of its log and writes
// nothing.
func TestReinstallPins(t *testing.T) {
	w := newWorld(t, 1)
	w.held(id(0x51))
	n := len(w.m.log.Entries())
	pins := &testPins{}
	if open, err := ReinstallPins(w.m.log, authority().Closure, pins); !open || err != nil || snapshotPins(pins.Pins()) != 2 || len(w.m.log.Entries()) != n {
		t.Fatalf("open %v, %v, %d pins, %d entries", open, err, snapshotPins(pins.Pins()), len(w.m.log.Entries()))
	}
	if _, err := w.m.Abort(w.ctx, id(0x51), snapshot.ReasonOperator); err != nil {
		t.Fatal(err)
	}
	if open, err := ReinstallPins(w.m.log, authority().Closure, &testPins{}); open || err != nil {
		t.Fatalf("ended set: open %v, %v", open, err)
	}
	if _, err := ReinstallPins(w.m.log, authority().Closure, &testPins{fail: 1}); err == nil {
		t.Fatal("a failed install was not reported")
	}
	if c, ok := LogClosure(w.m.log); !ok || c != authority().Closure {
		t.Fatalf("log closure %v %v", c, ok)
	}
	if _, ok := LogClosure(&Log{}); ok {
		t.Fatal("closure of an empty log")
	}
}
