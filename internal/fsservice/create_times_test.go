package fsservice

import (
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
)

func bornCommand(parent fsapi.ObjectID, at, mt fsapi.Timestamp) fsapi.Command {
	return fsapi.Command{Operation: fsapi.Create, Parent: parent, Name: "born", Mode: 0o600, Flags: fsapi.OpenFlags{Access: fsapi.ReadOnly, Create: true, Exclusive: true}, Attributes: fsapi.Attributes{Atime: &at, Mtime: &mt}}
}

// TestCreateBringsItsTimes: the times of an exclusive Create are in its one
// mutation, selected and in the redo alike, and the file has them from its
// first revision on, also after a replay (task 8m5).
func TestCreateBringsItsTimes(t *testing.T) {
	f := setup(t, "sim")
	f.start()
	at, mt := fsapi.Timestamp{Seconds: 1}, fsapi.Timestamp{Seconds: 1<<32 - 1}
	before := f.service.Status().SourcePosition.Sequence
	r := f.ok(bornCommand(f.c.Storage.Root, at, mt))
	if r.Attr.Atime != at || r.Attr.Mtime != mt || r.Attr.Ctime == at || r.Attr.Revision != 1 {
		t.Fatalf("created as %+v", r.Attr)
	}
	if n := f.service.Status().SourcePosition.Sequence - before; n != 3 {
		t.Fatalf("%d frames, want the mutation, its commit and the pin", n)
	}
	f.release(r.Handle)
	f.restart()
	l := f.ok(fsapi.Command{Operation: fsapi.Lookup, Parent: f.c.Storage.Root, Name: "born"})
	if l.Attr.Atime != at || l.Attr.Mtime != mt || l.Attr.Ctime != r.Attr.Ctime {
		t.Fatalf("after the replay %+v", l.Attr)
	}
}

// TestCreateRefusesWhatItCannotCarry: nothing is made and nothing dropped in silence.
func TestCreateRefusesWhatItCannotCarry(t *testing.T) {
	f := setup(t, "sim")
	f.start()
	root, at, mode, id := f.c.Storage.Root, fsapi.Timestamp{Seconds: 1}, uint16(0o600), uint32(1)
	for name, change := range map[string]func(*fsapi.Command){
		"not exclusive": func(c *fsapi.Command) { c.Flags.Exclusive = false },
		"no time":       func(c *fsapi.Command) { c.Attributes.Mtime = &fsapi.Timestamp{Nanoseconds: 1_000_000_000} },
		"atime now":     func(c *fsapi.Command) { c.Attributes.Atime, c.Attributes.AtimeNow = nil, true },
		"mtime now":     func(c *fsapi.Command) { c.Attributes.MtimeNow = true },
		"mode":          func(c *fsapi.Command) { c.Attributes.Mode = &mode },
		"uid":           func(c *fsapi.Command) { c.Attributes.UID = &id },
		"gid":           func(c *fsapi.Command) { c.Attributes.GID = &id },
		"mkdir":         func(c *fsapi.Command) { c.Operation, c.Flags = fsapi.Mkdir, fsapi.OpenFlags{} },
		"symlink":       func(c *fsapi.Command) { c.Operation, c.Flags, c.Data = fsapi.SymlinkOp, fsapi.OpenFlags{}, []byte("x") },
	} {
		c := bornCommand(root, at, at)
		change(&c)
		c.Mount = f.c.Storage.Volume
		if err := f.service.Dispatch(t.Context(), fsapi.NewRequest(fsapi.Cred{UID: 1000, GID: 1001}), c); err != fsapi.Invalid {
			t.Errorf("%s: %v", name, err)
		}
	}
	if r := f.request(fsapi.Command{Operation: fsapi.Lookup, Parent: root, Name: "born"}); r.Code != fsapi.NotFound {
		t.Fatal("something was made", r)
	}
}

// TestLogicalCreateBringsItsTimes: the owner's RAM planner, which other nodes'
// requests go through, plans the same mutation.
func TestLogicalCreateBringsItsTimes(t *testing.T) {
	f := newLogicalFixture(t)
	at, mt := fsapi.Timestamp{Seconds: 5}, fsapi.Timestamp{Seconds: 6}
	p := f.plan(logicalCred(), bornCommand(f.local.c.Storage.Root, at, mt))
	id := p.Mutation.Intent.Arguments.(record.Create).Object
	for _, edits := range [][]record.ObjectEdit{p.Mutation.Redo.Objects, p.Mutation.Intent.SelectedMetadata} {
		found := false
		for _, e := range edits {
			if e.Object == id {
				found = e.After.Atime == at && e.After.Mtime == mt
			}
		}
		if !found {
			t.Fatalf("the new file in %+v", edits)
		}
	}
}
