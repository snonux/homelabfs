package viewdigest

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/labrunner/treedigest"
	"git.buetow.org/homelabfs/internal/storage"
)

var volume = fsapi.UUID{1, 2, 3, 4, 5, 6, 0x47, 8, 0x89}

func id(n byte) fsapi.ObjectID { return fsapi.ObjectID{Home: volume, Allocation: fsapi.UUID{n}} }

func object(n byte, kind fsapi.Kind, nlink uint64) storage.Object {
	return storage.Object{Attr: fsapi.Attr{Object: id(n), Kind: kind, Mode: 0o644, UID: uint32(n), GID: 7, Nlink: nlink}}
}

func entry(parent byte, name string, target byte) storage.Entry {
	t := id(target)
	return storage.Entry{Parent: id(parent), Name: name, Target: &t}
}

type volumeOf struct {
	storage.Image
	data map[fsapi.ObjectID][]byte
}

func (v *volumeOf) read(_ context.Context, o fsapi.ObjectID, p []byte, offset int64) (int, error) {
	data, ok := v.data[o]
	if !ok {
		return 0, fsapi.IO
	}
	return bytes.NewReader(data).ReadAt(p, offset)
}

// sample: / has d (2), d/e (3), big (4) also named d/e/again, link (5), a removed name, and
// the removed but open object 6.
func sample() *volumeOf {
	big := bytes.Repeat([]byte("0123456789abcde\n"), 10_000) // more than one read
	v := &volumeOf{data: map[fsapi.ObjectID][]byte{id(4): big, id(6): []byte("gone")}}
	v.Root = id(1)
	file, link, open := object(4, fsapi.Regular, 2), object(5, fsapi.Symlink, 1), object(6, fsapi.Regular, 0)
	file.Attr.Size, link.Text, open.Attr.Size = int64(len(big)), []byte("d/e"), 4
	v.Objects = []storage.Object{file, link, open, object(3, fsapi.Directory, 2), object(2, fsapi.Directory, 3), object(1, fsapi.Directory, 3)}
	v.Entries = []storage.Entry{entry(3, "again", 4), entry(2, "e", 3), entry(1, "d", 2), entry(1, "big", 4), entry(1, "link", 5), {Parent: id(1), Name: "gone"}}
	return v
}

func TestTreeOfAnImage(t *testing.T) {
	v := sample()
	got, n, err := treeOf(t.Context(), v.Image, v.read)
	if err != nil {
		t.Fatal(err)
	}
	big := v.data[id(4)]
	want := []treedigest.Object{
		{Names: []string{""}, Kind: fsapi.Directory, Mode: 0o644, UID: 1, GID: 7},
		{Names: []string{"d"}, Kind: fsapi.Directory, Mode: 0o644, UID: 2, GID: 7},
		{Names: []string{"d/e"}, Kind: fsapi.Directory, Mode: 0o644, UID: 3, GID: 7},
		{Names: []string{"big", "d/e/again"}, Kind: fsapi.Regular, Mode: 0o644, UID: 4, GID: 7, Size: uint64(len(big)), SHA256: sha256.Sum256(big)},
		{Names: []string{"link"}, Kind: fsapi.Symlink, Mode: 0o644, UID: 5, GID: 7, Target: "d/e"},
	}
	a, errA := treedigest.Digest(volume, 3, got)
	b, errB := treedigest.Digest(volume, 3, want)
	if err := errors.Join(errA, errB); err != nil || a != b || n != uint64(len(big)) {
		t.Fatalf("%d bytes, %v\n%+v\n%+v", n, err, got, want)
	}
}

// What is damaged gets an error that says so, never a digest of the rest.
func TestDamageIsNoTree(t *testing.T) {
	attr := func(v *volumeOf, n byte) *fsapi.Attr {
		i := slices.IndexFunc(v.Objects, func(o storage.Object) bool { return o.Attr.Object == id(n) })
		return &v.Objects[i].Attr
	}
	for name, tc := range map[string]struct {
		edit func(*volumeOf)
		want string
	}{
		"no root":                {func(v *volumeOf) { v.Root = id(9) }, "root is missing"},
		"root is a file":         {func(v *volumeOf) { v.Root = id(4) }, "no directory"},
		"object twice":           {func(v *volumeOf) { v.Objects = append(v.Objects, v.Objects[0]) }, "listed twice"},
		"name without an object": {func(v *volumeOf) { v.Entries = append(v.Entries, entry(1, "x", 9)) }, "not in the volume"},
		"object elsewhere": {func(v *volumeOf) {
			e := entry(1, "x", 4)
			e.Target = &fsapi.ObjectID{Home: fsapi.UUID{9}, Allocation: id(4).Allocation}
			v.Entries = append(v.Entries, e)
		}, "not in the volume"},
		"a name is lost":       {func(v *volumeOf) { v.Entries = v.Entries[1:] }, "has 2 links"},
		"a link too many":      {func(v *volumeOf) { attr(v, 4).Nlink = 3 }, "has 3 links"},
		"directory links":      {func(v *volumeOf) { attr(v, 2).Nlink = 2 }, "has 2 links"},
		"removed, still named": {func(v *volumeOf) { v.Entries = append(v.Entries, entry(1, "x", 6)) }, "has 0 links"},
		"subtree cut off":      {func(v *volumeOf) { v.Entries = slices.Delete(v.Entries, 2, 3) }, "in no directory"},
		"empty one cut off":    {func(v *volumeOf) { v.Entries = v.Entries[2:]; attr(v, 4).Nlink = 1; attr(v, 2).Nlink = 2 }, "has 2 links"},
		"names in a file":      {func(v *volumeOf) { v.Entries = append(v.Entries, entry(4, "x", 5)) }, "no directory"},
		"names in no object":   {func(v *volumeOf) { v.Entries = append(v.Entries, entry(9, "x", 5)) }, "in no directory"},
		"two names of a directory": {func(v *volumeOf) {
			v.Entries = append(v.Entries, entry(1, "x", 3))
		}, "second name"},
		"a loop":         {func(v *volumeOf) { v.Entries = append(v.Entries, entry(3, "x", 2)) }, "second name"},
		"the root in it": {func(v *volumeOf) { v.Entries = append(v.Entries, entry(3, "x", 1)) }, "second name"},
		"short content":  {func(v *volumeOf) { v.data[id(4)] = v.data[id(4)][1:] }, "its size is"},
		"long content":   {func(v *volumeOf) { v.data[id(4)] = append(v.data[id(4)], 0) }, "its size is"},
		"unreadable":     {func(v *volumeOf) { delete(v.data, id(4)) }, "content of \"big\""},
		"deep path": {func(v *volumeOf) {
			for i := range v.Entries {
				v.Entries[i].Name = strings.Repeat(v.Entries[i].Name, 6000)
			}
		}, "more than"},
	} {
		t.Run(name, func(t *testing.T) {
			v := sample()
			tc.edit(v)
			if got, _, err := treeOf(t.Context(), v.Image, v.read); err == nil || got != nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("%+v, %v; want %q", got, err, tc.want)
			}
		})
	}
}

func TestContentAtTheEdges(t *testing.T) {
	for _, size := range []int{0, 1, 64<<10 - 1, 64 << 10, 64<<10 + 1, 128 << 10} {
		data := bytes.Repeat([]byte{7}, size)
		read := func(_ context.Context, _ fsapi.ObjectID, p []byte, at int64) (int, error) {
			if at >= int64(len(data)) {
				return 0, io.EOF
			}
			return bytes.NewReader(data).ReadAt(p, at)
		}
		got, err := content(t.Context(), fsapi.Attr{Size: int64(size)}, read)
		if err != nil || got != sha256.Sum256(data) {
			t.Errorf("%d bytes: %x, %v", size, got, err)
		}
	}
}
