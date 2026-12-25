package fsservice

import (
	"runtime"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/txconformance"
)

func (f *txFixture) revision(id fsapi.ObjectID) uint64 {
	f.t.Helper()
	o, err := f.view.Begin(f.t.Context())
	if err != nil {
		f.t.Fatal(err)
	}
	defer func() { _ = o.Close() }()
	object, err := o.Stat(f.t.Context(), id)
	if err != nil {
		f.t.Fatal(err)
	}
	return object.Attr.Revision
}

// swapped gives a caller the directory at t/full, as a handle would, and then
// puts t/emptydir there, at the same revision. The caller knows the directory
// it means, its revision and the path of before.
func swapped(t *testing.T) (f *txFixture, meant, other fsapi.ObjectID, revision uint64) {
	f = openTx(t, nil, nil)
	number := uint64(100)
	move := func(from, to string) {
		t.Helper()
		number++
		if out := wait(t, f.Execute(f.request(number, fsapi.Rename, two(from), two(to), txconformance.User, nil))); out.State != fsapi.Committed {
			t.Fatalf("%s to %s: %+v", from, to, out)
		}
	}
	entries := f.before().Entries
	meant, other = entries[two("t/full")], entries[two("t/emptydir")]
	move("t/full", "t/a") // twice, as the other one below
	move("t/a", "t/full")
	revision = f.revision(meant)
	move("t/full", "t/gone")
	move("t/emptydir", "t/a")
	move("t/a", "t/full")
	if got := f.revision(other); got != revision {
		t.Fatalf("fixture: revisions %d and %d", revision, got)
	}
	return f, meant, other, revision
}

// A file must not land in another directory than the one the caller means, and
// only its identity tells the two apart. The answer survives a restart of A,
// which has the request from the claim only.
func TestTransactionLandsInTheDirectoryMeant(t *testing.T) {
	f, meant, other, revision := swapped(t)
	expect := func(object fsapi.ObjectID) func(*fsapi.TransactionSpec) {
		return func(s *fsapi.TransactionSpec) {
			s.Version = fsapi.TransactionVersionParents
			s.DestinationParent = fsapi.ExpectedRevision{Set: true, Value: revision}
			s.DestinationParentObject = fsapi.ExpectedObject{Set: true, Value: object}
		}
	}
	wrong := f.request(1, fsapi.Rename, one("d/f"), two("t/full/f"), txconformance.User, expect(meant))
	if out := wait(t, f.Execute(wrong)); out.State != fsapi.Rejected || out.Code != fsapi.RevisionConflict {
		t.Fatalf("state %d: the file landed at t/full, which is not the directory %v", out.State, meant)
	}
	right := f.request(200, fsapi.Rename, one("d/f"), two("t/full/f"), txconformance.User, expect(other))
	if out := wait(t, f.Execute(right)); out.State != fsapi.Committed {
		t.Fatalf("%+v", out)
	}
	if err := f.Restart(); err != nil {
		t.Fatal(err)
	}
	if out := wait(t, f.Execute(right)); out.State != fsapi.Committed {
		t.Fatalf("after a restart: %+v", out)
	}
	if out := wait(t, f.Execute(wrong)); out.State != fsapi.Rejected || out.Code != fsapi.RevisionConflict {
		t.Fatalf("after a restart: %+v", out)
	}
}

// A dies at every fifth message of a request that names its directory (each one
// is swept in TestTransactionResumesAfterACrashAtEveryMessage). The successor
// has the request from the claim only, and gives one answer to its bytes.
func TestTransactionDirectoryMeantSurvivesACrash(t *testing.T) {
	seen := map[fsapi.OutcomeState]int{}
	start, end := messages(t)
	for n := start + 1; n <= end; n += 5 {
		f := openTx(t, nil, nil)
		before := f.before()
		r := f.request(1, fsapi.Rename, one("d/f"), two("t/existing"), txconformance.User, func(s *fsapi.TransactionSpec) {
			s.Version, s.Replacement = fsapi.TransactionVersionParents, fsapi.Replace
			s.SourceParentObject = fsapi.ExpectedObject{Set: true, Value: before.Entries[one("d")]}
			s.DestinationParentObject = fsapi.ExpectedObject{Set: true, Value: before.Entries[two("t")]}
		})
		f.mu.Lock()
		f.at = func(i int) bool { return i >= n }
		f.mu.Unlock()
		f.Execute(r)
		for f.moved() < n {
			runtime.Gosched()
		}
		f.down()
		decided := f.log.committedDecision(t)
		if err := f.Restart(); err != nil {
			t.Fatalf("message %d: %v", n, err)
		}
		out := wait(t, f.Execute(r))
		done, shut := f.effect(before)
		if shut || done != (out.State == fsapi.Committed) || decided && !done || out.State == fsapi.Rejected || f.Err() != nil {
			t.Fatalf("message %d: decided %v, done %v, %+v, %v", n, decided, done, out, f.Err())
		}
		seen[out.State]++
	}
	if seen[fsapi.Committed] == 0 || seen[fsapi.Aborted] == 0 {
		t.Fatalf("outcomes %v", seen)
	}
}
