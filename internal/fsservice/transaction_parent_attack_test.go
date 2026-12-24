package fsservice

import (
	"runtime"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/txconformance"
)

// parentMove is move as version 2, with the two directories that it means.
func (f *txFixture) parentMove(before txconformance.State, version uint16) fsapi.ExecuteRequest {
	return f.request(1, fsapi.Rename, one("d/f"), two("t/existing"), txconformance.User, func(s *fsapi.TransactionSpec) {
		s.Version, s.Replacement = version, fsapi.Replace
		if version == fsapi.TransactionVersionParents {
			s.SourceParentObject = fsapi.ExpectedObject{Set: true, Value: before.Entries[one("d")]}
			s.DestinationParentObject = fsapi.ExpectedObject{Set: true, Value: before.Entries[two("t")]}
		}
	})
}

// afterwards holds in the end, however the request got there: one answer to its
// bytes, the whole effect or none, and the same path as version 1 is another
// request. A directory that is not the one meant is still refused.
func (f *txFixture) afterwards(before txconformance.State, at string, n int) fsapi.OutcomeState {
	f.t.Helper()
	out := wait(f.t, f.Execute(f.parentMove(before, fsapi.TransactionVersionParents)))
	done, shut := f.effect(before)
	if shut || done != (out.State == fsapi.Committed) || f.Err() != nil {
		f.t.Fatalf("%s %d: done %v, %+v, %v", at, n, done, out, f.Err())
	}
	if again := wait(f.t, f.Execute(f.parentMove(before, fsapi.TransactionVersion))); again.State != fsapi.Rejected || again.Code != fsapi.IDConflict {
		f.t.Fatalf("%s %d: version 1 of the same words: %+v", at, n, again)
	}
	wrong := f.request(2, fsapi.Link, two("t/full/y"), two("y"), txconformance.User, func(s *fsapi.TransactionSpec) {
		s.Version, s.SourceParentObject = fsapi.TransactionVersionParents, fsapi.ExpectedObject{Set: true, Value: before.Entries[two("t")]}
	})
	if got := wait(f.t, f.Execute(wrong)); got.State != fsapi.Rejected || got.Code != fsapi.RevisionConflict {
		f.t.Fatalf("%s %d: another directory: %+v", at, n, got)
	}
	return out.State
}

// A request that names its directories, with the journal failing at every sync
// and B taking over, and with every message between A and B lost once.
func TestAttackParentsThroughTakeoverAndLoss(t *testing.T) {
	probe := openTx(t, nil, nil)
	before := probe.before()
	firstSync, firstMessage := probe.log.syncs+1, probe.moved()+1
	if out := wait(t, probe.Execute(probe.parentMove(before, 2))); out.State != fsapi.Committed {
		t.Fatalf("%+v", out)
	}
	probe.idle()
	seen := map[fsapi.OutcomeState]int{}
	for n := firstSync; n <= probe.log.syncs; n++ {
		f := openTx(t, nil, nil)
		before := f.before()
		f.log.mu.Lock()
		f.log.fail = n
		f.log.mu.Unlock()
		if out := wait(t, f.Execute(f.parentMove(before, 2))); out.State != fsapi.Indeterminate {
			t.Fatalf("sync %d: %+v", n, out)
		}
		decided := f.log.committedDecision(t)
		if err := f.reopen(uid(8), uid(9)); err != nil {
			t.Fatalf("sync %d: %v", n, err)
		}
		f.resumed()
		state := f.afterwards(before, "sync", n)
		if decided && state != fsapi.Committed {
			t.Fatalf("sync %d: a durable decision was lost", n)
		}
		seen[state]++
	}
	if seen[fsapi.Committed] == 0 || seen[fsapi.Aborted] == 0 {
		t.Fatalf("outcomes %v", seen)
	}
	for n := firstMessage; n <= probe.moved(); n++ {
		f := openTx(t, nil, nil)
		before := f.before()
		f.mu.Lock()
		f.at = func(i int) bool { return i == n }
		f.mu.Unlock()
		f.Execute(f.parentMove(before, 2))
		for f.moved() < n { // the barrier runs outside the wire: wait for the loss itself
			runtime.Gosched()
		}
		f.idle()
		if state := f.afterwards(before, "message", n); state != fsapi.Committed {
			t.Fatalf("message %d: state %d", n, state)
		}
	}
}
