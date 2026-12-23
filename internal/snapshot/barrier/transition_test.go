package barrier

import (
	"errors"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/retention"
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

// Under HELD the change ends the set at the next step without any ack, and at
// an ack that is not the last: neither waits for the check before RELEASED.
func TestAuthorityChangeUnderHeld(t *testing.T) {
	for _, byAck := range []bool{false, true} {
		w := newWorld(t, 1)
		set := id(0x51)
		w.held(set)
		w.m.cfg.Current = func() error { return errChanged }
		if byAck {
			if _, err := w.m.HoldAck(w.ctx, ack(t, set, allowlist().Entries[0])); refusal(err) != RefuseAborted {
				t.Fatalf("the first ack: %v", err)
			}
		} else if st, err := w.m.Advance(w.ctx); err != nil || st.Phase != "ABORTED" {
			t.Fatalf("the next step: %+v %v", st, err)
		}
		if got := phases(w.records(set)); got != "REQUESTED,CUT,ABORTED(transition)" || w.gate.closed || len(w.log().Entries()) != 3 {
			t.Fatalf("by ack %v: records %s, %d entries, gate closed %v", byAck, got, len(w.log().Entries()), w.gate.closed)
		}
	}
}

// Service.Pins fails from the moment a CUT may be durable until its pins are
// installed, and again after a failed install until the retry.
func TestServicePinsAreKnownOnlyWhenInstalled(t *testing.T) {
	w := newServiceWorld(t)
	during, installs := []error{}, 0
	var s *Service
	table := func() (int, error) {
		pins, err := s.Pins(func() []retention.Pin { w.pins.mu.Lock(); defer w.pins.mu.Unlock(); return w.pins.pins.Pins() })
		return snapshotPins(pins), err
	}
	w.open(nil)
	s = w.s
	if n, err := table(); n != 0 || err != nil {
		t.Fatalf("no set: %d %v", n, err)
	}
	w.pins.during = func() { // under the machine's lock
		_, err := table()
		during, installs = append(during, err), installs+1
	}
	w.pins.fail = 2
	set := id(0x51)
	w.start(set, long)
	w.await(set, "HELD")
	if n, err := table(); n != 2 || err != nil {
		t.Fatalf("held: %d %v", n, err)
	}
	s.Close()
	if installs < 3 || slices.Contains(during, nil) {
		t.Fatalf("%d installs; pins were known during one: %v", installs, during)
	}
}

// Another install ends the service in every waiting step, preempting a gate
// close and a capture that would run to their deadline. The closed service
// writes nothing; the next one of the same process ends the set with
// ABORTED(transition) and reopens admission.
func TestReplacedServiceEndsTheBarrier(t *testing.T) {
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
			n := len(w.log.Entries())
			w.s.Close()
			if len(w.log.Entries()) != n || c.phase != "REQUESTED" && !w.gate.isClosed() {
				t.Fatalf("Close wrote %d records, gate closed %v", len(w.log.Entries())-n, w.gate.isClosed())
			}
			w.replaced = true
			w.restartService()
			w.wantAbort(w.await(set, "ABORTED"), "transition", c.pinned)
			if w.gate.isClosed() {
				t.Fatal("admission stayed closed")
			}
		})
	}
}

// A node that is not the sequencer installs the pins of the records it knows
// and writes nothing.
func TestReinstallPins(t *testing.T) {
	w := newWorld(t, 1)
	w.held(id(0x51))
	n := len(w.log().Entries())
	pins := &testPins{}
	if err := ReinstallPins(w.log().Entries(), pins); err != nil || snapshotPins(pins.Pins()) != 2 || len(w.log().Entries()) != n {
		t.Fatalf("%v, %d pins, %d entries", err, snapshotPins(pins.Pins()), len(w.log().Entries()))
	}
	if err := ReinstallPins(w.log().Entries(), &testPins{fail: 1}); err == nil {
		t.Fatal("a failed install was not reported")
	}
	if err := ReinstallPins(nil, &testPins{}); err != nil {
		t.Fatalf("no records: %v", err)
	}
}
