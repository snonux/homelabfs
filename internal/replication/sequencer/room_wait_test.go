package sequencer_test

import (
	"errors"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
)

func lookForRoom(t *testing.T, m *sequencer.Machine, elapsed time.Duration) {
	t.Helper()
	if err := m.AnswerRoomWait(t.Context(), time.Time{}.Add(elapsed), time.Second); err != nil {
		t.Fatal(err)
	}
}

// A blind source lets A stage before it refuses the grant. After taking
// back that candidate, the next request must still get the first slot.
func TestRoomWaitReleasesAnUnwrittenCandidate(t *testing.T) {
	f := newFixture(t)
	source := &blindSource{full: true}
	f.shared = newAllocator(t, f, source)
	f.rebuildMachine(f.shared)
	op := f.submitOn(uid(90), launchO1, 1)
	if _, err := f.machine.Step(t.Context()); !errors.Is(err, segment.ErrNoRoom) {
		t.Fatal(err)
	}
	lookForRoom(t, f.machine, 0)
	lookForRoom(t, f.machine, time.Second)
	if r := f.net.last(t, "reply"); r.reply.Operation != op || r.reply.State != 6 || !f.machine.Quiescent() || len(source.frames) != 0 {
		t.Fatalf("refused append: %+v", r)
	}
	source.full = false
	f.submitOn(uid(91), launchO2, 2)
	if e := f.step(sequencer.Granted); e.Slot.Serial != 1 || e.Grant.Sequence != 1 {
		t.Fatalf("first grant: %+v", e)
	}
	f.origin(launchO2).complete(true)
}

func TestRoomWaitRestartsAfterWithdrawal(t *testing.T) {
	f := newFixture(t)
	source := &fullSource{full: true}
	f.shared = newAllocator(t, f, source)
	f.rebuildMachine(f.shared)
	f.submitOn(uid(90), launchO1, 1)
	f.step(sequencer.Waiting)
	lookForRoom(t, f.machine, 0)
	f.withdraw(uid(90))
	next := f.submitOn(uid(91), launchO2, 2)
	f.step(sequencer.Waiting)
	lookForRoom(t, f.machine, time.Second)
	lookForRoom(t, f.machine, 2*time.Second-1)
	if len(f.net.sent) != 0 || !f.machine.InUse(next) {
		t.Fatal("the old request's deadline denied the new one")
	}
	source.full = false
	f.step(sequencer.Granted)
	lookForRoom(t, f.machine, 2*time.Second)
	if f.net.count("reply") != 0 || !f.machine.InUse(next) {
		t.Fatal("denied a grant")
	}
	f.origin(launchO2).complete(true)
}
