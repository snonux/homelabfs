package logicalview_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/storage"
)

// Task tg5: a view in which an object ends with its last name (Config.NamelessEnd).

func newNamelessFixture(t *testing.T) *viewFixture {
	t.Helper()
	c, root, file := viewConfig(t)
	c.Limits.Ledger, c.NamelessEnd = 32, true
	v, err := logicalview.New(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	return &viewFixture{config: c, view: v, root: root, file: file}
}

func (f *viewFixture) snapshot(t *testing.T) storage.Snapshot {
	t.Helper()
	s, err := storage.Project(t.Context(), f.config.Baseline[0], nil, storage.Limits{}, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	s.Image = f.image(t)
	return s
}

// staged is op as the next candidate of the view.
func (f *viewFixture) staged(t *testing.T, id byte, op storage.Operation) logicalview.Stage {
	t.Helper()
	o, err := f.view.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	cut, err := o.Cut()
	if err := errors.Join(err, o.Close()); err != nil {
		t.Fatal(err)
	}
	old := f.file
	f.file = f.root // any object that is there: only the frame around the operation counts
	g := f.stage(t, id, nil)
	f.file = old
	g.Previous, g.Operations = cut, []storage.Operation{op}
	return g
}

func (f *viewFixture) publishes(t *testing.T, g logicalview.Stage) {
	t.Helper()
	if err := f.view.Publish(t.Context(), f.selectStage(t, g)); err != nil {
		t.Fatal(err)
	}
}

// The UNLINK of the last name takes the object, its bytes and the name's trace, in its own
// slot and with its own ID. A later write to the object, and one that makes it again, are
// refused; the name begins at revision 1 again. A read that is open keeps its bytes: the slot
// is not published before it has ended.
func TestNamelessEndsInItsSlot(t *testing.T) {
	f := newNamelessFixture(t)
	late, unlink := f.stage(t, 51, []byte("late")), f.staged(t, 50, unlinkBase(t, f.snapshot(t), f.root, f.file))
	early, err := f.view.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	e, p := f.selectStage(t, unlink), make([]byte, 8)
	if n, _ := early.Read(t.Context(), f.file, p, 0); string(p[:n]) != "base" {
		t.Fatalf("an open read has %q", p[:n])
	}
	if err := f.view.Publish(t.Context(), e); !errors.Is(err, fsapi.Busy) {
		t.Fatalf("published under an open read: %v", err)
	}
	if err := early.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.view.Publish(t.Context(), e); err != nil {
		t.Fatal(err)
	}
	image := f.image(t)
	if len(image.Objects) != 1 || len(image.Entries)+len(image.Payloads)+len(image.Retired) != 0 || !image.NamelessEnd || image.Position.Sequence != 1 {
		t.Fatalf("%+v", image)
	}
	f.uses(t, "after the UNLINK", 1, 2) // the ledger still knows the object
	now := f.staged(t, 51, late.Operations[0])
	now.Operations[0].Position = nextAt(f.snapshot(t))
	if _, err := f.view.Stage(t.Context(), now); err == nil {
		t.Fatal("a write to an object that is gone")
	}
	if _, err := f.view.Stage(t.Context(), f.staged(t, 52, create(t, f.snapshot(t), 52, f.root, f.file, 0))); !errors.Is(err, fsapi.Stale) {
		t.Fatalf("the same object again: %v", err)
	}
	object := fsapi.ObjectID{Home: f.root.Home, Allocation: uid(60)}
	if _, err := f.view.Stage(t.Context(), f.staged(t, 53, create(t, f.snapshot(t), 53, f.root, object, 2))); !errors.Is(err, fsapi.Stale) {
		t.Fatalf("a redo that still knows the removed name: %v", err)
	}
	f.publishes(t, f.staged(t, 54, create(t, f.snapshot(t), 54, f.root, object, 0)))
	if image := f.image(t); len(image.Entries) != 1 || image.Entries[0].Revision != 1 || len(image.Objects) != 2 {
		t.Fatalf("%+v", image)
	}
}

// With the mark a projection has what the same projection without it has, less what has no
// name, and the count before it is the size after it to the byte.
func TestNamelessProjection(t *testing.T) {
	c, root, file := viewConfig(t)
	base := c.Baseline[0]
	marked := base
	marked.Image.NamelessEnd = true
	unlink := unlinkBase(t, base, root, file)
	plain, err := applied(t, base, unlink)
	if err != nil {
		t.Fatal(err)
	}
	got, err := applied(t, marked, unlink)
	if err != nil {
		t.Fatal(err)
	}
	want := ended(plain)
	want.Image.NamelessEnd = true
	a, errA := storage.EncodeFloored(want.Image, storage.Limits{})
	b, errB := storage.EncodeFloored(got.Image, storage.Limits{})
	if errA != nil || errB != nil || !bytes.Equal(a, b) || len(got.Data) != 0 {
		t.Fatalf("%v %v\n%s\n%s", errA, errB, a, b)
	}
	counted, err := storage.ProjectedBytes(t.Context(), marked, []storage.Operation{unlink}, storage.Limits{}, 1<<20)
	size, err2 := storage.SnapshotBytes(got, storage.Limits{}, 1<<20)
	if err != nil || err2 != nil || counted != size {
		t.Fatalf("%d counted, %d after it: %v %v", counted, size, err, err2)
	}
	// Nothing without a name may be in such files, and no local store or bare catalog
	// takes them: the mark would be lost.
	plain.Image.NamelessEnd = true
	if err := storage.ValidateSnapshot(plain, storage.Limits{}, 1<<20); !errors.Is(err, fsapi.Unsupported) {
		t.Fatalf("a nameless object under the mark: %v", err)
	}
	if _, err := storage.EncodeImage(got.Image, storage.Limits{}); !errors.Is(err, fsapi.Unsupported) {
		t.Fatalf("a catalog without the mark: %v", err)
	}
}

// The setting is fixed: a recovery state is refused under the other one, each way, and by
// name. The state says which it was made with, also with a candidate in it.
func TestNamelessEndIsFixed(t *testing.T) {
	for _, on := range []bool{true, false} {
		f := newLedgerFixture(t, 32)
		if on {
			f = newNamelessFixture(t)
		}
		if _, err := f.view.Stage(t.Context(), f.staged(t, 50, unlinkBase(t, f.snapshot(t), f.root, f.file))); err != nil {
			t.Fatal(err)
		}
		raw := recoveryBytes(t, f.view)
		if bytes.Contains(raw, []byte(`"NamelessEnd":true`)) != on {
			t.Errorf("setting %v: %s", on, raw)
		}
		view, err := f.restoring(t, nil)
		if err != nil {
			t.Fatalf("setting %v: %v", on, err)
		}
		if !bytes.Equal(recoveryBytes(t, view), raw) {
			t.Errorf("setting %v: another state after the restore", on)
		}
		if _, err := f.restoring(t, func(s *logicalview.RecoveryState) { s.NamelessEnd = !on }); !errors.Is(err, logicalview.ErrNamelessEnd) {
			t.Errorf("a view with %v and a state with the other: %v", on, err)
		}
		f.config.NamelessEnd = !on
		if _, err := logicalview.Restore(t.Context(), f.config, bytes.NewReader(raw), []byte("recovery")); !errors.Is(err, logicalview.ErrNamelessEnd) {
			t.Errorf("a state with %v and a view with the other: %v", on, err)
		}
	}
}

// It needs the permanent ledger and excludes transactions, each by name. Files that such a
// view made are no fresh start.
func TestNamelessEndRefusals(t *testing.T) {
	c, _, _ := viewConfig(t)
	c.NamelessEnd = true
	if _, err := logicalview.New(t.Context(), c); !errors.Is(err, fsapi.Unsupported) || !strings.Contains(err.Error(), "permanent ledger") {
		t.Errorf("without a ledger: %v", err)
	}
	f := newNamelessFixture(t)
	if _, err := f.view.ReserveTransaction(t.Context(), uid(70)); !errors.Is(err, fsapi.Unsupported) || !strings.Contains(err.Error(), "no transactions") {
		t.Errorf("a reservation: %v", err)
	}
	if err := f.view.AdmitsTransactions(); !errors.Is(err, fsapi.Unsupported) || !strings.Contains(err.Error(), "no transactions") {
		t.Errorf("transactions: %v", err)
	}
	if _, err := f.restoring(t, func(s *logicalview.RecoveryState) { s.TransactionOrder = true }); !errors.Is(err, fsapi.Unsupported) {
		t.Errorf("the state of a view with transactions: %v", err)
	}
	f.publishes(t, f.staged(t, 50, unlinkBase(t, f.snapshot(t), f.root, f.file)))
	files := f.snapshot(t)
	files.Data = nil
	for _, on := range []bool{true, false} {
		c := f.config
		c.Baseline, c.NamelessEnd = []storage.Snapshot{files}, on
		if _, err := logicalview.New(t.Context(), c); !errors.Is(err, fsapi.Unsupported) {
			t.Errorf("setting %v, a new view on files whose objects ended: %v", on, err)
		}
	}
}

// Off, a state has no trace of the setting: its bytes are those of older software.
func TestNamelessEndOffLeavesNoTrace(t *testing.T) {
	f := newLedgerFixture(t, 32)
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(recoveryBytes(t, f.view), &fields); err != nil {
		t.Fatal(err)
	}
	if _, there := fields["NamelessEnd"]; there || reflect.ValueOf(f.config).FieldByName("NamelessEnd").Bool() {
		t.Fatal("the setting is there")
	}
}

// A file with two names loses one: the file, its bytes and the other name stay, and only the
// trace of the removed name goes. The file ends with the second name.
func TestNamelessKeepsAFileWithANameLeft(t *testing.T) {
	c, root, file := viewConfig(t)
	c.Limits.Ledger, c.NamelessEnd = 32, true
	image := &c.Baseline[0].Image
	for i := range image.Objects {
		if o := &image.Objects[i]; o.Attr.Object == file {
			o.Attr.Nlink, o.References = 2, append(o.References, storage.Reference{Parent: root, Name: "other", Revision: 1})
		}
	}
	image.Entries = append(image.Entries, storage.Entry{Parent: root, Name: "other", Revision: 1, Target: &file})
	view, err := logicalview.New(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	f := &viewFixture{config: c, view: view, root: root, file: file}
	// unlink is the redo that takes name and leaves the file with these names.
	unlink := func(id byte, name string, left ...storage.Reference) {
		t.Helper()
		s := f.snapshot(t)
		dir, object := objectIn(t, s, root), objectIn(t, s, file)
		hadDir, had := dir.Attr.Revision, object.Attr.Revision
		dir.Attr.Revision++
		object.Attr.Revision, object.LedgerRevision = had+1, object.LedgerRevision+1
		object.Attr.Nlink, object.References = uint64(len(left)), left
		f.publishes(t, f.staged(t, id, storage.Operation{ID: uid(id), Position: nextAt(s), Kind: storage.Unlink, Object: file, Participants: []fsapi.UUID{file.Home},
			Objects: []storage.ObjectChange{{Before: hadDir, After: dir}, {Before: had, After: object}},
			Entries: []storage.EntryChange{{Before: storage.Entry{Parent: root, Name: name, Revision: 1, Target: &file}, After: storage.Entry{Parent: root, Name: name, Revision: 2}}}}))
	}
	unlink(50, "base", storage.Reference{Parent: root, Name: "other", Revision: 1})
	left := f.image(t)
	if len(left.Objects) != 2 || len(left.Payloads) != 1 || len(left.Entries) != 1 || left.Entries[0].Name != "other" {
		t.Fatalf("one name left: %d objects, %d payloads, names %+v", len(left.Objects), len(left.Payloads), left.Entries)
	}
	if got := readFile(t, f.view, file); got != "base" {
		t.Fatalf("the file with one name left reads %q", got)
	}
	unlink(51, "other")
	if left := f.image(t); len(left.Objects) != 1 || len(left.Payloads)+len(left.Entries) != 0 {
		t.Fatalf("no name left: %+v", left)
	}
}
