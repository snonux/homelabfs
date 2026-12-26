package normalnode

import (
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// Task 9d5, slice 2b: READDIR of C's and B's clients, with kind and revision.
// The same over sockets is in daemoncli (clientio_readdir_test.go).

func readdirOf(object fsapi.ObjectID, limit int) fsapi.Command {
	return fsapi.Command{Operation: fsapi.Readdir, Object: object, Limit: limit}
}

func readdirNames(entries []fsapi.DirEntry) []string {
	names := make([]string, len(entries))
	for i, e := range entries {
		names[i] = e.Name
	}
	return names
}

// listed wants every live name of dir, each with the object's kind and the
// entry's revision, and the directory's own revision and attributes.
func listedDir(t *testing.T, c *clientWorld, i int, dir fsapi.ObjectID, want []fsapi.DirEntry) fsapi.Result {
	t.Helper()
	r := c.callsAs(i, fsapi.Cred{}, readdirOf(dir, 1024))
	if r.Code != fsapi.OK {
		t.Fatalf("readdir: %v", r.Code)
	}
	if r.Attr == nil || r.Attr.Object != dir || r.Attr.Kind != fsapi.Directory || r.DirectoryRevision != r.Attr.Revision || !r.Generation.Valid() {
		t.Fatalf("directory of the page: attr %+v revision %d generation %v", r.Attr, r.DirectoryRevision, r.Generation)
	}
	if len(r.Entries) != len(want) {
		t.Fatalf("entries %v, want %v", readdirNames(r.Entries), readdirNames(want))
	}
	for n, e := range r.Entries {
		if e.Name != want[n].Name || e.Object != want[n].Object || e.Kind != want[n].Kind {
			t.Fatalf("entry %d: %+v, want %+v", n, e, want[n])
		}
		if e.Revision == 0 {
			t.Fatalf("entry %q has no revision", e.Name)
		}
		got := c.done(i, fsapi.Command{Operation: fsapi.Getattr, Object: e.Object})
		if got.Code != fsapi.OK || got.Attr.Kind != e.Kind || got.Attr.Object != e.Object {
			t.Fatalf("entry %q: getattr %+v, listed kind %v", e.Name, got.Attr, e.Kind)
		}
	}
	return r
}

func entryOf(c *clientWorld, i int, parent fsapi.ObjectID, name string, kind fsapi.Kind) fsapi.DirEntry {
	c.t.Helper()
	id, code := c.looksUp(i, name)
	if parent != c.rootOf(i) {
		r := c.done(i, fsapi.Command{Operation: fsapi.Lookup, Parent: parent, Name: name, Unreferenced: true})
		if r.Code != fsapi.OK {
			c.t.Fatalf("lookup %q: %v", name, r.Code)
		}
		id = r.Attr.Object
	} else if code != fsapi.OK {
		c.t.Fatalf("lookup %q: %v", name, code)
	}
	attr := c.done(i, fsapi.Command{Operation: fsapi.Getattr, Object: id})
	if attr.Code != fsapi.OK || attr.Attr.Kind != kind {
		c.t.Fatalf("%q: %+v, want kind %v", name, attr.Attr, kind)
	}
	return fsapi.DirEntry{Name: name, Object: id, Kind: kind}
}

// Every entry of a directory is listed, with its kind and revision. A page
// smaller than the directory continues at the same revision. A mutation of
// that directory makes the continuation Stale.
func TestClientReaddir(t *testing.T) {
	c := newLedgerWorld(t, 9800, 64)
	root := c.rootOf(roleC)
	file := c.file(roleC, "file")
	dir := c.done(roleC, fsapi.Command{Operation: fsapi.Mkdir, Parent: root, Name: "dir", Mode: 0o755}).Attr.Object
	link := c.done(roleC, fsapi.Command{Operation: fsapi.SymlinkOp, Parent: root, Name: "link", Data: []byte("file")}).Attr.Object
	c.done(roleC, fsapi.Command{Operation: fsapi.Create, Parent: dir, Name: "inside", Mode: 0o644, Flags: clientFlags})
	c.net.settle()

	want := []fsapi.DirEntry{
		entryOf(c, roleC, root, "dir", fsapi.Directory),
		entryOf(c, roleC, root, "file", fsapi.Regular),
		entryOf(c, roleC, root, "link", fsapi.Symlink),
	}
	if want[1].Object != file || want[0].Object != dir || want[2].Object != link {
		t.Fatalf("created objects %+v", want)
	}
	page := listedDir(t, c, roleC, root, want)
	listedDir(t, c, roleB, root, want)
	listedDir(t, c, roleC, dir, []fsapi.DirEntry{entryOf(c, roleC, dir, "inside", fsapi.Regular)})
	checkDirectoryPages(t, c, root, page)
}

func checkDirectoryPages(t *testing.T, c *clientWorld, root fsapi.ObjectID, page fsapi.Result) {
	t.Helper()
	var got []string
	after, revision, gen := "", uint64(0), page.Generation
	for {
		cmd := readdirOf(root, 1)
		cmd.After, cmd.DirectoryRevision, cmd.Generation = after, revision, gen
		if after == "" {
			cmd.Generation = fsapi.UUID{}
		}
		r := c.callsAs(roleC, fsapi.Cred{}, cmd)
		if r.Code != fsapi.OK {
			t.Fatalf("page after %q: %v", after, r.Code)
		}
		if r.DirectoryRevision != page.DirectoryRevision || r.Generation != page.Generation {
			t.Fatalf("page after %q: revision %d generation %v", after, r.DirectoryRevision, r.Generation)
		}
		if len(r.Entries) == 0 {
			break
		}
		if len(r.Entries) != 1 {
			t.Fatalf("page after %q: %d entries", after, len(r.Entries))
		}
		got = append(got, r.Entries[0].Name)
		after, revision, gen = r.Entries[0].Name, r.DirectoryRevision, r.Generation
	}
	if !slices.Equal(got, []string{"dir", "file", "link"}) {
		t.Fatalf("paged names %v", got)
	}

	c.file(roleC, "later")
	stale := readdirOf(root, 1)
	stale.After, stale.DirectoryRevision, stale.Generation = "file", page.DirectoryRevision, page.Generation
	if r := c.callsAs(roleC, fsapi.Cred{}, stale); r.Code != fsapi.Stale {
		t.Fatalf("continuation after a mutation: %v, want Stale", r.Code)
	}
}

// A refusal of A takes no slot. What this path does not carry is refused
// before a mutation is sent.
func TestClientReaddirRefusals(t *testing.T) {
	c := newLedgerWorld(t, 9801, 64)
	volume := c.authority.Volumes[0].Volume
	root, user := c.rootOf(roleC), fsapi.Cred{UID: 1000, GID: 1000}
	file := c.file(roleC, "file")
	c.done(roleC, fsapi.Command{Operation: fsapi.Mkdir, Parent: root, Name: "closed", Mode: 0o700})
	c.net.settle()
	page := c.callsAs(roleC, fsapi.Cred{}, readdirOf(root, 1024))
	if page.Code != fsapi.OK {
		t.Fatalf("setup readdir: %v", page.Code)
	}
	foreign := fsapi.ObjectID{Home: volume, Allocation: page.Entries[0].Object.Allocation}
	foreign.Home[0] ^= 1
	long := string(make([]byte, 256))
	slots := c.published()

	for _, x := range []struct {
		what    string
		cred    fsapi.Cred
		command fsapi.Command
		want    fsapi.Errno
	}{
		{"readdir of a file", fsapi.Cred{}, readdirOf(file, 1), fsapi.NotDirectory},
		{"readdir of a closed directory", user, readdirOf(c.done(roleC, fsapi.Command{Operation: fsapi.Lookup, Parent: root, Name: "closed", Unreferenced: true}).Attr.Object, 1), fsapi.Permission},
		{"limit 0", fsapi.Cred{}, readdirOf(root, 0), fsapi.Invalid},
		{"negative limit", fsapi.Cred{}, readdirOf(root, -1), fsapi.Invalid},
		{"limit above a page", fsapi.Cred{}, readdirOf(root, 1025), fsapi.Invalid},
		{"after without a revision", fsapi.Cred{}, fsapi.Command{Operation: fsapi.Readdir, Object: root, After: "file", Limit: 1}, fsapi.Invalid},
		{"revision without a generation", fsapi.Cred{}, fsapi.Command{Operation: fsapi.Readdir, Object: root, DirectoryRevision: page.DirectoryRevision, Limit: 1}, fsapi.Stale},
		{"another generation", fsapi.Cred{}, fsapi.Command{Operation: fsapi.Readdir, Object: root, DirectoryRevision: page.DirectoryRevision, Generation: foreign.Home, Limit: 1}, fsapi.Stale},
		{"after too long", fsapi.Cred{}, fsapi.Command{Operation: fsapi.Readdir, Object: root, After: long, DirectoryRevision: page.DirectoryRevision, Generation: page.Generation, Limit: 1}, fsapi.Invalid},
		{"readdir on another volume", fsapi.Cred{}, readdirOf(foreign, 1), fsapi.Unsupported},
		{"readdir by handle", fsapi.Cred{}, fsapi.Command{Operation: fsapi.Readdir, Object: root, Handle: 1, Limit: 1}, fsapi.Unsupported},
	} {
		checkDirectoryRefusal(t, c, x.what, x.cred, x.command, x.want)
	}
	if r := c.callsAs(roleA, fsapi.Cred{}, readdirOf(root, 1)); r.Code != fsapi.Unsupported {
		t.Fatalf("readdir on A: %v", r.Code)
	}
	c.net.settle()
	if n := c.published(); n != slots {
		t.Fatalf("slot %d, not %d", n, slots)
	}
}

func checkDirectoryRefusal(t *testing.T, c *clientWorld, what string, cred fsapi.Cred, command fsapi.Command, want fsapi.Errno) {
	t.Helper()
	before := c.net.requestsSent()
	if got := c.callsAs(roleC, cred, command).Code; got != want {
		t.Errorf("%s: %v, want %v", what, got, want)
	}
	if c.net.requestsSent() != before {
		t.Errorf("%s: a mutation was sent", what)
	}
	if !c.quiescent() {
		t.Fatalf("%s: A holds it", what)
	}
}
