package sequencer_test

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Review of r15 slice 4d-4 (0858cadd), my own attacks. Report: REVIEW-r15-4d4-look.md.

// lookRename is rename with the direction given, so that runs in a row all have work.
func (w *crashWorld) lookRename(o *crashNode, number uint64) {
	from, to := record.Endpoint{Volume: volume, View: uid(55), Components: []string{"a"}}, record.Endpoint{Volume: second, View: uid(55), Components: []string{"b"}}
	if number%2 == 0 {
		from, to = to, from
	}
	r := origintxn.Request{Origin: o.launch, Session: uid(byte(220 + o.at)), Operation: w.op(o), Credentials: record.Credentials{UID: 1000, GID: 1000},
		Original: record.OriginalRequest{Version: 1, ID: record.RequestID{Session: w.session, Number: number}, Operation: 1, Replacement: 1, Source: from, Destination: to}}
	w.requests[number] = r
	w.seq.Execute(r)
}

// lookReserve is the reserve of A's stream of v.
func (w *crashWorld) lookReserve(v record.UUID) segment.ReserveState {
	w.t.Helper()
	a := w.nodes[inA]
	a.mu.Lock()
	defer a.mu.Unlock()
	src, err := a.source(w.journal(a.launch.Node, v))
	if err != nil {
		w.t.Fatal(err)
	}
	return src.Reserve()
}

// Attack 1, two runs and more: the room of a run is known by the kind of its frames, not by
// the run. So a frame that an ended run still owes could take the room of the next one, and
// a slot that an ended run leaves open is owed for ever. Here runs of A's own follow each
// other, one by one and two at a time, alone and with other work that takes all it may
// between any two steps. Each run ends or is refused before its first grant; after each
// one nothing is owed in either stream of A; and without other work the stream never gets
// too full for the next one.
func TestLook4d4RunsInARow(t *testing.T) {
	for _, pairs := range []bool{false, true} {
		for _, fill := range []int{0, 1, 1 << 20} {
			t.Run(fmt.Sprintf("pairs %v, fill %d", pairs, fill), func(t *testing.T) {
				t.Parallel()
				w := aFullA(t, func() error { return nil })
				done, refused := 0, 0
				for number := uint64(1); number <= 12; number++ {
					before := len(w.slots())
					_ = before
					w.lookRename(w.nodes[inA], number)
					last := number
					if pairs {
						number++
						last = number
						w.lookRename(w.nodes[inA], number)
					}
					for w.move() {
						if fill > 0 {
							w.fill(volume, fill)
							w.fill(second, fill)
						}
					}
					if w.seq.Err() != nil || w.errs() != "" {
						t.Fatalf("request %d: engine %v, %s", number, w.seq.Err(), w.errs())
					}
					first := last
					if pairs {
						first--
					}
					granted := 0
					for n := first; n <= last; n++ {
						switch told := w.told[n]; {
						case told.State == origintxn.Committed:
							done++
							granted += 12
						case told.State == origintxn.Unknown: // refused before its first grant
							refused++
						default:
							t.Fatalf("request %d: %+v", n, told)
						}
					}
					if got := len(w.slots()) - before; got != granted {
						t.Fatalf("requests %d to %d: %d slots, and %d of runs that ended", first, last, got, granted)
					}
					for _, v := range []record.UUID{volume, second} {
						if r := w.lookReserve(v); r.Open != 0 || r.Owed != 0 || r.Short {
							t.Fatalf("after request %d the stream of %x still owes: %+v", number, v[15], r)
						}
					}
				}
				t.Logf("%d done, %d refused", done, refused)
				if done == 0 && fill <= 1 || fill == 0 && done < 6 {
					t.Fatalf("only %d runs went to their end", done)
				}
			})
		}
	}
}

// Attack on RunGate with a successor: the gate answers for runs of A's own only, and a
// first run is asked again and again, never refused. A successor's first run carries what
// an earlier authority left, whose origin is an earlier launch. Here A, with the daemon's
// gate, dies at the steps of a rename of its own, and the next A (the same node, or B) has
// the daemon's gate too. The run that resumes must get through the gate: else a decided
// COMMIT stays unfinished and A refuses every read, for good.
func TestLook4d4TheGateAndASuccessorsFirstRun(t *testing.T) {
	for _, next := range [][2]int{{inA, inB}, {inB, inA}} {
		t.Run(fmt.Sprintf("next A is node %d", next[0]), func(t *testing.T) {
			t.Parallel()
			resumed, unfinished := 0, 0
			for k := 1; ; k += 3 {
				w := aFullA(t, func() error { return nil })
				w.rename(w.nodes[inA], 1)
				ended := false
				for range k {
					ended = ended || !w.move()
				}
				w.crash(w.nodes[inA])
				decided := w.decisions()
				if err := w.takeover(next[0], next[1]); err != nil {
					t.Fatalf("after message %d: %v", k, err)
				}
				for range 3000 {
					if !w.move() {
						break
					}
				}
				if err := w.machine.Unfinished(); err != nil {
					unfinished++
					t.Errorf("after message %d (decided %v) the successor does not finish: %v; the gate: %v", k, decided, err, w.gate.(interface{ Refused() error }).Refused())
					continue
				}
				// as crashWorld.finish, but all through the new A: the gate takes no work of others
				now := w.node(w.authority.Sequencer)
				if w.seq.Err() != nil || w.errs() != "" || w.seq.Resuming() || w.plans.shut {
					t.Fatalf("after message %d: engine %v, %s, resuming %v", k, w.seq.Err(), w.errs(), w.seq.Resuming())
				}
				if !w.seq.SessionOpen(w.session) || !w.seq.AffinityOpen() {
					w.setup(now)
					w.settle()
				}
				w.rename(now, 1)
				w.settle()
				visible := 0
				for _, n := range w.plans.visible {
					if n == 1 {
						visible++
					}
				}
				told, ok := w.told[1]
				commit, fixed := decided[1]
				if !ok || (told.State == origintxn.Committed) != (visible == 1) || visible > 1 || fixed && commit != (told.State == origintxn.Committed) {
					t.Fatalf("after message %d: answer %+v (%v), visible %d times, decided %v (%v); engine %v, %s; gate %v", k, told.State, ok, visible, commit, fixed, w.seq.Err(), w.errs(), w.gate.(interface{ Refused() error }).Refused())
				}
				w.slots()
				resumed++
				if ended || unfinished > 2 {
					break
				}
			}
			t.Logf("%d resumed, %d left unfinished", resumed, unfinished)
		})
	}
}

// Attack on settleRefused for what an earlier authority left: after the successor's first
// run was taken back, every question about the recovered session, in any order and again,
// gets "not known here now" and never an answer that the next authority would break: no
// REJECTED, no CLOSED, no READY, no NOT FOUND for the request that was committed. A session
// that nobody ever protected may be rejected. The next authority then has all of it, and
// what was asked meanwhile changed nothing.
func TestLook4d4QuestionsAfterTheFirstRunWasTakenBack(t *testing.T) {
	now := time.Unix(1000, 0)
	s := newCrashService(t, 4, vfs.Lose, func(w *crashWorld) { w.now = func() time.Time { return now } })
	if out := servedAnswer(s, s.service.RegisterSession(s.client)); out.State != fsapi.SessionReady {
		t.Fatalf("%+v", out)
	}
	if out := servedAnswer(s, s.move(1, here, there)); out.State != fsapi.Committed {
		t.Fatalf("%+v", out)
	}
	s.w.crash(s.w.nodes[inA])
	s.next(inA)
	step := func() { // no message goes through, so B's word never comes
		t.Helper()
		a := s.w.nodes[inA]
		a.mu.Lock()
		defer a.mu.Unlock()
		if _, err := s.w.machine.Step(t.Context()); err != nil {
			t.Fatal(err)
		}
		if _, err := s.w.machine.AnswerOverdue(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	other := s.w.session
	other.Nonce = uid(77)
	stranger, err := fsapi.NewSessionRequest(other, owner)
	if err != nil {
		t.Fatal(err)
	}
	closing, err := fsapi.NewRetirementRequest(s.client, 0, true)
	if err != nil {
		t.Fatal(err)
	}
	floor, err := fsapi.NewRetirementRequest(s.client, 1, false)
	if err != nil {
		t.Fatal(err)
	}
	status, err := fsapi.NewIdentityRequest(s.client, 1)
	if err != nil {
		t.Fatal(err)
	}
	// nobody waits for the session when the run is taken back: only a retirement does
	early := s.service.RetireSession(closing)
	step()
	s.service.Advance()
	now = now.Add(sequencer.HolderWait)
	for range 5 {
		step()
		s.service.Advance()
	}
	if len(s.w.slots()) != 0 {
		t.Fatalf("slots %v", s.w.slots())
	}
	ask := func(round int) {
		t.Helper()
		for name, c := range map[string]*fsapi.Completion[fsapi.SessionOutcome]{"close": s.service.RetireSession(closing), "floor": s.service.RetireSession(floor), "register": s.service.RegisterSession(s.client), "the early close": early} {
			for range 3 {
				step()
				s.service.Advance()
			}
			if !isDone(c.Done()) {
				t.Errorf("round %d, %s: no answer", round, name)
				continue
			}
			if out, _ := c.Wait(t.Context()); out.State != fsapi.SessionIndeterminate && out.State != fsapi.SessionPending {
				t.Errorf("round %d, %s of the recovered session: %+v", round, name, out)
			}
		}
		for name, c := range map[string]*fsapi.Completion[fsapi.TransactionOutcome]{"status of 1": s.service.GetStatus(status), "1 again": s.move(1, here, there), "3": s.move(3, there, here)} {
			for range 3 {
				step()
				s.service.Advance()
			}
			if !isDone(c.Done()) {
				t.Errorf("round %d, %s: no answer", round, name)
				continue
			}
			out, _ := c.Wait(t.Context())
			if name != "3" && out.State == fsapi.Committed {
				continue // true, and nobody can break it
			}
			if out.State != fsapi.Indeterminate {
				t.Errorf("round %d, %s: %+v", round, name, out)
			}
		}
		c := s.service.RegisterSession(stranger)
		for range 3 {
			step()
			s.service.Advance()
		}
		if !isDone(c.Done()) {
			t.Errorf("round %d: the new session has no answer", round)
		} else if out, _ := c.Wait(t.Context()); out.State == fsapi.SessionReady || out.State == fsapi.SessionClosed {
			t.Errorf("round %d: a session that nobody protected: %+v", round, out)
		}
	}
	ask(1)
	ask(2)
	if isDone(s.service.Resumed()) || s.service.Err() != nil {
		t.Fatalf("resumed, or failed: %v", s.service.Err())
	}
	if len(s.w.slots()) != 0 {
		t.Fatalf("the questions were granted slots: %v", s.w.slots())
	}
	s.w.crash(s.w.nodes[inA])
	s.next(inC)
	s.until(func() bool { return isDone(s.service.Resumed()) })
	if out := servedAnswer(s, s.service.RegisterSession(s.client)); out.State != fsapi.SessionReady {
		t.Fatalf("the recovered session at the next authority: %+v", out)
	}
	if out := servedAnswer(s, s.move(1, here, there)); out.State != fsapi.Committed || s.at() != "there" {
		t.Fatalf("request 1 at the next authority: %+v, the file is %s", out, s.at())
	}
	if out := servedAnswer(s, s.move(3, there, here)); out.State != fsapi.Committed || s.at() != "here" {
		t.Fatalf("request 3 at the next authority: %+v, the file is %s", out, s.at())
	}
	if out := servedAnswer(s, s.service.RegisterSession(stranger)); out.State != fsapi.SessionReady {
		t.Fatalf("the new session at the next authority: %+v", out)
	}
}

// lookGate is the daemon's gate behind a cache domain's word, which no view of these worlds
// has: while no is set it refuses as RunGate does for a domain that is not clean.
type lookGate struct {
	origintxn.Gate
	no *error
}

func (g lookGate) Enter(r origintxn.RunRequest) (bool, error) {
	if *g.no != nil && r.Transaction {
		return false, *g.no
	}
	return g.Gate.Enter(r)
}

// Attack on checkHolder and AnswerOverdue: can a healthy A refuse every read for ever? A
// successor's first run with a decided COMMIT is never taken back, and while it is not
// over nobody reads. The gate lets it wait, for a cache domain that is not clean for
// example. Here it waits so for longer than HolderWait, with a write behind it: nothing is
// granted, the run stays, and as soon as the gate says yes the run ends and A reads and
// writes again. So it ends if the domain gets clean without a write through A; who makes
// it clean is 4d-4b's. What A says meanwhile does not name the gate (G1 of the report).
func TestLook4d4ADecidedFirstRunWaitsAtTheGate(t *testing.T) {
	dirty := errors.New("dirty data")
	waited := 0
	for k := 20; k < 90 && waited < 3; k += 2 {
		now := time.Unix(1000, 0)
		var no error
		w := newCrashWorldWith(t, simulated(t, 5, vfs.Lose), func(w *crashWorld) {
			w.now = func() time.Time { return now }
			w.gates = func() (origintxn.Gate, error) {
				g, err := normalnode.NewRunGate(normalnode.RunGateConfig{View: w.f.view, Machine: w.machine})
				return lookGate{g, &no}, err
			}
		})
		w.settle()
		w.setup(w.nodes[inA])
		w.settle()
		w.rename(w.nodes[inA], 1)
		for range k {
			w.move()
		}
		w.crash(w.nodes[inA])
		decided := w.decisions()
		no = dirty
		if err := w.takeover(inA, inB); err != nil {
			t.Fatalf("after message %d: %v", k, err)
		}
		if w.machine.Unfinished() == nil {
			continue // nothing decided without its result at this step
		}
		waited++
		if commit, fixed := decided[1]; !fixed || !commit {
			t.Fatalf("after message %d: unfinished, but decided %v (%v)", k, commit, fixed)
		}
		for range 200 {
			if !w.move() {
				break
			}
		}
		before := len(w.slots())
		w.write(w.nodes[inO2])
		now = now.Add(2 * sequencer.HolderWait)
		for range 20 {
			a := w.nodes[inA]
			a.mu.Lock()
			_, err := w.machine.AnswerOverdue(t.Context())
			a.mu.Unlock()
			if err != nil {
				t.Fatalf("after message %d: %v", k, err)
			}
			w.move()
		}
		err := w.machine.Unfinished()
		if err == nil || len(w.slots()) != before || w.seq.Err() != nil {
			t.Fatalf("after message %d, at the gate: unfinished %v, new slots %v, engine %v", k, err, w.slots()[before:], w.seq.Err())
		}
		if waited == 1 {
			t.Logf("after message %d A says: %v", k, err)
		}
		no = nil
		w.settle()
		if err := w.machine.Unfinished(); err != nil || w.seq.Err() != nil || w.errs() != "" {
			t.Fatalf("after message %d, through the gate: unfinished %v, engine %v, %s", k, err, w.seq.Err(), w.errs())
		}
		visible := 0
		for _, n := range w.plans.visible {
			if n == 1 {
				visible++
			}
		}
		if visible != 1 {
			t.Fatalf("after message %d: the decided rename is visible %d times", k, visible)
		}
		w.write(w.nodes[inO2])
		w.settle()
		if kinds := w.slots(); kinds[len(kinds)-1] != record.NormalGrantKind {
			t.Fatalf("after message %d: no write after the run: %v", k, kinds)
		}
	}
	if waited == 0 {
		t.Fatal("no step left a decided COMMIT without its result")
	}
}
