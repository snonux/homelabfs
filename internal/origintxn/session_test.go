package origintxn

import (
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
)

func (w *world) retire(o record.Launch, through uint64) error {
	op := w.op()
	w.org[o].Own(op)
	return w.seq.RetireSession(o, op, w.session, through)
}

func (w *world) closeSession(o record.Launch) error {
	op := w.op()
	w.org[o].Own(op)
	return w.seq.CloseSession(o, op, w.session)
}

// answer sends a request again and returns the state of the reply.
func (w *world) answer(t testing.TB, number uint64) State {
	t.Helper()
	w.settle()
	w.submit(w.la, number)
	w.drain()
	for i := len(w.queue) - 1; i >= 0; i-- {
		if m := w.queue[i]; m.Kind == MsgReply && m.Reply.ID.Request.Number == number {
			return m.Reply.State
		}
	}
	return Pending
}

func openWorld(t testing.TB) *world {
	w := newWorld(newRig(t, BugNone))
	w.ready(w.lw)
	w.settle()
	return w
}

// A floor covers terminal requests only. From then on the number is unusable,
// also one that was never claimed, and the chain passes the graph rules.
func TestFloorRetiresTerminalRequestsOnly(t *testing.T) {
	w := openWorld(t)
	w.submit(w.lw, 1)
	w.submit(w.lw, 2)
	if err := w.retire(w.lw, 1); !errors.Is(err, ErrUnresolved) {
		t.Fatalf("an open request: %v", err)
	}
	w.settle()
	if err := w.retire(w.lw, 2000); !errors.Is(err, ErrFloorStep) {
		t.Fatalf("a long step: %v", err)
	}
	if err := w.retire(w.lw, 1); err != nil {
		t.Fatal(err)
	}
	if s := w.seq.Session(w.session); s.Floor != 0 || s.Target != 1 || s.Settled || !s.Open {
		t.Fatalf("before it is protected: %+v", s)
	}
	if err := w.retire(w.lw, 1); !errors.Is(err, ErrSessionState) {
		t.Fatalf("the same floor again: %v", err)
	}
	w.settle()
	if s := w.seq.Session(w.session); s.Floor != 1 || !s.Settled || !s.Open {
		t.Fatalf("%+v", s)
	}
	if a, b := w.answer(t, 1), w.answer(t, 2); a != Retired || b != Committed {
		t.Fatalf("answers %d, %d", a, b)
	}
	if err := w.retire(w.lw, 6); err != nil { // 3 to 6 were never used
		t.Fatal(err)
	}
	w.submit(w.lw, 5) // while the floor is under way: neither claimed nor queued behind it
	if _, known := w.seq.Progress(record.RequestID{Session: w.session, Number: 5}); known {
		t.Fatal("a request below a floor under way was admitted")
	}
	if s := w.answer(t, 5); s != Retired {
		t.Fatalf("an unused number below the floor: %d", s)
	}
	if s := w.answer(t, 7); s != Pending {
		t.Fatalf("a number above the floor: %d", s)
	}
	w.settle()
	if err := w.seq.Verify(); err != nil {
		t.Fatal(err)
	}
	if n := len(w.planner.visible); n != 3 {
		t.Fatalf("%d effects", n)
	}
}

func TestClosedSessionStaysClosed(t *testing.T) {
	w := openWorld(t)
	w.submit(w.lw, 1)
	w.settle()
	if err := w.closeSession(w.lw); !errors.Is(err, ErrUnresolved) {
		t.Fatalf("a request that is not retired: %v", err)
	}
	if err := w.seq.Together(func() error { return errors.Join(w.retire(w.lw, 1), w.closeSession(w.lw)) }); err != nil {
		t.Fatal(err)
	}
	if s := w.answer(t, 2); s != Retired {
		t.Fatalf("a request behind the close: %d", s)
	}
	for round := range 3 {
		s := w.seq.Session(w.session)
		if s.Open || !s.Closed || s.Floor != 1 || !s.Settled {
			t.Fatalf("round %d: %+v", round, s)
		}
		if err := w.retire(w.la, 3); !errors.Is(err, ErrSessionState) {
			t.Fatalf("a floor on it: %v", err)
		}
		if err := w.closeSession(w.la); !errors.Is(err, ErrSessionState) {
			t.Fatalf("a close on it: %v", err)
		}
		if err := w.seq.Verify(); err != nil {
			t.Fatal(err)
		}
		w.crash(w.la)
		if err := w.recover(w.la, w.lb); err != nil {
			t.Fatal(err)
		}
		if s := w.seq.Session(w.session); !s.Closed || s.Floor != 1 { // before a single message
			t.Fatalf("round %d, recovered: %+v", round, s)
		}
		w.settle()
	}
	if len(w.planner.visible) != 1 {
		t.Fatal("the retired effect is gone")
	}
}

// Requests 1 and 2, a floor after each, request 3 and a close, crashed in every
// state and again in the middle of the resumption. A floor or tombstone that
// was proven once is proven from the first moment of every successor.
func TestRetirementSurvivesACrashInEveryState(t *testing.T) {
	t.Parallel()
	begin := func(t testing.TB) (*world, func()) {
		w := newWorld(newRig(t, BugNone))
		w.ready(w.lw)
		next := uint64(1)
		var drive func()
		drive = func() { // the client: one step at a time, repeated until it holds
			s := w.seq.Session(w.session)
			rid := record.RequestID{Session: w.session, Number: next}
			switch {
			case s.Closed || !s.Open || !s.Settled || !w.seq.AffinityOpen() || w.seq.Resuming():
			case s.Floor >= 3:
				if err := w.closeSession(w.la); err != nil {
					t.Fatal(err)
				}
			case s.Floor >= next:
				next++
				drive()
			case w.told[rid].Outcome != nil:
				if err := w.retire(w.la, next); err != nil {
					t.Fatal(err)
				}
			default:
				if p, ok := w.seq.Progress(rid); !ok || p.Reply.Outcome != nil {
					w.submit(w.la, next)
				}
			}
		}
		return w, drive
	}
	run := func(w *world, drive func(), n int) (moved int) {
		for ; n < 0 || moved < n; moved++ {
			drive()
			if !w.move() {
				break
			}
			if s := w.seq.Session(w.session); s.Floor < w.floor || w.closed && !s.Closed {
				t.Fatalf("floor %d, closed %v became %+v", w.floor, w.closed, s)
			} else {
				w.floor, w.closed = s.Floor, s.Closed
			}
		}
		return moved
	}
	w, drive := begin(t)
	var points []int
	for n, last := 0, -1; ; n++ {
		if now := w.choices() + len(w.told); now != last {
			points, last = append(points, n), now
		}
		if run(w, drive, 1) == 0 {
			break
		}
	}
	if !w.closed || len(points) < 40 {
		t.Fatalf("closed %v, %d points", w.closed, len(points))
	}
	for i, at := range points {
		w, drive := begin(t)
		run(w, drive, at)
		w.crash(w.la)
		for _, second := range []int{4 + i*7%60, -1} {
			if err := w.recover(w.la, w.lb); err != nil {
				t.Fatalf("message %d: %v", at, err)
			}
			if s := w.seq.Session(w.session); s.Floor < w.floor || w.closed && !s.Closed {
				t.Fatalf("message %d: floor %d, closed %v became %+v", at, w.floor, w.closed, s)
			}
			if !w.seq.SessionOpen(w.session) && !w.seq.Session(w.session).Closed {
				w.settle()
				w.ready(w.la)
			}
			run(w, drive, second)
			if second >= 0 {
				w.crash(w.la)
			}
		}
		effects := 0 // a request bound but undecided at the crash was aborted
		for _, r := range w.told {
			if r.State == Committed {
				effects++
			}
		}
		if s := w.seq.Session(w.session); !s.Closed || s.Floor != 3 || w.seq.Resuming() || len(w.told) != 3 || len(w.planner.visible) != effects {
			t.Fatalf("message %d: %+v, %d effects", at, s, len(w.planner.visible))
		}
		if err := w.seq.Verify(); err != nil {
			t.Fatalf("message %d: %v", at, err)
		}
	}
}

// A journal in which a floor covers an open request, or a claim follows it, is
// not a history this engine wrote.
func TestRecoverRefusesARequestBelowTheFloor(t *testing.T) {
	w := openWorld(t)
	w.submit(w.lw, 1)
	w.settle()
	if err := w.retire(w.lw, 1); err != nil {
		t.Fatal(err)
	}
	w.settle()
	w.crash(w.la)
	in := w.input(w.next(w.la, w.lb))
	r, err := Recover(in)
	if err != nil {
		t.Fatal(err)
	}
	r.transactions[0].Outcome = nil
	if err := r.close(); !errors.Is(err, ErrContradiction) {
		t.Fatalf("an open request below the floor: %v", err)
	}
	r, err = Recover(in)
	if err != nil {
		t.Fatal(err)
	}
	step := r.sessions[0].floors[0]
	for name, f := range map[string]record.TxnFloor{
		"another previous floor": {PreviousFloor: 2, NewFloor: 3},
		"another repeated floor": {PreviousFloor: 0, NewFloor: 2},
	} {
		if err := r.addFloor(w.session, f, step.operation); !errors.Is(err, ErrContradiction) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if err := r.addFloor(w.session, record.TxnFloor{NewFloor: 1}, step.operation); err != nil || len(r.sessions[0].floors) != 1 {
		t.Errorf("the same floor again: %v", err)
	}
	if err := r.addFloor(fsapi.SessionID{}, record.TxnFloor{NewFloor: 1}, step.operation); !errors.Is(err, ErrContradiction) {
		t.Errorf("a floor of an unknown session: %v", err)
	}
}
