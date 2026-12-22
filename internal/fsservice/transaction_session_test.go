package fsservice

import (
	"runtime"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/txconformance"
)

func (f *txFixture) retire(through uint64, end bool) *fsapi.Completion[fsapi.SessionOutcome] {
	f.t.Helper()
	r, err := fsapi.NewRetirementRequest(f.session, through, end)
	if err != nil {
		f.t.Fatal(err)
	}
	return f.RetireSession(r)
}

func (f *txFixture) wantSession(what string, out fsapi.SessionOutcome, state fsapi.SessionState, floor uint64, code fsapi.TransactionCode) {
	f.t.Helper()
	if out.Session != f.session.Session() || out.State != state || out.RetiredThrough != floor || out.Code != code {
		f.t.Fatalf("%s: %+v, want state %d, floor %d, code %d", what, out, state, floor, code)
	}
}

func (f *txFixture) wantRetired(what string, number uint64) {
	f.t.Helper()
	again := f.request(number, fsapi.Rename, one("d/f"), two("t/existing"), txconformance.User, replace)
	for _, out := range []fsapi.TransactionOutcome{wait(f.t, f.Execute(again)), wait(f.t, f.GetStatus(f.identity(number))), wait(f.t, f.TransactionService.Cancel(f.identity(number)))} {
		if out.State != fsapi.RetiredID {
			f.t.Fatalf("%s: request %d: %+v", what, number, out)
		}
	}
}

func TestTransactionSessionRetirement(t *testing.T) {
	f := openTx(t, nil, func(c *TransactionConfig) { c.Requests = 2 })
	before := f.before()
	f.HoldApply()
	open := f.Execute(f.move())
	f.idle()
	f.wantSession("an open request", wait(t, f.retire(1, false)), fsapi.SessionPending, 0, 0)
	f.release()
	if out := wait(t, open); out.State != fsapi.Committed {
		t.Fatalf("%+v", out)
	}
	link := f.request(2, fsapi.Link, two("t/existing"), two("z"), txconformance.User, nil)
	if out := wait(t, f.Execute(link)); out.State != fsapi.Committed {
		t.Fatalf("%+v", out)
	}
	third := f.request(3, fsapi.Link, two("t/existing"), two("y"), txconformance.User, nil)
	if out := wait(t, f.Execute(third)); out.Code != fsapi.ResourceLimit {
		t.Fatalf("beyond the capacity: %+v", out)
	}
	f.wantSession("a long step", wait(t, f.retire(1025, false)), fsapi.SessionRejected, 0, fsapi.ResourceLimit)
	f.wantSession("a close before the retirement", wait(t, f.retire(1, true)), fsapi.SessionPending, 0, 0)
	f.wantSession("the first request", wait(t, f.retire(1, false)), fsapi.SessionReady, 1, 0)
	f.wantRetired("retired", 1)
	f.wantSession("a retry", wait(t, f.retire(1, false)), fsapi.SessionReady, 1, 0)
	f.wantSession("a registration retry", wait(t, f.RegisterSession(f.session)), fsapi.SessionReady, 1, 0)
	if out := wait(t, f.Execute(third)); out.State != fsapi.Committed {
		t.Fatalf("the floor frees no capacity: %+v", out)
	}
	if out := wait(t, f.GetStatus(f.identity(2))); out.State != fsapi.Committed {
		t.Fatalf("an unretired request: %+v", out)
	}
	f.wantSession("the close", wait(t, f.retire(5, true)), fsapi.SessionClosed, 5, 0)
	for round := range 2 {
		for _, number := range []uint64{1, 3, 5, 6} {
			f.wantRetired("closed", number)
		}
		f.wantSession("registered again", wait(t, f.RegisterSession(f.session)), fsapi.SessionClosed, 5, 0)
		f.wantSession("closed again", wait(t, f.retire(9, true)), fsapi.SessionClosed, 5, 0)
		if done, _ := f.effectOf(before); !done || !f.Quiescent() || f.verifyGraph() != nil {
			t.Fatalf("round %d: done %v, %v", round, done, f.verifyGraph())
		}
		if err := f.Restart(); err != nil {
			t.Fatal(err)
		}
	}
}

// effectOf is effect for a view in which the moved file has gained names.
func (f *txFixture) effectOf(before txconformance.State) (done, shut bool) {
	now := f.before()
	_, atSource := now.Entries[one("d/f")]
	return !atSource && now.Entries[two("t/existing")] == before.Entries[one("d/f")], false
}

// A crash at every message of a floor and a close: a floor that was reported is
// there from the start, and the repeated request finishes.
func TestTransactionRetirementSurvivesACrashAtEveryMessage(t *testing.T) {
	prepare := func() *txFixture {
		f := openTx(t, nil, nil)
		if out := wait(t, f.Execute(f.move())); out.State != fsapi.Committed {
			t.Fatalf("%+v", out)
		}
		f.idle()
		return f
	}
	probe := prepare()
	start := probe.moved()
	probe.wantSession("undisturbed", wait(t, probe.retire(1, true)), fsapi.SessionClosed, 1, 0)
	probe.idle()
	end := probe.moved()
	if end-start < 8 {
		t.Fatalf("only %d messages", end-start)
	}
	for n := start + 1; n <= end; n++ {
		f := prepare()
		f.mu.Lock()
		f.at = func(i int) bool { return i >= n }
		f.mu.Unlock()
		c := f.retire(1, true)
		for f.moved() < n {
			runtime.Gosched()
		}
		f.down()
		var told fsapi.SessionOutcome
		if told = wait(t, c); told.State != fsapi.SessionIndeterminate && told.State != fsapi.SessionClosed {
			t.Fatalf("message %d: %+v", n, told)
		}
		if err := f.Restart(); err != nil {
			t.Fatalf("message %d: %v", n, err)
		}
		if told.State == fsapi.SessionClosed {
			f.wantSession("told closed", wait(t, f.RegisterSession(f.session)), fsapi.SessionClosed, 1, 0)
		}
		f.wantSession("repeated", wait(t, f.retire(1, true)), fsapi.SessionClosed, 1, 0)
		f.wantRetired("after the crash", 1)
		if f.Err() != nil || f.verifyGraph() != nil {
			t.Fatalf("message %d: %v, %v", n, f.Err(), f.verifyGraph())
		}
	}
}

// Losing any message of a retirement stalls it; the same request drives it on.
func TestTransactionRetirementSurvivesTheLossOfEveryMessage(t *testing.T) {
	for lost := 1; ; lost++ {
		f := openTx(t, nil, nil)
		wait(t, f.Execute(f.move()))
		f.idle()
		n := f.moved() + lost
		f.mu.Lock()
		f.at = func(i int) bool { return i == n }
		f.mu.Unlock()
		c := f.retire(1, true)
		f.idle()
		if f.moved() < n {
			if lost < 9 {
				t.Fatalf("only %d messages", lost-1)
			}
			f.wantSession("undisturbed", wait(t, c), fsapi.SessionClosed, 1, 0)
			return
		}
		if f.Quiescent() {
			t.Fatalf("message %d: quiescent with a stalled retirement", lost)
		}
		if out := wait(t, f.Execute(f.request(2, fsapi.Link, two("t/existing"), two("z"), txconformance.User, nil))); out.State != fsapi.Indeterminate {
			t.Fatalf("message %d: a request behind the close: %+v", lost, out)
		}
		again := f.retire(1, true)
		f.wantSession("the first caller", wait(t, c), fsapi.SessionClosed, 1, 0)
		f.wantSession("the retry", wait(t, again), fsapi.SessionClosed, 1, 0)
	}
}

func TestTransactionRetirementStopsAtTheGate(t *testing.T) {
	f := openTx(t, nil, nil)
	wait(t, f.Execute(f.move()))
	f.gate.closed.Store(true)
	frames := len(f.log.durable)
	f.wantSession("behind the gate", wait(t, f.retire(1, true)), fsapi.SessionRejected, 0, fsapi.AuthorityUnavailable)
	if !f.Quiescent() || len(f.log.durable) != frames {
		t.Fatal("the cut moved behind a closed gate")
	}
	f.gate.closed.Store(false)
	f.wantSession("after opening", wait(t, f.retire(1, true)), fsapi.SessionClosed, 1, 0)
	f.Close()
	if out := wait(t, f.retire(1, true)); out.State != fsapi.SessionIndeterminate {
		t.Fatalf("a stopped service: %+v", out)
	}
}
