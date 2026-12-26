package daemoncli

import (
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// Task 9d5, slice 2b: READDIR through three real daemons on loopback.

func TestClientIOReaddir(t *testing.T) {
	s := newClientCluster(t)
	s.run(retentionServeOptions)
	root := s.root(2)
	file := s.must(2, createCommand(root, "file")).Attr
	dir := s.must(2, fsapi.Command{Operation: fsapi.Mkdir, Parent: root, Name: "dir", Mode: 0o755}).Attr
	link := s.must(2, fsapi.Command{Operation: fsapi.SymlinkOp, Parent: root, Name: "link", Data: []byte("file")}).Attr

	page := s.must(2, fsapi.Command{Operation: fsapi.Readdir, Object: root, Limit: 1024})
	if page.Attr == nil || page.Attr.Kind != fsapi.Directory || page.DirectoryRevision != page.Attr.Revision || !page.Generation.Valid() {
		t.Fatalf("page %+v", page)
	}
	want := []fsapi.DirEntry{
		{Name: "dir", Object: dir.Object, Revision: dir.Revision, Kind: fsapi.Directory},
		{Name: "file", Object: file.Object, Revision: file.Revision, Kind: fsapi.Regular},
		{Name: "link", Object: link.Object, Revision: link.Revision, Kind: fsapi.Symlink},
	}
	if len(page.Entries) != len(want) {
		t.Fatalf("entries %+v", page.Entries)
	}
	for i, e := range page.Entries {
		if e.Name != want[i].Name || e.Object != want[i].Object || e.Kind != want[i].Kind || e.Revision == 0 {
			t.Fatalf("entry %d: %+v, want name %s kind %v", i, e, want[i].Name, want[i].Kind)
		}
	}
	fromB := s.must(1, fsapi.Command{Operation: fsapi.Readdir, Object: root, Limit: 1})
	if len(fromB.Entries) != 1 || fromB.Entries[0].Name != "dir" || fromB.DirectoryRevision != page.DirectoryRevision {
		t.Fatalf("B's first page %+v", fromB)
	}
	next := s.must(1, fsapi.Command{Operation: fsapi.Readdir, Object: root, After: "dir", DirectoryRevision: fromB.DirectoryRevision, Generation: fromB.Generation, Limit: 2})
	if len(next.Entries) != 2 || next.Entries[0].Name != "file" || next.Entries[1].Name != "link" {
		t.Fatalf("B's continuation %+v", next.Entries)
	}

	s.must(2, createCommand(root, "later"))
	_, err := s.call(1, clientRoot, fsapi.Command{Operation: fsapi.Readdir, Object: root, After: "file", DirectoryRevision: page.DirectoryRevision, Generation: page.Generation, Limit: 1})
	refused(t, "continuation after a mutation", err, fsapi.Stale)
	_, err = s.call(0, clientRoot, fsapi.Command{Operation: fsapi.Readdir, Object: root, Limit: 1})
	refused(t, "readdir on A", err, fsapi.Unsupported)
	_, err = s.call(2, clientRoot, fsapi.Command{Operation: fsapi.Readdir, Object: file.Object, Limit: 1})
	refused(t, "readdir of a file", err, fsapi.NotDirectory)
}
