package sequencer_test

import (
	"errors"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
)

// written adds up what A wrote into the stream of v from frame first on.
func (x *mixed) written(v record.UUID, first int) int {
	x.t.Helper()
	n := 0
	for _, ref := range x.ledgers[v].refs[first:] {
		raw, ok := x.frames.Frame(ref)
		if !ok {
			x.t.Fatalf("no frame %+v", ref)
		}
		n += len(raw)
	}
	return n
}

// A run asks for the bytes that its frames can have, not for the largest frame that
// there is (C5 of the review of 4a), and never writes more than it asked for: also with
// the longest list of groups, the longest path and a DECLINE of every phase.
func TestARunAsksForWhatItsFramesNeed(t *testing.T) {
	var groups []uint32
	for g := range uint32(1024) {
		groups = append(groups, 1<<20+g)
	}
	path := make([]string, 256)
	for i := range path {
		path[i] = strings.Repeat("n", 64) // 16 KiB together, the most there is
	}
	for name, c := range map[string]struct {
		groups []uint32
		path   []string
		limit  int
	}{
		"small":   {nil, []string{"a"}, 4 << 20},
		"groups":  {groups, []string{"a"}, 8 << 20},
		"largest": {groups, path, 8 << 20},
	} {
		for who, o := range map[string]record.Launch{"remote": launchO1, "owner": launchA} {
			t.Run(name+" "+who, func(t *testing.T) {
				x := newMixed(t)
				credentials := record.Credentials{UID: 1000, GID: 1000, Groups: c.groups}
				if err := x.seq.Together(func() error {
					if err := x.seq.OpenSession(o, x.op(o), x.session, credentials); err != nil {
						return err
					}
					return x.seq.PublishAffinity(o, []record.UUID{x.op(o), x.op(o)})
				}); err != nil {
					t.Fatal(err)
				}
				x.settle()
				x.plans.full = c.groups != nil
				declined := map[uint16]bool{}
				x.intercept = func(m origintxn.Message) bool {
					if m.Kind == origintxn.MsgGrant && !m.Memory && !declined[m.Grant.Kind] {
						declined[m.Grant.Kind] = true
						x.org[m.To].Decline = 1
					}
					return false
				}
				from := map[record.UUID]int{}
				for v, l := range x.ledgers {
					from[v], l.most = len(l.refs), 0
				}
				x.seq.Execute(origintxn.Request{Origin: o, Operation: x.op(o), Credentials: credentials,
					Original: record.OriginalRequest{Version: 1, ID: record.RequestID{Session: x.session, Number: 1}, Operation: 1, Replacement: 1,
						Source: record.Endpoint{Volume: volume, View: uid(55), Components: c.path}, Destination: record.Endpoint{Volume: second, View: uid(55), Components: c.path}}})
				x.settle()
				if len(x.replies) != 1 || x.replies[0].State != origintxn.Committed || len(declined) < 9 {
					t.Fatalf("replies %+v, declined %v", x.replies, declined)
				}
				for v, l := range x.ledgers {
					n := x.written(v, from[v])
					t.Logf("wrote %d of %d bytes", n, l.most)
					if n > l.most || l.most > c.limit || l.kept != 0 {
						t.Errorf("wrote %d bytes, asked for %d, at most %d wanted, %d still kept", n, l.most, c.limit, l.kept)
					}
				}
			})
		}
	}
}

// A plan that does not fit into what the run asked for is rejected before it is bound.
func TestAPlanBeyondTheRoomIsRejected(t *testing.T) {
	x := newMixed(t)
	x.setup(launchO1)
	x.settle()
	x.plans.extra = 256
	x.rename(launchO1, 1)
	x.settle()
	requireKinds(t, x.chain(), setupKinds, []uint16{record.TxnClaimKind, record.TxnResultKind})
	if len(x.replies) != 1 || x.replies[0].State != origintxn.Rejected || x.replies[0].Outcome.Code != uint16(fsapi.ResourceLimit) {
		t.Fatalf("replies %+v", x.replies)
	}
}

// The Machine itself holds a run to its bytes, whatever the engine counted. Nothing of
// the refused frame reaches the stream.
func TestATurnRefusesFramesBeyondItsRoom(t *testing.T) {
	x := newMixed(t)
	turn, err := x.machine.SubmitRun(origintxn.RunRequest{Origin: launchO1, Volume: volume, Operations: []record.UUID{uid(90)}, Slots: 1, Bytes: 10})
	if err != nil {
		t.Fatal(err)
	}
	x.step(sequencer.RunStarted)
	slot, _ := turn.Next()
	err = turn.Grant(slot, volume, func(uint64) ([]byte, record.NormalRef, error) { return make([]byte, 11), record.NormalRef{}, nil })
	if !errors.Is(err, fsapi.Invalid) || !strings.Contains(err.Error(), "beyond the run's room") || len(x.ledgers[volume].refs) != 0 || x.machine.Spent() {
		t.Fatalf("grant: %v, %d frames", err, len(x.ledgers[volume].refs))
	}
}

// What no trim can make room for does not wait: a run is refused with NoSpace, and a
// successor, whose first run nothing may pass, says so at each step.
func TestARunThatNeverFitsDoesNotWait(t *testing.T) {
	x := newMixed(t)
	x.ledgers[second].never = true
	first, err := x.machine.SubmitRun(origintxn.RunRequest{Origin: launchA, Volume: volume, Operations: []record.UUID{uid(90)}, Slots: 1, First: true})
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if _, err := x.machine.Step(t.Context()); !errors.Is(err, sequencer.ErrNeverFits) || errors.Is(err, sequencer.ErrPoisoned) {
			t.Fatalf("step: %v", err)
		}
	}
	if first.State() == origintxn.TurnRefused || x.ledgers[volume].kept != 0 {
		t.Fatalf("first run %v, %d bytes kept", first.State(), x.ledgers[volume].kept)
	}

	x = newMixed(t)
	x.ledgers[second].never = true
	if _, err := x.machine.SubmitRun(origintxn.RunRequest{Origin: launchO1, Volume: volume, Operations: []record.UUID{uid(90)}, Slots: 1}); err != nil {
		t.Fatal(err)
	}
	if e := x.step(sequencer.Denied); e.Code != fsapi.NoSpace {
		t.Fatalf("denied with %v", e.Code)
	}
}

// The end of a session, and DenyWaiting, take back a run that has its turn and no grant:
// its client hears it, the gate and the room are free. One with a grant stays.
func TestAHeldRunIsTakenBackOnlyWithoutAGrant(t *testing.T) {
	for name, back := range map[string]func(*mixed) error{
		"the session ends": func(x *mixed) error { return x.machine.Withdraw(uid(launchO1.Node[15] + 208)) },
		"room is needed":   func(x *mixed) error { _, err := x.machine.DenyWaiting(x.t.Context()); return err },
	} {
		t.Run(name, func(t *testing.T) {
			x := newMixed(t)
			x.setup(launchO1)
			x.settle()
			x.gate.wait = true
			x.rename(launchO1, 1)
			for range 2 {
				if _, err := x.advance(); err != nil {
					t.Fatal(err)
				}
			}
			if err := x.machine.Withdraw(uid(99)); err != nil || x.machine.Quiescent() {
				t.Fatalf("another session ended (%v), and the run is gone", err)
			}
			if err := back(x); err != nil {
				t.Fatal(err)
			}
			x.gate.wait = false
			x.settle()
			if len(x.replies) != 1 || x.replies[0].State != origintxn.Unknown || !x.machine.Quiescent() || x.gate.entered != 0 || len(x.gate.waiting) != 0 || x.ledgers[volume].kept+x.ledgers[second].kept != 0 {
				t.Fatalf("replies %+v, gate %+v", x.replies, x.gate)
			}
			requireKinds(t, x.chain(), setupKinds)

			x.intercept = func(m origintxn.Message) bool {
				return m.Kind == origintxn.MsgGrant && m.Grant.Kind == record.TxnBeginKind
			}
			x.rename(launchO1, 2)
			if _, err := x.advance(); err != nil {
				t.Fatal(err)
			}
			if err := back(x); err != nil {
				t.Fatal(err)
			}
			if _, ok := x.machine.Holder(); !ok || x.machine.Between() || len(x.replies) != 1 {
				t.Fatalf("a run with a grant was taken back: %+v", x.replies)
			}
		})
	}
}

// Only the runs of the session that ended go, also from the queue.
func TestAnEndedSessionTakesOnlyItsRuns(t *testing.T) {
	x := newMixed(t)
	x.setup(launchO1)
	x.settle()
	x.rename(launchO1, 1)
	x.rename(launchO2, 2)
	if err := x.machine.Withdraw(uid(launchO1.Node[15] + 208)); err != nil {
		t.Fatal(err)
	}
	x.settle()
	if len(x.replies) != 2 || x.replies[0].State != origintxn.Unknown || x.replies[1].State != origintxn.Committed || x.replies[1].ID.Request.Number != 2 {
		t.Fatalf("replies %+v", x.replies)
	}
}

// A successor's first run waits for room and keeps its place: it is not taken back, and
// a write goes only after it.
func TestTheFirstRunIsNotTakenBack(t *testing.T) {
	x := newMixed(t)
	x.ledgers[second].room = 0
	first, err := x.machine.SubmitRun(origintxn.RunRequest{Origin: launchA, Volume: volume, Operations: []record.UUID{uid(90)}, Slots: 1, First: true})
	if err != nil {
		t.Fatal(err)
	}
	x.write(launchO1, 1)
	for range 2 {
		if _, err := x.advance(); err != nil {
			t.Fatal(err)
		}
	}
	if denied, err := x.machine.DenyWaiting(t.Context()); denied || err != nil || first.State() == origintxn.TurnRefused || !x.machine.Between() {
		t.Fatalf("denied %v, %v, state %v", denied, err, first.State())
	}
	x.ledgers[second].room = 1 << 30
	x.step(sequencer.RunStarted)
	if first.State() != origintxn.TurnHeld || x.net.count("grant") != 0 {
		t.Fatal("the first run lost its place")
	}
}
