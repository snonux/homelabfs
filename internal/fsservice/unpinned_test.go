package fsservice

import (
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// Task 3d5: a caller whose references end with the serving generation may ask
// for none of the durable pins (Command.Unpinned). The random model of such
// readers is TestRandomReaders.

// unpinnedFile is a volume with room and one file that nothing references.
func unpinnedFile(t *testing.T) (*fixture, fsapi.ObjectID) {
	t.Helper()
	f := setup(t, "sim")
	f.c.Reclamation = localPolicy(t, f)
	f.start()
	a := f.create(f.c.Storage.Root, "a")
	f.ok(fsapi.Command{Operation: fsapi.Write, Handle: a.Handle, Data: []byte("contents")})
	f.ok(fsapi.Command{Operation: fsapi.Release, Handle: a.Handle})
	f.ok(fsapi.Command{Operation: fsapi.Forget, Object: a.Attr.Object, Count: 1})
	return f, a.Attr.Object
}

func (f *fixture) wantPins(when string, pins, unpinned int) {
	f.t.Helper()
	if n := f.service.heldPins(); n != pins || f.service.unpinned != unpinned {
		f.t.Fatalf("%s: %d pins and %d lifetimes without one, want %d and %d", when, n, f.service.unpinned, pins, unpinned)
	}
}

// Such a lookup and read journal nothing, though there is room. Without the
// flag the same commands journal a pin and its release.
func TestUnpinnedReadsJournalNothing(t *testing.T) {
	f, id := unpinnedFile(t)
	read := func(unpinned bool) uint64 {
		t.Helper()
		before := f.service.selection.Through.Position.Sequence
		f.ok(fsapi.Command{Operation: fsapi.Lookup, Parent: f.c.Storage.Root, Name: "a", Unpinned: unpinned})
		h := f.ok(fsapi.Command{Operation: fsapi.Open, Object: id, Flags: fsapi.OpenFlags{Access: fsapi.ReadOnly}, Unpinned: unpinned}).Handle
		f.data(h, []byte("contents"))
		f.ok(fsapi.Command{Operation: fsapi.Release, Handle: h})
		f.ok(fsapi.Command{Operation: fsapi.Forget, Object: id, Count: 1})
		f.wantPins("after a read", 0, 0)
		return f.service.selection.Through.Position.Sequence - before
	}
	if n := read(true); n != 0 {
		t.Fatalf("a read without a pin journaled %d frames", n)
	}
	if n := read(false); n < 2 {
		t.Fatalf("a read journaled %d frames, want its pin and release", n)
	}
}

// A writer of a file that is read without a pin still gets its own, before it
// can write, and it covers the readers until the last reference ends.
func TestWriterPinsWhatIsReadWithoutPin(t *testing.T) {
	f, id := unpinnedFile(t)
	f.ok(fsapi.Command{Operation: fsapi.Lookup, Parent: f.c.Storage.Root, Name: "a", Unpinned: true})
	f.wantPins("looked up", 0, 1)
	w := f.ok(fsapi.Command{Operation: fsapi.Open, Object: id, Flags: fsapi.OpenFlags{Access: fsapi.ReadWrite}}).Handle
	f.wantPins("open for writing", 1, 0)
	r := f.ok(fsapi.Command{Operation: fsapi.Open, Object: id, Flags: fsapi.OpenFlags{Access: fsapi.ReadOnly}, Unpinned: true}).Handle
	f.ok(fsapi.Command{Operation: fsapi.Release, Handle: w})
	f.ok(fsapi.Command{Operation: fsapi.Forget, Object: id, Count: 1})
	f.wantPins("read under the writer's pin", 1, 0)
	f.ok(fsapi.Command{Operation: fsapi.Release, Handle: r})
	f.wantPins("closed", 0, 0)
}

// The root's lifetime has no pin anyway and is not counted as one without.
func TestUnpinnedLookupOfTheRoot(t *testing.T) {
	f, _ := unpinnedFile(t)
	root := f.c.Storage.Root
	f.ok(fsapi.Command{Operation: fsapi.Lookup, Parent: root, Name: ".", Unpinned: true})
	f.wantPins("root looked up", 0, 0)
	f.ok(fsapi.Command{Operation: fsapi.Forget, Object: root, Count: 1})
	f.wantPins("root forgotten", 0, 0)
}

// The guard itself refuses an open that truncates. Through Dispatch this does
// not show: fsapi refuses every open that truncates and only reads.
func TestUnpinnedOpenThatTruncatesIsRefused(t *testing.T) {
	open := fsapi.Command{Operation: fsapi.Open, Flags: fsapi.OpenFlags{Access: fsapi.ReadOnly}}
	if !onlyReads(open) {
		t.Fatal("an open for reading may not ask for no pin")
	}
	open.Flags.Truncate = true
	if onlyReads(open) {
		t.Fatal("an open that truncates may ask for no pin")
	}
}

// Only a lookup and an open that only reads may ask, and never under
// controlled views, whose references may outlive the generation.
func TestUnpinnedIsOnlyForReaders(t *testing.T) {
	f, id := unpinnedFile(t)
	for name, c := range map[string]fsapi.Command{
		"open for writing":     {Operation: fsapi.Open, Object: id, Flags: fsapi.OpenFlags{Access: fsapi.WriteOnly}},
		"open for both":        {Operation: fsapi.Open, Object: id, Flags: fsapi.OpenFlags{Access: fsapi.ReadWrite}},
		"open that truncates":  {Operation: fsapi.Open, Object: id, Flags: fsapi.OpenFlags{Access: fsapi.ReadOnly, Truncate: true}},
		"create of a new file": {Operation: fsapi.Create, Parent: f.c.Storage.Root, Name: "b", Mode: 0o666, Flags: fsapi.OpenFlags{Access: fsapi.ReadOnly, Create: true}},
		"getattr":              {Operation: fsapi.Getattr, Object: id},
	} {
		c.Unpinned = true
		if code := f.try(c).Code; code != fsapi.Invalid {
			t.Errorf("%s: %v, want invalid", name, code)
		}
	}
	f.service.config.RequireControlledViews = true // the worker is idle
	defer func() { f.service.config.RequireControlledViews = false }()
	if code := f.try(fsapi.Command{Operation: fsapi.Lookup, Parent: f.c.Storage.Root, Name: "a", Unpinned: true}).Code; code != fsapi.Invalid {
		t.Errorf("under controlled views: %v, want invalid", code)
	}
}
