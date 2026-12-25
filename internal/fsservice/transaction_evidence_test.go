package fsservice

import (
	"errors"
	"runtime"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/txconformance"
)

// A service that failed must not be started again from the history it had: its
// log has gone on since, and the second service would forget what the first one
// answered. That holds for a second reading of the same evidence as well.
func TestTransactionHistoryStartsOneService(t *testing.T) {
	f := openTx(t, nil, nil)
	f.down()
	next, in := f.recovery(uid(6), uid(8))
	var histories []*TransactionHistory
	for range 4 {
		h, err := RecoverTransactions(t.Context(), in)
		if err != nil {
			t.Fatal(err)
		}
		histories = append(histories, h)
	}
	idle, err := f.successor(next, histories[3])
	if err != nil {
		t.Fatal(err)
	}
	s, err := ResumeTransactionService(idle, histories[3])
	if err != nil {
		t.Fatal(err)
	}
	s.Close() // it wrote nothing, so the log does not show it
	if idle, err = f.successor(next, histories[3]); err != nil {
		t.Fatal(err)
	}
	if _, err := ResumeTransactionService(idle, histories[3]); !errors.Is(err, fsapi.Stale) {
		t.Errorf("the history of a service that wrote nothing: %v", err)
	}
	if err := f.start(next, histories[0]); err != nil {
		t.Fatal(err)
	}
	f.resumed()
	out := wait(t, f.Execute(f.move()))
	if out.State != fsapi.Committed {
		t.Fatalf("%+v", out)
	}
	f.down()
	refuse := func(what string, h *TransactionHistory) {
		t.Helper()
		c, err := f.successor(next, h)
		if err != nil {
			t.Fatal(err)
		}
		s, err := ResumeTransactionService(c, h)
		if err == nil {
			t.Errorf("%s: a second service started; request 1 is %+v there", what, wait(t, s.GetStatus(f.identity(1))))
			s.Close()
		} else if !errors.Is(err, fsapi.Stale) {
			t.Errorf("%s: %v", what, err)
		}
	}
	refuse("the same history", histories[0])
	refuse("the same evidence read again", histories[1])

	f.log.unreadable = errors.New("unreadable")
	c, err := f.successor(next, histories[2])
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ResumeTransactionService(c, histories[2]); !errors.Is(err, f.log.unreadable) {
		t.Errorf("a log that cannot be read: %v", err)
	}
	f.log.unreadable = nil

	if err := f.Restart(); err != nil { // the way to go on
		t.Fatal(err)
	}
	if again := wait(t, f.Execute(f.move())); again.State != fsapi.Committed {
		t.Fatalf("after a real recovery: %+v", again)
	}
}

// chosen reports a durable COMMIT choice for a phase of this kind.
func (l *txLog) chosen(t testing.TB, kind uint16) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	found, err := origintxn.Survey(l.durable)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range found {
		if e.Chosen[kind] {
			return true
		}
	}
	return false
}

// The claim is durable, the bind is not. While the successor protects the claim
// again, a status query says CLAIMED, at every message.
func TestTransactionStatusWhileAClaimIsResumed(t *testing.T) {
	start, _ := messages(t)
	crashed := func(n int) *txFixture {
		f := openTx(t, nil, nil)
		f.mu.Lock()
		f.at = func(i int) bool { return i >= n }
		f.mu.Unlock()
		f.Execute(f.move())
		for f.moved() < n {
			runtime.Gosched()
		}
		f.down()
		return f
	}
	at := start + 1
	for ; ; at++ {
		if f := crashed(at); f.log.chosen(t, record.TxnBindKind) {
			t.Fatal("no crash point between claim and bind")
		} else if f.log.chosen(t, record.TxnClaimKind) {
			break
		}
	}
	claimed := 0
	for n := 1; ; n++ {
		f := crashed(at)
		base := f.moved()
		f.reopenWith(uid(6), uid(8), func(i int) bool { return i > base+n })
		f.idle()
		out := wait(t, f.GetStatus(f.identity(1)))
		if out.State == fsapi.Pending && out.Stage == fsapi.Claimed {
			claimed++
		} else if out.State != fsapi.Indeterminate && out.State != fsapi.Pending {
			t.Fatalf("message %d: %+v", n, out)
		}
		if out.Stage > fsapi.Claimed {
			break // bound
		}
	}
	if claimed < 4 {
		t.Fatalf("CLAIMED at %d messages only", claimed)
	}
}

// A's journal lost its end, B is alive. The answer stands with B's copy, and
// without it nothing is served.
func TestTransactionRecoveryAsksThePartnerForALostTail(t *testing.T) {
	f := openTx(t, nil, nil)
	before := f.before()
	out := wait(t, f.Execute(f.move()))
	if out.State != fsapi.Committed {
		t.Fatalf("%+v", out)
	}
	f.down()
	for f.log.committedDecision(t) { // the decision and all behind it
		f.log.durable = f.log.durable[:len(f.log.durable)-1]
	}
	next, in := f.recovery(uid(6), uid(8))
	alone := in
	alone.Evidence.Equivalents = nil
	if _, err := RecoverTransactions(t.Context(), alone); !errors.Is(err, fsapi.Unavailable) {
		t.Fatalf("without asking B: %v", err)
	}
	if err := f.serve(next, in); err != nil {
		t.Fatal(err)
	}
	f.resumed()
	if again := wait(t, f.Execute(f.move())); again.State != fsapi.Committed {
		t.Fatalf("%+v became %+v", out, again)
	}
	if done, _ := f.effect(before); !done {
		t.Fatal("the effect is gone")
	}
}

// A crash between the session and the affinity leaves an old session and no
// complete affinity. Nobody opens a session again then, so the successor
// publishes the affinity by itself.
func TestTransactionResumePublishesAMissingAffinity(t *testing.T) {
	between := 0
	for n := 1; ; n++ {
		f, w := openLoose(t)
		moved := 0
		f.RegisterSession(f.session)
		w.drain(func(origintxn.Message) bool { moved++; return moved > n })
		if moved <= n {
			break
		}
		if f.seq.SessionOpen(f.session.Session()) && !f.seq.AffinityOpen() {
			between++
		}
		if err := f.reopen(uid(6), uid(8)); err != nil {
			t.Fatalf("message %d: %v", n, err)
		}
		early := func() bool { return f.isResumed() && !f.seq.AffinityOpen() && len(f.sessions) > 0 }
		w.drain(func(origintxn.Message) bool {
			if early() {
				t.Fatalf("message %d: resumed without the affinity", n)
			}
			return false
		})
		if !f.isResumed() || early() {
			t.Fatalf("message %d: not resumed", n)
		}
		w.register()
		c := f.Execute(f.move())
		w.drain(nil)
		if !finished(c) {
			t.Fatalf("message %d: no answer", n)
		}
		if out := wait(t, c); out.State != fsapi.Committed {
			t.Fatalf("message %d: %+v", n, out)
		}
	}
	if between < 6 {
		t.Fatalf("only %d crashes between session and affinity", between)
	}
}

// A larger floor does not join a smaller one that is under way: it is answered
// at once, changes nothing, and works when repeated later.
func TestTransactionLargerFloorWaitsForTheSmaller(t *testing.T) {
	f := openTx(t, nil, nil)
	wait(t, f.Execute(f.move()))
	wait(t, f.Execute(f.request(2, fsapi.Link, two("t/existing"), two("z"), txconformance.User, nil)))
	f.idle()
	n := f.moved() + 1
	f.mu.Lock()
	f.at = func(i int) bool { return i == n }
	f.mu.Unlock()
	small := f.retire(1, false)
	f.idle()
	large := f.retire(2, false)
	if finished(small) || !finished(large) {
		t.Fatalf("answered: small %v, large %v", finished(small), finished(large))
	}
	f.wantSession("the larger floor", wait(t, large), fsapi.SessionPending, 0, 0)
	again := f.retire(1, false)
	f.wantSession("the smaller floor", wait(t, small), fsapi.SessionReady, 1, 0)
	f.wantSession("its repeat", wait(t, again), fsapi.SessionReady, 1, 0)
	f.wantSession("the larger floor again", wait(t, f.retire(2, false)), fsapi.SessionReady, 2, 0)
}

// CLOSED sessions count against the limit for good, because every successor
// has to protect their tombstones again. A restart with a higher limit helps.
func TestTransactionClosedSessionsCountUntilTheLimitIsRaised(t *testing.T) {
	f := openTx(t, nil, func(c *TransactionConfig) { c.Sessions = 1 })
	f.wantSession("the close", wait(t, f.retire(0, true)), fsapi.SessionClosed, 0, 0)
	id := f.session.Session()
	id.Nonce = uid(777)
	other, err := fsapi.NewSessionRequest(id, txconformance.User)
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if out := wait(t, f.RegisterSession(other)); out.State != fsapi.SessionRejected || out.Code != fsapi.ResourceLimit {
			t.Fatalf("beyond the limit: %+v", out)
		}
		if err := f.Restart(); err != nil {
			t.Fatal(err)
		}
	}
	f.config.Sessions = 2
	if err := f.Restart(); err != nil {
		t.Fatal(err)
	}
	if out := wait(t, f.RegisterSession(other)); out.State != fsapi.SessionReady {
		t.Fatalf("with a higher limit: %+v", out)
	}
	f.wantSession("the closed one", wait(t, f.RegisterSession(f.session)), fsapi.SessionClosed, 0, 0)
}
