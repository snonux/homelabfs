package etcdgate

// Attacks of the independent review of T13 (docs/reviews/REVIEW-ad5-t13.md). A test with Shows in its name passes while the
// finding is there; the cure turns it round.

import (
	"context"
	"encoding/hex"
	"errors"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/recovery/fence"
)

// I3 installs the successor before I4 activates it (part 06). A look between the two takes the attempt that made this very authority for
// a foreign one, and ends the gate of the successor for good.
func TestReviewT13ShowsTheSuccessorEndsBeforeItsActivation(t *testing.T) {
	w := newWorld(t).opened()
	w.reserve(40)
	w.round()
	w.is(Superseded)
	look, err := w.reader.GateLook(t.Context(), id(5), id(4))
	if err != nil {
		t.Fatal(err)
	}
	h := look.Reservation.Reservation.History
	next := authorityOf(3, 4, h)
	hash := hashOf(t, next)
	w.node.authority, w.node.hash, w.node.epoch, w.node.term = next, hash, h.Epoch, h.CoordinatorTerm // I3
	w.round()
	if _, err := w.controller.Activate(t.Context(), coord.ActivateRequest{Attempt: id(40), Authority: hex.EncodeToString(hash[:]), Manifest: strings.Repeat("b1", 32), Sequencer: coordLaunch(launch(3)), Partner: coordLaunch(launch(4)),
		Activations: []coord.MemberRevision{{Volume: id(5), Revision: look.Activation.Revision}}}); err != nil {
		t.Fatal(err)
	}
	for range 5 {
		w.round()
	}
	if s := w.k.Status(); s.State != Superseded || w.node.ended != hash {
		t.Fatalf("cured: %+v", s)
	}
}

// Whoever hears of the opening and does not return keeps the Keeper from every later look, and the gate stays open without etcd.
// In the daemon that is a line of the log to a standard error that nobody reads.
func TestReviewT13ShowsABlockedListenerKeepsTheGateOpen(t *testing.T) {
	w := newWorld(t)
	w.register()
	free, opened := make(chan struct{}), make(chan struct{})
	w.k.cfg.Changed = func(s Status) {
		if s.State == Open {
			close(opened)
			<-free
		}
	}
	w.k.cfg.Pause = time.Millisecond
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); w.k.Run(ctx) }()
	<-opened
	w.etcd.SetQuorum(false)
	time.Sleep(200 * time.Millisecond) // two hundred looks
	s := w.k.Status()
	cancel()
	close(free)
	<-done
	if s.State != Open {
		t.Fatalf("cured: %+v", s)
	}
}

// The detection of an attempt whose write fails is never written: the promise of part 08 holds only for a gate that is not superseded.
// Nothing opens by it.
func TestReviewT13ShowsASupersededDetectionIsNotWrittenLater(t *testing.T) {
	w := newWorld(t).opened()
	w.reserve(40)
	w.disk.fail = 1
	for range 5 {
		w.round()
		w.is(Superseded)
	}
	if n := len(w.log.Records()); n != 0 {
		t.Fatalf("cured: %d records", n)
	}
}

// chaos is one history of faults. seen is what the last look that etcd answered had.
type chaos struct {
	*world
	rng  *rand.Rand
	seen *coord.GateLook
	fail int // looks to fail, though etcd answers others
}

func (c *chaos) GateLook(ctx context.Context, volume, node fsapi.UUID) (coord.GateLook, error) {
	c.seen = nil
	if c.fail > 0 {
		c.fail--
		return coord.GateLook{}, errors.New("a look that is lost")
	}
	look, err := c.world.GateLook(ctx, volume, node)
	if err == nil {
		c.seen = &look
	}
	return look, err
}

func (c *chaos) fault() {
	switch c.rng.IntN(12) {
	case 0, 1:
		c.etcd.SetQuorum(false)
	case 2, 3, 4:
		c.etcd.SetQuorum(true)
	case 5:
		c.recorder.SetPartition(true)
	case 6:
		c.recorder.SetPartition(false)
	case 7:
		c.recorder.LoseNextCommitReply()
	case 8:
		c.disk.fail, c.disk.crash = 1+c.rng.IntN(4), c.rng.IntN(3) == 0
	case 9:
		c.disk.fail = 0
	case 10:
		c.fail = 1 + c.rng.IntN(2)
	case 11:
		if c.rng.IntN(3) == 0 {
			c.disk.Crash()
			c.disk.fail, c.disk.crash = 0, false
			c.node.life++
			c.start()
			c.k.cfg.Reader = c
		}
	}
}

// check is what has to hold after each round. before is the state ahead of it.
func (c *chaos) check(seed uint64, before string) {
	c.t.Helper()
	s := c.k.Status()
	isOpen := c.node.open == c.node.hash
	if isOpen != (s.State == Open) {
		c.t.Fatalf("seed %d: the status is %s and the gate open is %t", seed, s.State, isOpen)
	}
	if !isOpen {
		return
	}
	if c.seen == nil {
		c.t.Fatalf("seed %d: open after a look that failed", seed)
	}
	if r := c.seen.Reservation; r != nil && r.Reservation.Attempt != c.seen.Activation.Activation.Attempt {
		c.t.Fatalf("seed %d: open beside an attempt", seed)
	}
	if before != Closed {
		return
	}
	// The disk of this launch ends with one whole outage, and etcd has exactly its withdrawal.
	var own []fence.Record
	for _, r := range c.log.Records() {
		if r.Launch == c.node.Local() {
			own = append(own, r)
		}
	}
	if n := len(own); n < 3 || own[n-1].Kind != fence.Withdrawn || own[n-2].Kind != fence.FenceRequested || own[n-3].Kind != fence.Detected || own[n-1].Ref != own[n-2].Ordinal || own[n-2].Ref != own[n-3].Ordinal {
		c.t.Fatalf("seed %d: opened over %+v", seed, own)
	}
	last := own[len(own)-1]
	if w := c.seen.Withdrawal; w == nil || w.Withdrawal.Ordinal != last.Ordinal || w.Withdrawal.Request != last.Ref || w.Withdrawal.Node.Incarnation != last.Launch.Incarnation {
		c.t.Fatalf("seed %d: opened with %+v in etcd and %+v on the disk", seed, c.seen.Withdrawal, last)
	}
}

// Faults in any order: the gate is never open after a look that failed, never without its withdrawal on both sides, and once
// all is well again it opens within a few rounds. With an attempt it never opens again.
func TestReviewT13FaultsInAnyOrder(t *testing.T) {
	reopened := 0
	for seed := range uint64(400) {
		w := newWorld(t).opened()
		c := &chaos{world: w, rng: rand.New(rand.NewPCG(seed, 13))}
		w.k.cfg.Reader = c
		for range 40 {
			c.fault()
			before := c.k.Status().State
			c.round()
			c.check(seed, before)
			if before == Closed && c.k.Status().State == Open {
				reopened++
			}
		}
		c.etcd.SetQuorum(true)
		c.recorder.SetPartition(false)
		c.disk.fail, c.disk.crash, c.fail = 0, false, 0
		if seed%2 == 0 {
			c.reserve(40)
			for range 5 {
				c.round()
			}
			c.is(Superseded)
			continue
		}
		for range 4 {
			before := c.k.Status().State
			c.round()
			c.check(seed, before)
		}
		if s := c.k.Status(); s.State != Open {
			t.Fatalf("seed %d: all is well and the gate stays %+v; %v", seed, s, c.kinds())
		}
	}
	if reopened < 300 {
		t.Fatalf("only %d openings after a closing", reopened)
	}
	t.Logf("%d openings after a closing", reopened)
}

// Hundreds of short outages: the log stays bounded, the ordinals go on, and the last one opens again, also over a restart.
func TestReviewT13Flapping(t *testing.T) {
	w := newWorld(t).opened()
	for n := range 300 {
		w.etcd.SetQuorum(false)
		w.round()
		w.is(Closed)
		w.etcd.SetQuorum(true)
		w.round()
		w.is(Open)
		if n%97 == 96 {
			w.disk.Crash()
			w.node.life++
			w.start()
			w.round()
			w.is(Open)
		}
	}
	if n := len(w.log.Records()); n > 96 || !slices.Equal(w.kinds()[n-3:], oneOutage) {
		t.Fatalf("%d records", n)
	}
}

// Another launch of the node records at the same moment, with the same ordinals: that opens nothing here, and the next round does.
func TestReviewT13AnotherLaunchRecorded(t *testing.T) {
	w := newWorld(t).opened()
	w.etcd.SetQuorum(false)
	w.round()
	w.etcd.SetQuorum(true)
	w.k.cfg.Recorder = beforeRecord{w.recorder.Client, func() {
		look, err := w.controller.GateLook(t.Context(), id(5), id(4))
		if err != nil {
			t.Fatal(err)
		}
		a := look.Activation.Activation
		other := coord.Withdrawal{Format: 1, Cluster: id(1), Volume: id(5), Authority: a.Authority, Node: coord.Launch{Node: id(4), Incarnation: id(99)}, Request: 2, Ordinal: 3}
		if err := w.controller.RecordWithdrawal(t.Context(), look, other); err != nil {
			t.Fatal(err)
		}
	}}
	w.round()
	w.is(Closed) // a conflict, and the record of the other launch is no acknowledgement
	w.round()
	w.is(Open)
	if look, err := w.reader.GateLook(t.Context(), id(5), id(4)); err != nil || look.Withdrawal.Withdrawal.Node.Incarnation != w.node.Local().Incarnation {
		t.Fatalf("%+v, %v", look.Withdrawal, err)
	}
}
