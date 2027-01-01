package logicalview_test

import (
	"errors"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/storage"
)

// A view whose files end with their last name and that takes transactions (docs/spec/Transactions/22-removed-files.md).

func bothConfig(t *testing.T) (c logicalview.Config, root, file fsapi.ObjectID) {
	t.Helper()
	c, root, file = viewConfig(t)
	c.Limits.Ledger, c.NamelessEnd, c.Authority.ManifestSHA256 = 32, true, record.RunsNamelessManifest()
	return c, root, file
}

func bothFixture(t *testing.T) *viewFixture {
	t.Helper()
	c, root, file := bothConfig(t)
	v, err := logicalview.New(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	return &viewFixture{config: c, view: v, root: root, file: file}
}

// The view takes transactions when the authority says both settings, and under no other authority.
func TestNamelessTransactionsAsTheAuthoritySays(t *testing.T) {
	for name, says := range map[string]record.Hash{"nothing": {}, "nameless end alone": record.SettingsManifest(true), "transactions alone": record.RunsManifest(), "neither": record.SettingsManifest(false)} {
		c, _, _ := bothConfig(t)
		c.Authority.ManifestSHA256 = says
		v, err := logicalview.New(t.Context(), c)
		if err != nil {
			t.Fatal(err)
		}
		if err := v.AdmitsTransactions(); !errors.Is(err, fsapi.Unsupported) || !strings.Contains(err.Error(), "no transactions") {
			t.Errorf("the authority says %s: %v", name, err)
		}
	}
	f := bothFixture(t)
	if err := f.view.AdmitsTransactions(); err != nil {
		t.Fatal(err)
	}
	prepared(t, f, 70)
}

// A new object has the ID of the operation that makes it, and another one is refused. So when it ended, and a new view
// stands on files that do not know it any more, its operation is still in the table and it cannot come again.
func TestNamelessTransactionsNameObjectsByTheirOperation(t *testing.T) {
	f := bothFixture(t)
	f.publishes(t, f.staged(t, 50, unlinkBase(t, f.snapshot(t), f.root, f.file)))
	other := f.staged(t, 60, create(t, f.snapshot(t), 60, f.root, fsapi.ObjectID{Home: f.file.Home, Allocation: uid(61)}, 0))
	if _, err := f.view.Stage(t.Context(), other); !errors.Is(err, fsapi.Stale) || !strings.Contains(err.Error(), "ID of its operation") {
		t.Fatalf("a new object with another ID: %v", err)
	}
	made := fsapi.ObjectID{Home: f.file.Home, Allocation: uid(60)}
	f.publishes(t, f.staged(t, 60, create(t, f.snapshot(t), 60, f.root, made, 0)))
	files := f.snapshot(t)
	gone := unlinkNamed(t, files, 62, f.root, made)
	f.publishes(t, f.staged(t, 62, gone))
	if s := f.image(t); len(s.Objects) != 1 || len(s.Entries) != 0 {
		t.Fatalf("%d objects, names %+v", len(s.Objects), s.Entries)
	}

	c := f.config
	files = f.snapshot(t)
	files.Data = nil
	c.Baseline, c.Used = []storage.Snapshot{files}, []fsapi.UUID{uid(50), uid(60), uid(62)}
	next, err := logicalview.New(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	n := &viewFixture{config: c, view: next, root: f.root, file: f.file}
	again := n.staged(t, 60, create(t, n.snapshot(t), 60, f.root, made, 0))
	if _, err := next.Stage(t.Context(), again); err == nil {
		t.Fatal("an object that ended comes again")
	} else {
		t.Log(err)
	}
	c.Authority.ManifestSHA256 = record.SettingsManifest(true)
	if _, err := logicalview.New(t.Context(), c); !errors.Is(err, fsapi.Unsupported) {
		t.Fatalf("a new view on such files where objects have IDs of their own: %v", err)
	}
}

// unlinkNamed takes the name "base" of a file as it stands in s.
func unlinkNamed(t *testing.T, s storage.Snapshot, id byte, root, file fsapi.ObjectID) storage.Operation {
	t.Helper()
	dir, object := objectIn(t, s, root), objectIn(t, s, file)
	hadDir, had := dir.Attr.Revision, object.Attr.Revision
	dir.Attr.Revision++
	object.Attr.Revision, object.Attr.Nlink, object.LedgerRevision, object.References = had+1, 0, object.LedgerRevision+1, nil
	return storage.Operation{ID: uid(id), Position: nextAt(s), Kind: storage.Unlink, Object: file, Participants: []fsapi.UUID{file.Home},
		Objects: []storage.ObjectChange{{Before: hadDir, After: dir}, {Before: had, After: object}},
		Entries: []storage.EntryChange{{Before: storage.Entry{Parent: root, Name: "base", Revision: 1, Target: &file}, After: storage.Entry{Parent: root, Name: "base", Revision: 2}}}}
}
