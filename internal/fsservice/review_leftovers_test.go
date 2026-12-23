package fsservice

import (
	"sync/atomic"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// Task rc5: live lines that no test held when the reviews of d55 (m12, m05b)
// and ac5 (N6) undid them.

// TestOpenThatTruncates: O_TRUNC at open empties the file for every handle,
// and in the journal, so it is still empty after a restart.
func TestOpenThatTruncates(t *testing.T) {
	f := setup(t, "sim")
	f.start()
	a := f.create(f.c.Storage.Root, "a")
	f.ok(fsapi.Command{Operation: fsapi.Write, Handle: a.Handle, Data: []byte("contents")})
	o := f.ok(fsapi.Command{Operation: fsapi.Open, Object: a.Attr.Object, Flags: fsapi.OpenFlags{Access: fsapi.ReadWrite, Truncate: true}})
	if o.Attr.Size != 0 {
		t.Fatalf("the open answers a size of %d", o.Attr.Size)
	}
	f.data(o.Handle, nil)
	f.data(a.Handle, nil)
	f.restart()
	h, code := openFile(f, "a")
	assertCode(t, fsapi.Result{Code: code}, fsapi.OK)
	f.data(h, nil)
}

// TestSyncKindFitsTheObject: a sync of names is for directories only, and a
// sync of data or a file for everything else.
func TestSyncKindFitsTheObject(t *testing.T) {
	f := setup(t, "sim")
	f.start()
	root := f.c.Storage.Root
	file := f.create(root, "a").Attr.Object
	link := f.ok(fsapi.Command{Operation: fsapi.SymlinkOp, Parent: root, Name: "s", Data: []byte("a")}).Attr.Object
	for _, c := range []struct {
		name string
		id   fsapi.ObjectID
		sync fsapi.DurabilityRequest
		want fsapi.Errno
	}{
		{"file, data", file, fsapi.DataDurability, fsapi.OK},
		{"file, file", file, fsapi.FileDurability, fsapi.OK},
		{"file, directory", file, fsapi.DirectoryDurability, fsapi.Invalid},
		{"symlink, file", link, fsapi.FileDurability, fsapi.OK},
		{"symlink, directory", link, fsapi.DirectoryDurability, fsapi.Invalid},
		{"directory, data", root, fsapi.DataDurability, fsapi.Invalid},
		{"directory, file", root, fsapi.FileDurability, fsapi.Invalid},
		{"directory, directory", root, fsapi.DirectoryDurability, fsapi.OK},
	} {
		if got := f.request(fsapi.Command{Operation: fsapi.Sync, Object: c.id, Durability: c.sync}).Code; got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

// wearUntilFull gives the worn file as many released pins as its reclaim can
// cite in one segment: with one more the reclaim has to be shortened.
func wearUntilFull(f *fixture) fsapi.ObjectID {
	f.t.Helper()
	id := makeWorn(f, fsapi.Unlink)
	s := f.service
	for {
		next := s.selection.Through // the tip can be the last release, and no frame is cited twice
		next.Position.Sequence++
		cited := append([]record.FrameRef(nil), s.releases[id]...)
		more := record.Reclaim{Object: id, ExpectedObjectRevision: 1, ExpectedLedgerRevision: 1, Retention: s.selection.Through, PinsReleased: append(cited, next)}
		_, fits, err := s.reclaimSize(uid(60000), more)
		if err != nil {
			f.t.Fatal(err)
		}
		if !fits {
			return id
		}
		wearPins(f, "worn", 1)
	}
}

// TestLatePinOutgrowsAnOwedReclaim: the reclaim of a removed file fits and is
// owed, and then a late pin makes it too long for a segment. It becomes a
// shortened reclaim, which nothing is charged for: without room the orphan
// stays and is owed no more, or it would take room from others for good.
func TestLatePinOutgrowsAnOwedReclaim(t *testing.T) {
	f := setup(t, "sim")
	smallWorn(t, f, false)
	policy := localPolicy(t, f)
	var held atomic.Bool // a front end's reference: puts the reclaim off
	policy.SetReferences(func(fsapi.ObjectID) bool { return held.Load() })
	f.c.Reclamation = policy
	f.start()
	k := f.create(f.c.Storage.Root, "kept")
	f.ok(fsapi.Command{Operation: fsapi.Write, Handle: k.Handle, Data: []byte("kept data")})
	f.ok(fsapi.Command{Operation: fsapi.Release, Handle: k.Handle})
	f.ok(fsapi.Command{Operation: fsapi.Forget, Object: k.Attr.Object, Count: 1})
	id := wearUntilFull(f)
	s := f.service
	reader := f.ok(fsapi.Command{Operation: fsapi.Open, Object: id, Flags: fsapi.OpenFlags{Access: fsapi.ReadOnly}, Unpinned: true}).Handle
	assertCode(t, fsapi.Result{Code: removeWornFile(f)}, fsapi.OK)
	if s.orphans[id] == 0 || s.history.owedBytes != s.orphans[id] {
		t.Fatalf("fixture: %d bytes owed for the reclaim, %d in all", s.orphans[id], s.history.owedBytes)
	}
	late := f.ok(fsapi.Command{Operation: fsapi.Open, Object: id, Flags: fsapi.OpenFlags{Access: fsapi.ReadWrite}}).Handle
	held.Store(true)
	f.ok(fsapi.Command{Operation: fsapi.Release, Handle: late})
	f.ok(fsapi.Command{Operation: fsapi.Release, Handle: reader})
	held.Store(false)

	most := s.config.Apply.MaxBytes
	s.config.Apply.MaxBytes = s.writer.Usage().Bytes // no room for any form
	f.ok(fsapi.Command{Operation: fsapi.Reap})
	if n := orphanCount(f); n != 1 {
		t.Fatalf("fixture: %d orphans, want the one without room", n)
	}
	if len(s.orphans) != 0 || s.history.owedBytes != 0 {
		t.Fatalf("the reclaim that is not charged for is still owed: %v, %d bytes", s.orphans, s.history.owedBytes)
	}
	s.config.Apply.MaxBytes = most
	f.ok(fsapi.Command{Operation: fsapi.Reap})
	checkCited(f, id)
	settled(f, id)
}
