package normalnode

import (
	"crypto/sha256"
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/labrunner/treedigest"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/viewdigest"
)

func treeRoot() treedigest.Object {
	return treedigest.Object{Names: []string{""}, Kind: fsapi.Directory, Mode: 0o755}
}

func treeFile(mode uint16, id uint32, data string, names ...string) treedigest.Object {
	return treedigest.Object{Names: names, Kind: fsapi.Regular, Mode: mode, UID: id, GID: id, Size: uint64(len(data)), SHA256: sha256.Sum256([]byte(data))}
}

// inspected wants view to have exactly want at cut.
func inspected(t *testing.T, view *logicalview.Store, volume fsapi.UUID, cut record.SelectedRef, want []treedigest.Object) {
	t.Helper()
	digest, err := treedigest.Digest(volume, cut.Slot.Serial, want)
	if err != nil {
		t.Fatal(err)
	}
	got, err := viewdigest.Inspect(t.Context(), view, volume, cut)
	if err != nil || got.Digest != digest || got.Objects != len(want) || got.Cut != cut {
		t.Fatalf("%+v, %v; want %s of %d objects", got, err, digest, len(want))
	}
}

// What a client did over the lab mount is in the digest of the view that A committed, as a
// list made by hand says it: the steps of the smoke probe up to L05, without their reads.
func TestInspectWhatTheLabMountWrote(t *testing.T) {
	w := newLabMount(t, 90220)
	dir := func(name string) fsapi.ObjectID {
		return w.ok(fsapi.Command{Operation: fsapi.Mkdir, Parent: w.root, Name: name, Mode: 0o700}).Attr.Object
	}
	file := func(parent fsapi.ObjectID, name, data string) fsapi.ObjectID {
		f := w.ok(fsapi.Command{Operation: fsapi.Create, Parent: parent, Name: name, Mode: 0o644, Flags: clientFlags}).Attr.Object
		if data != "" {
			w.ok(fsapi.Command{Operation: fsapi.Write, Object: f, Data: []byte(data)})
		}
		return f
	}
	uid := uint32(21001)
	mode := func(m uint16) *uint16 { return &m }

	l2 := dir("L02")
	f := file(l2, "payload", "content")
	w.ok(fsapi.Command{Operation: fsapi.Setattr, Object: f, Attributes: fsapi.Attributes{UID: &uid, GID: &uid}})
	l3 := dir("L03")
	w.ok(fsapi.Command{Operation: fsapi.Mkdir, Parent: l3, Name: "directory", Mode: 0o755})
	w.ok(fsapi.Command{Operation: fsapi.Rmdir, Parent: l3, Name: "directory"})
	f = file(l3, "a", "first")
	file(l3, "b", "second")
	w.ok(fsapi.Command{Operation: fsapi.RenameOp, Parent: l3, Name: "a", Destination: l3, DestinationMount: l3.Home, NewName: "b"})
	w.ok(fsapi.Command{Operation: fsapi.Truncate, Object: f, Size: 2})
	w.ok(fsapi.Command{Operation: fsapi.LinkOp, Object: f, Destination: l3, DestinationMount: l3.Home, NewName: "link"})
	view, volume := w.closureOfA().view, w.root.Home
	tree := []treedigest.Object{treeRoot(),
		{Names: []string{"L02"}, Kind: fsapi.Directory, Mode: 0o700}, treeFile(0o644, uid, "content", "L02/payload"),
		{Names: []string{"L03"}, Kind: fsapi.Directory, Mode: 0o700}, treeFile(0o644, 0, "fi", "L03/b", "L03/link")}
	linked := *view.Frontiers().Visible
	inspected(t, view, volume, linked, tree)

	w.ok(fsapi.Command{Operation: fsapi.Unlink, Parent: l3, Name: "link"})
	l4 := dir("L04")
	f = file(l4, "private", "private")
	w.ok(fsapi.Command{Operation: fsapi.Setattr, Object: f, Attributes: fsapi.Attributes{UID: &uid, GID: &uid}})
	w.ok(fsapi.Command{Operation: fsapi.Setattr, Object: f, Attributes: fsapi.Attributes{Mode: mode(0o600)}})
	w.ok(fsapi.Command{Operation: fsapi.Setattr, Object: l4, Attributes: fsapi.Attributes{Mode: mode(0o755)}})
	l5 := dir("L05")
	f = file(l5, "locked", "")
	w.ok(fsapi.Command{Operation: fsapi.Truncate, Object: f, Size: 4096})
	w.ok(fsapi.Command{Operation: fsapi.Write, Object: f, Data: []byte("mmap")})
	tree[4].Names = []string{"L03/b"}
	inspected(t, view, volume, *view.Frontiers().Visible, append(tree,
		treedigest.Object{Names: []string{"L04"}, Kind: fsapi.Directory, Mode: 0o755}, treeFile(0o600, uid, "private", "L04/private"),
		treedigest.Object{Names: []string{"L05"}, Kind: fsapi.Directory, Mode: 0o700}, treeFile(0o644, 0, "mmap"+string(make([]byte, 4092)), "L05/locked")))
	// The view went on, so nobody can answer for the cut before.
	if got, err := viewdigest.Inspect(t.Context(), view, volume, linked); !errors.Is(err, viewdigest.ErrOtherCut) || got != (viewdigest.Inspection{}) {
		t.Fatalf("an older cut: %+v, %v", got, err)
	}
	t.Logf("%d changes, C's first one among them", w.published())
}

// B, which fell behind, rebuilds the volume from its own disk. Its digest is that of the
// list, and so is A's.
func TestInspectARebuiltReplica(t *testing.T) {
	w := newRebuildWorld(t, 6820)
	w.writes(roleC, "after1")
	w.writes(roleB, "after2")
	w.meets()
	w.catchesUp()
	replica, err := w.c.rebuildReplica(t.Context(), w.settings())
	if err != nil {
		t.Fatal(err)
	}
	cut, _ := w.closureOfA().published.Newest()
	volume := w.authority.Volumes[0].Volume
	want := []treedigest.Object{treeRoot()}
	for _, name := range []string{"slot 1", "slot 2", "slot 3", "after1", "after2"} {
		want = append(want, treeFile(0o644, 0, "", name))
	}
	inspected(t, replica, volume, cut, want)
	inspected(t, w.closureOfA().view, volume, cut, want)
	behind := cut
	behind.Slot.Serial--
	for name, x := range map[string]struct {
		volume fsapi.UUID
		cut    record.SelectedRef
		want   error
	}{"another cut": {volume, behind, viewdigest.ErrOtherCut}, "no cut": {volume, record.SelectedRef{}, viewdigest.ErrOtherCut}, "another volume": {fsapi.UUID{9}, cut, fsapi.CrossDevice}} {
		if got, err := viewdigest.Inspect(t.Context(), replica, x.volume, x.cut); !errors.Is(err, x.want) || got != (viewdigest.Inspection{}) {
			t.Errorf("%s: %+v, %v", name, got, err)
		}
	}
}
