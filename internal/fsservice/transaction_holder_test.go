package fsservice

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"runtime"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/txconformance"
)

// The steps of finding C: the caller is told COMMITTED, B restarts, A dies and
// its journal lost its last 24 frames. B's new launch has nothing to prove.
func TestTransactionRecoveryRefusesTheCopyOfARestartedPartner(t *testing.T) {
	f := openTx(t, nil, nil)
	if out := wait(t, f.Execute(f.move())); out.State != fsapi.Committed {
		t.Fatalf("%+v", out)
	}
	f.idle()
	a := f.base.Authority
	restarted := record.Launch{Node: a.OwnerPartner.Node, Incarnation: uid(999)}
	frames, err := origintxn.NewMemory(origintxn.NewStreams(restarted, f.config.Journals), a).Seal()
	if !errors.Is(err, origintxn.ErrLost) {
		t.Errorf("the seal of a restarted B: %d frames, %v", len(frames), err)
	}
	f.down()
	f.log.durable = f.log.durable[:len(f.log.durable)-24]
	next, in := f.recovery(uid(6), uid(8))
	honest := in.Evidence.Equivalents
	for name, holder := range map[string]record.Launch{"its own name": restarted, "no name": {}, "the old B's name": a.OwnerPartner} {
		in.Evidence.Equivalents = []origintxn.Equivalent{{Authority: f.view.AuthorityHash(), Holder: holder, Missing: a.Sequencer.Node, Frames: frames}}
		if h, err := RecoverTransactions(t.Context(), in); !errors.Is(err, fsapi.Unavailable) {
			t.Errorf("under %s: %v", name, err)
			if err == nil {
				x := h.recovered.Transactions()[0]
				t.Logf("the answered COMMIT is now: commit %v, code %d, outcome %v", x.Commit, x.Code, x.Outcome)
			}
		}
	}
	in.Evidence.Equivalents = honest
	if err := f.serve(next, in); err != nil {
		t.Fatal(err)
	}
	f.resumed()
	if again := wait(t, f.Execute(f.move())); again.State != fsapi.Committed {
		t.Fatalf("with the old B's copy: %+v", again)
	}
}

// A restarts from its disk at every message and keeps the copies. Then the disk
// is lost, and the next authority has only what was kept.
func TestTransactionKeptCopiesOutliveTheOwnersDisk(t *testing.T) {
	start, end := messages(t)
	failed := 0
	for n := start + 1; n <= end; n++ {
		f := crashedTx(t, n, nil)
		next, in := f.recovery(uid(6), uid(8))
		var kept []origintxn.Equivalent
		in.Retain = func(_ context.Context, e []origintxn.Equivalent) error { kept = e; return nil }
		if err := f.serve(next, in); err != nil {
			t.Fatalf("message %d: %v", n, err)
		}
		f.resumed()
		out := wait(t, f.Execute(f.move()))
		f.down()
		f.log.durable = nil // the disk
		next, in = f.recovery(uid(9), uid(8))
		in.Evidence.Journals = slices.DeleteFunc(in.Evidence.Journals, func(j origintxn.Journal) bool { return j.Node == uid(6) })
		sealDisks(&in.Evidence)
		in.Evidence.Equivalents = append(kept, in.Evidence.Equivalents[len(in.Evidence.Equivalents)-1]) // the new B's
		if err := f.serve(next, in); err != nil {
			t.Logf("message %d: %v", n, err)
			failed++
			continue
		}
		f.resumed()
		if again := wait(t, f.Execute(f.move())); !reflect.DeepEqual(out, again) {
			t.Fatalf("message %d: %+v became %+v", n, out, again)
		}
	}
	if failed > 0 {
		t.Fatalf("%d of %d crash points are lost with the disk", failed, end-start)
	}
}

// crashedTx is a service that died at message n of its first request.
func crashedTx(t *testing.T, n int, configure func(*logicalview.Config)) *txFixture {
	t.Helper()
	f := openTx(t, configure, nil)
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

// The permanent ledger refuses an ID it knows. The successor's view starts from
// images without the open request, so a resumed COMMIT is a new ID there, at
// every crash point, and a finished one is answered without asking the view.
func TestTransactionResumesUnderThePermanentLedger(t *testing.T) {
	ledger := func(c *logicalview.Config) { c.Limits.Ledger = 64 }
	start, end := messages(t)
	decided := 0
	for n := start + 1; n <= end; n++ {
		f := crashedTx(t, n, ledger)
		commit := f.log.committedDecision(t)
		for range 2 { // the second time from the successor's chain too
			if err := f.Restart(); err != nil {
				t.Fatalf("message %d: %v", n, err)
			}
			out := wait(t, f.Execute(f.move()))
			if out.State != fsapi.Committed && (commit || out.State != fsapi.Aborted) || f.Err() != nil {
				t.Fatalf("message %d: decided %v, %+v, %v", n, commit, out, f.Err())
			}
			if use := f.view.Ledger(); use.Limit != 64 || out.State == fsapi.Committed && use.IDs != 1 {
				t.Fatalf("message %d: %+v", n, use)
			}
			f.down()
		}
		if commit {
			decided++
		}
	}
	if decided < 20 {
		t.Fatalf("only %d crash points behind a decision", decided)
	}
}

// The COMMIT that took the ledger's last place takes it again, also when more
// requests committed before it. The next new request finds the ledger full.
func TestTransactionResumedCommitTakesTheLedgersLastPlace(t *testing.T) {
	limit := 0
	f := openTx(t, func(c *logicalview.Config) {
		for _, b := range c.Baseline {
			limit += len(b.Image.Objects)
		}
		limit++ // an object part that is full refuses as well
		c.Limits.Ledger = limit
	}, nil)
	link := func(number int) fsapi.ExecuteRequest {
		return f.request(uint64(number), fsapi.Link, one("d/f"), two(fmt.Sprintf("l%d", number)), txconformance.User, nil)
	}
	for number := 1; number < limit; number++ {
		if out := wait(t, f.Execute(link(number))); out.State != fsapi.Committed {
			t.Fatalf("request %d of %d: %+v", number, limit, out)
		}
	}
	if use := f.view.Ledger(); use.IDs != limit-1 {
		t.Fatalf("%+v", use)
	}
	f.CrashAfterDecision()
	wait(t, f.Execute(link(limit)))
	if err := f.Restart(); err != nil {
		t.Fatal(err)
	}
	for number := 1; number <= limit; number++ {
		if out := wait(t, f.Execute(link(number))); out.State != fsapi.Committed {
			t.Fatalf("request %d of %d after the restart: %+v", number, limit, out)
		}
	}
	if use := f.view.Ledger(); use.IDs != limit || use.Percent() != 100 {
		t.Fatalf("%+v", use)
	}
	if out := wait(t, f.Execute(link(limit+1))); out.State != fsapi.Rejected || out.Code != fsapi.ResourceLimit {
		t.Fatalf("beyond the ledger: %+v", out)
	}
	if f.Err() != nil {
		t.Fatal(f.Err())
	}
}

// A ledger that was made smaller, or is new and already full, has no place for
// the open COMMIT. Nothing is served then, and a larger one resumes it.
func TestTransactionResumeRefusesALedgerThatIsFull(t *testing.T) {
	f := openTx(t, nil, nil)
	before := f.before()
	f.CrashAfterDecision()
	wait(t, f.Execute(f.move()))
	for _, b := range f.base.Baseline {
		f.base.Limits.Ledger += len(b.Image.Objects)
	}
	if err := f.Restart(); !errors.Is(err, fsapi.NoSpace) {
		t.Fatalf("a full ledger: %v", err)
	}
	f.base.Limits.Ledger++
	if err := f.Restart(); err != nil {
		t.Fatal(err)
	}
	if done, _ := f.effect(before); !done {
		t.Fatal("the COMMIT is gone")
	}
}
