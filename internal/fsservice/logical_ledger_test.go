package fsservice

import (
	"errors"
	"fmt"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/logicalview"
)

// Task 9d5, slice 6c3: what the planner asks a view with a permanent ledger, and when.

// newLedgerFixture is newLogicalFixture over a view with a permanent ledger with room
// for free more IDs and free more objects than the baseline has.
func newLedgerFixture(t *testing.T, free int) *logicalFixture {
	t.Helper()
	f := newLogicalFixture(t)
	u := f.view.Ledger()
	if err := f.view.Close(); err != nil {
		t.Fatal(err)
	}
	f.config.Limits.Ledger = max(u.IDs, u.Objects) + free
	f.config.Limits.MaxSnapshotBytes = 16 << 10 // full before the view has its 32 claims
	view, err := logicalview.New(t.Context(), f.config)
	if err != nil {
		t.Fatal(err)
	}
	f.view, f.planner.config.View = view, view
	return f
}

// attempt brings c as operation id through planning, staging and its slot, as A does.
// It returns the refusal of the first two.
func (f *logicalFixture) attempt(id uint64, c fsapi.Command) error {
	f.t.Helper()
	c.Mount = f.local.c.Storage.Volume
	var allocation fsapi.ObjectID
	if c.Operation == fsapi.Create {
		allocation = fsapi.ObjectID{Home: c.Mount, Allocation: uid(id + 10000)}
	}
	o := f.observation()
	p, err := f.planner.Plan(f.t.Context(), o, logicalCred(), c, uid(id), allocation)
	if err = errors.Join(err, o.Close()); err != nil {
		return err
	}
	g := f.stageOf(p, uid(6))
	g.Dependencies = nil // they grow with every claim, and would be full before the volume
	digest, err := f.view.Stage(f.t.Context(), g)
	if err != nil {
		return err
	}
	e := f.protect(p, g, digest, false)
	if err := errors.Join(f.view.Select(f.t.Context(), e), f.view.Publish(f.t.Context(), e)); err != nil {
		f.t.Fatal(err)
	}
	return nil
}

func create(name string) fsapi.Command {
	return fsapi.Command{Operation: fsapi.Create, Name: name, Mode: 0o600, Flags: fsapi.OpenFlags{Access: fsapi.ReadWrite, Create: true, Exclusive: true}}
}

// root is the root directory of the fixture's volume.
func (f *logicalFixture) root() fsapi.ObjectID { return f.local.c.Storage.Root }

func (f *logicalFixture) creates(name string) {
	c := create(name)
	c.Parent = f.root()
	f.commit(f.plan(logicalCred(), c), uid(6))
}

func (f *logicalFixture) unlink(name string) fsapi.Command {
	return fsapi.Command{Operation: fsapi.Unlink, Parent: f.root(), Name: name}
}

// A repeated request is Stale whatever became of the names since: never Exists for a
// create that succeeded. Without a permanent ledger the names answer first, as before.
func TestLedgerAskedFirst(t *testing.T) {
	for _, permanent := range []bool{true, false} {
		f, want := newLogicalFixture(t), fsapi.Exists
		if permanent {
			f, want = newLedgerFixture(t, 8), fsapi.Stale
		}
		f.creates("file")
		again := create("file")
		again.Parent = f.root()
		if err := f.attempt(f.next, again); !errors.Is(err, want) {
			t.Errorf("permanent %v: %v, want %v", permanent, err, want)
		}
	}
}

// Requests that are refused cost no entry, whatever refuses them: a name, a full
// volume. A delete still works on the full volume.
func TestLedgerRefusedRequestCostsNothing(t *testing.T) {
	f := newLedgerFixture(t, 40)
	f.creates("file")
	n := 0
	for ; ; n++ { // names of 200 bytes fill the volume's catalog
		c := create(fmt.Sprintf("%0200d", n))
		c.Parent = f.root()
		if err := f.attempt(uint64(3000+n), c); errors.Is(err, fsapi.NoSpace) {
			break
		} else if err != nil {
			t.Fatalf("create %d: %v", n, err)
		}
	}
	before := f.view.Ledger()
	if n < 2 || n > 20 || before.Percent() >= 100 {
		t.Fatalf("%d files, %+v: not the volume is full", n, before)
	}
	for i := range uint64(100) {
		c := create(fmt.Sprintf("%0200d", n))
		c.Parent = f.root()
		if err := f.attempt(5000+i, c); !errors.Is(err, fsapi.NoSpace) {
			t.Fatal(err)
		}
		c = create("file")
		c.Parent = f.root()
		if err := f.attempt(6000+i, c); !errors.Is(err, fsapi.Exists) {
			t.Fatal(err)
		}
	}
	if u := f.view.Ledger(); u != before {
		t.Fatalf("%+v, before %+v", u, before)
	}
	f.commit(f.plan(logicalCred(), f.unlink("file")), uid(6))
	if u := f.view.Ledger(); u.IDs != before.IDs+1 || u.Objects != before.Objects {
		t.Fatalf("after the delete %+v, before %+v", u, before)
	}
}

// A full ledger refuses before anything is looked at, deletes too. Reads go on.
func TestLedgerFullRefusesBeforePlanning(t *testing.T) {
	f := newLedgerFixture(t, 1)
	f.creates("file")
	missing := f.unlink("nothing")
	for i, c := range []fsapi.Command{f.unlink("file"), missing} {
		if err := f.attempt(uint64(5000+i), c); !errors.Is(err, fsapi.NoSpace) {
			t.Errorf("command %d: %v", i, err)
		}
	}
	if r := f.observe(logicalCred(), fsapi.Command{Operation: fsapi.Lookup, Parent: f.root(), Name: "file"}); r.Attr == nil {
		t.Fatal("the file cannot be read")
	}
}
