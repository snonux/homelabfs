package logicalview_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/storage"
)

// Review of the design "The space of an object without a name" (tg5). The rule is a
// function of the image here: objects with no link and names without a target go.

func ended(s storage.Snapshot) storage.Snapshot {
	out := storage.Snapshot{Image: s.Image}
	out.Image.Objects, out.Image.Entries, out.Image.Payloads = nil, nil, nil
	gone := map[fsapi.ObjectID]bool{}
	for _, o := range s.Image.Objects {
		if gone[o.Attr.Object] = o.Attr.Nlink == 0; !gone[o.Attr.Object] {
			out.Image.Objects = append(out.Image.Objects, o)
		}
	}
	for _, e := range s.Image.Entries {
		if e.Target != nil {
			out.Image.Entries = append(out.Image.Entries, e)
		}
	}
	for i, p := range s.Image.Payloads {
		if !gone[p.Object] {
			out.Image.Payloads, out.Data = append(out.Image.Payloads, p), append(out.Data, s.Data[i])
		}
	}
	return out
}

func applied(t *testing.T, s storage.Snapshot, op storage.Operation) (storage.Snapshot, error) {
	t.Helper()
	return storage.Project(t.Context(), s, []storage.Operation{op}, storage.Limits{}, 1<<20)
}

func nextAt(s storage.Snapshot) fsapi.Position {
	p := s.Image.Position
	p.Sequence++
	return p
}

func objectIn(t *testing.T, s storage.Snapshot, id fsapi.ObjectID) storage.Object {
	t.Helper()
	i := slices.IndexFunc(s.Image.Objects, func(o storage.Object) bool { return o.Attr.Object == id })
	if i < 0 {
		t.Fatal("no such object")
	}
	return s.Image.Objects[i]
}

// unlinkBase is the redo that takes the only name of the baseline's file.
func unlinkBase(t *testing.T, s storage.Snapshot, root, file fsapi.ObjectID) storage.Operation {
	t.Helper()
	dir, object := objectIn(t, s, root), objectIn(t, s, file)
	dir.Attr.Revision++
	object.Attr.Revision, object.Attr.Nlink, object.LedgerRevision, object.References = 2, 0, 2, nil
	return storage.Operation{ID: uid(50), Position: nextAt(s), Kind: storage.Unlink, Object: file, Participants: []fsapi.UUID{file.Home},
		Objects: []storage.ObjectChange{{Before: 1, After: dir}, {Before: 1, After: object}},
		Entries: []storage.EntryChange{{Before: storage.Entry{Parent: root, Name: "base", Revision: 1, Target: &file}, After: storage.Entry{Parent: root, Name: "base", Revision: 2}}}}
}

// create is the redo that makes object under "base", which had revision before.
func create(t *testing.T, s storage.Snapshot, id byte, root, object fsapi.ObjectID, before uint64) storage.Operation {
	t.Helper()
	dir := objectIn(t, s, root)
	had := dir.Attr.Revision
	dir.Attr.Revision++
	made := storage.Object{Descriptor: storage.Descriptor{Object: object, Kind: fsapi.Regular, Creation: uid(id)}, Attr: fsapi.Attr{Object: object, Kind: fsapi.Regular, Mode: 0o600, Nlink: 1, Revision: 1}, LedgerRevision: 1, References: []storage.Reference{{Parent: root, Name: "base", Revision: before + 1}}}
	return storage.Operation{ID: uid(id), Position: nextAt(s), Kind: storage.Create, Object: object, Participants: []fsapi.UUID{root.Home},
		Objects: []storage.ObjectChange{{Before: had, After: dir}, {Before: 0, After: made}},
		Entries: []storage.EntryChange{{Before: storage.Entry{Parent: root, Name: "base", Revision: before}, After: storage.Entry{Parent: root, Name: "base", Revision: before + 1, Target: &object}}}}
}

// Before the first retirement an image with the rule has no receipt floor. Nothing in it says
// that something went: it is catalog 1.0, a new view takes it, and that view does not know the
// object's ID any more, although an image of today keeps it. So the mark may not hang on the
// receipt floor, and a new view must refuse files with the rule as it refuses a floor.
func TestAttackEndedFilesLookLikeAnyOther(t *testing.T) {
	c, root, file := viewConfig(t)
	c.Limits.Ledger = 32
	before := c.Baseline[0]
	after, err := applied(t, before, unlinkBase(t, before, root, file))
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range []struct {
		name  string
		files storage.Snapshot
		known bool
	}{{"today", after, true}, {"with the rule", ended(after), false}} {
		t.Run(k.name, func(t *testing.T) {
			raw, err := storage.EncodeImage(k.files.Image, storage.Limits{})
			if err != nil {
				t.Fatal("not catalog 1.0:", err)
			}
			if _, err := storage.DecodeImage(raw, storage.Limits{}); err != nil {
				t.Fatal(err)
			}
			c := c
			c.Baseline = []storage.Snapshot{k.files}
			view, err := logicalview.New(t.Context(), c)
			if err != nil {
				t.Fatal("a new view refuses the files, change this test:", err)
			}
			if u := view.Ledger(); (u.Objects == 2) != k.known {
				t.Fatalf("the ledger knows %d objects", u.Objects)
			}
			err = view.PlanIdentity(context.Background(), uid(51), file)
			if k.known != errors.Is(err, fsapi.Stale) {
				t.Fatalf("the ID of the ended object for a new one: %v", err)
			}
		})
	}
}

// A redo that was made with the rule and one that was made without it do not fit each other's
// files as soon as a removed name comes back. Both ways this is a refusal, never other bytes.
// While no removed name comes back both histories go on, and only the files differ.
func TestAttackReplayWithTheOtherRule(t *testing.T) {
	c, root, file := viewConfig(t)
	base := c.Baseline[0]
	without, err := applied(t, base, unlinkBase(t, base, root, file))
	if err != nil {
		t.Fatal(err)
	}
	with := ended(without)
	object := fsapi.ObjectID{Home: root.Home, Allocation: uid(60)}
	for _, k := range []struct {
		name   string
		files  storage.Snapshot
		before uint64
		fits   bool
	}{
		{"made without, replayed without", without, 2, true},
		{"made with, replayed with", with, 0, true},
		{"made with, replayed without", without, 0, false},
		{"made without, replayed with", with, 2, false},
	} {
		_, err := applied(t, k.files, create(t, k.files, 52, root, object, k.before))
		if k.fits && err != nil || !k.fits && !errors.Is(err, fsapi.Stale) {
			t.Errorf("%s: %v", k.name, err)
		}
	}
	// An object that lost its name under the old rule could still be written. That write was
	// acknowledged, and a replay with the rule has nothing to do it to.
	o := objectIn(t, without, file)
	o.Attr.Revision, o.Attr.Size = 3, 5
	write := storage.Operation{ID: uid(53), Position: nextAt(without), Kind: storage.Write, Object: file, Data: []byte("later"), Participants: []fsapi.UUID{file.Home}, Objects: []storage.ObjectChange{{Before: 2, After: o}}}
	if _, err := applied(t, without, write); err != nil {
		t.Fatal("today:", err)
	}
	if _, err := applied(t, with, write); err == nil {
		t.Fatal("a write to an object that is not there")
	}
}
