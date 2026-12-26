package sequencer_test

import (
	"errors"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
)

// The grant was installed before the send failed. A timeout and a lost
// session cannot undo it, and the resend must name the same journal frame.
func TestReviewQwaitGrantSendFailed(t *testing.T) {
	f := newFixture(t)
	source := &fullSource{full: true}
	f.shared = newAllocator(t, f, source)
	f.rebuildMachine(f.shared)
	op := f.submitOn(uid(81), launchO1, 1)
	f.step(sequencer.Waiting)
	lookForRoom(t, f.machine, 0)
	source.full, f.net.fail = false, true
	e, err := f.machine.Step(t.Context())
	if !errors.Is(err, fsapi.Unavailable) || e.Kind != sequencer.Granted {
		t.Fatalf("grant send: %+v, %v", e, err)
	}
	f.net.fail = false
	f.withdraw(uid(81))
	lookForRoom(t, f.machine, time.Hour)
	f.wantIssued("after the old deadline", 1)
	if c := f.machine.CancelFrom(launchO1, op); c.Grant == nil || *c.Grant != e.Grant {
		t.Fatalf("outstanding grant lost: %+v", c)
	}
	if err := f.machine.Resend(t.Context()); err != nil {
		t.Fatal(err)
	}
	ref, _ := decodeGrant(t, f.net.last(t, "grant").frame)
	if ref != e.Grant || len(source.frames) != 1 || f.net.count("reply") != 0 {
		t.Fatal("resend wrote or changed a grant, or the timeout denied one")
	}
	f.origin(launchO1).complete(false)
}

// Both timeout replies are lost. A retry of the look cannot make either
// request run, even if the full journal now has room.
func TestReviewQwaitLostAnswers(t *testing.T) {
	f := newFixture(t)
	source := &blindSource{full: true}
	f.shared = newAllocator(t, f, source)
	f.rebuildMachine(f.shared)
	head := f.submitOn(uid(81), launchO1, 1)
	if _, err := f.machine.Step(t.Context()); !errors.Is(err, segment.ErrNoRoom) {
		t.Fatal(err)
	}
	next := f.submitOn(uid(82), launchO2, 2)
	lookForRoom(t, f.machine, 0)
	f.net.fail = true
	if err := f.machine.AnswerRoomWait(t.Context(), time.Time{}.Add(time.Second), time.Second); !errors.Is(err, fsapi.Unavailable) {
		t.Fatalf("lost deliveries: %v", err)
	}
	f.net.fail, source.full = false, false
	lookForRoom(t, f.machine, 2*time.Second)
	f.step(sequencer.Idle)
	if f.machine.InUse(head) || f.machine.InUse(next) || !f.machine.Quiescent() || len(source.frames) != 0 {
		t.Fatal("a timed-out operation was still live after delivery failed")
	}
	f.wantIssued("after both lost replies", 0)
	f.submitOn(uid(83), launchO1, 3)
	f.step(sequencer.Granted)
	f.origin(launchO1).complete(true)
}

// A retry after room returns has an uncertain end. Even far past the
// deadline it must not be reported as a refusal before grant.
func TestReviewQwaitUncertainInstall(t *testing.T) {
	f := newFixture(t)
	source := &tornSource{fullSource: fullSource{full: true}}
	f.shared = newAllocator(t, f, source)
	f.rebuildMachine(f.shared)
	op := f.submitOn(uid(81), launchO1, 1)
	f.step(sequencer.Waiting)
	lookForRoom(t, f.machine, 0)
	source.full = false
	if _, err := f.machine.Step(t.Context()); !errors.Is(err, sequencer.ErrPoisoned) {
		t.Fatal(err)
	}
	lookForRoom(t, f.machine, time.Hour)
	f.wantUnknown("timeout after uncertainty")
	if !f.machine.InUse(op) || len(f.net.sent) != 0 {
		t.Fatal("forgot or answered an uncertain install")
	}
}
