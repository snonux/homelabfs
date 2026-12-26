package tornwitness

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/vfs"
)

// The birth record as the scan reads it, on real directories, since the record names the
// number of its own file (birth.go). The commands and the start are asked in daemoncli.

var cl5Cluster, cl5Node = fsapi.UUID(streamBy(10, 20).Cluster), fsapi.UUID(streamBy(10, 20).Origin)

// cl5Born makes a journal root with a whole record of cl5Node and the launches given.
func cl5Born(t *testing.T, launches ...string) (root, born string) {
	t.Helper()
	root = filepath.Join(t.TempDir(), "root")
	born = filepath.Join(root, BirthTree, BirthFile)
	if err := errors.Join(os.MkdirAll(filepath.Dir(born), 0o700), os.WriteFile(born, nil, 0o600)); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(born)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := EncodeBirth(cl5Cluster, cl5Node, info.Sys().(*syscall.Stat_t).Ino)
	if err = errors.Join(err, os.WriteFile(born, raw, 0o600)); err != nil {
		t.Fatal(err)
	}
	for i, id := range launches {
		launches[i] = BirthLaunch + id
	}
	for _, name := range append(launches, BirthSince+"77") { // the time is asked of the file system in daemoncli
		if err := os.WriteFile(filepath.Join(root, BirthTree, name), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return root, born
}

func cl5ScanRoot(t *testing.T, root string) (Result, error) {
	t.Helper()
	d, err := vfs.NewOS(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = d.Close() }()
	return Scan(t.Context(), d, Question{Stream: torn, Sequence: 3}, nil)
}

func TestCl5TheScanReadsTheBirthRecord(t *testing.T) {
	a, b := "40000000-0000-0000-0000-0000000000a1", "40000000-0000-0000-0000-0000000000b2"
	root, _ := cl5Born(t, b, a)
	r, err := cl5ScanRoot(t, root)
	if err != nil || r.Birth == nil || r.Unborn != "" || strings.Join(r.Birth.Launches, " ") != a+" "+b || r.Unproved() != "" {
		t.Fatalf("%+v %q %v", r.Birth, r.Unborn, err)
	}
	for name, c := range map[string]struct {
		cluster, node fsapi.UUID
		starts        []string
		says          string
	}{
		"the node's own":       {cl5Cluster, cl5Node, []string{b, a}, ""},
		"another node":         {cl5Cluster, cl5Cluster, []string{a, b}, "not of this node"},
		"another cluster":      {cl5Node, cl5Node, []string{a, b}, "not of this node"},
		"a start more":         {cl5Cluster, cl5Node, []string{a, b, "40000000-0000-0000-0000-0000000000c3"}, "c3 is not in the record"},
		"a start less":         {cl5Cluster, cl5Node, []string{a}, "b2 is not in the control directory"},
		"another start":        {cl5Cluster, cl5Node, []string{a, "40000000-0000-0000-0000-0000000000c3"}, "c3 is not in the record"},
		"no start in the node": {cl5Cluster, cl5Node, nil, "a1 is not in the control directory"},
	} {
		got := r
		got.FitBirth(c.cluster, c.node, c.starts, 77)
		if (got.NotBorn() == "") != (c.says == "") || !strings.Contains(got.NotBorn(), c.says) {
			t.Errorf("%s: %q", name, got.NotBorn())
		}
	}
	for _, changed := range []int64{0, 76, 78, 770} { // the file was made anew: a copy file by file (S3)
		got := r
		got.FitBirth(cl5Cluster, cl5Node, []string{a, b}, changed)
		if !strings.Contains(got.NotBorn(), "a copy of a journal") {
			t.Errorf("born changed at %d, the record says 77: %q", changed, got.NotBorn())
		}
	}
}

func TestCl5BirthRecordsThatDoNotCount(t *testing.T) {
	for name, c := range map[string]struct {
		spoil  func(root, born string) error
		unread bool
		says   string
	}{
		"none":    {func(root, _ string) error { return os.RemoveAll(filepath.Join(root, BirthTree)) }, false, "has no birth record"},
		"cut off": {func(_, born string) error { return os.Rename(born, born+".tmp") }, false, "was cut off"},
		"another file": {func(_, born string) error {
			raw, err := os.ReadFile(born)
			return errors.Join(err, os.Rename(born, born+"-x"), os.WriteFile(born, raw, 0o600), os.Remove(born+"-x"))
		}, false, "a copy of a journal"},
		"half": {func(_, born string) error { return os.Truncate(born, 30) }, false, "does not count"},
		"a field more": {func(_, born string) error {
			return os.WriteFile(born, []byte(`{"format":"homelabfs.journal-birth/1","x":1}`), 0o600)
		}, false, "does not count"},
		"empty":        {func(_, born string) error { return os.Truncate(born, 0) }, false, "does not count"},
		"a stray file": {func(root, _ string) error { return os.WriteFile(filepath.Join(root, BirthTree, "x"), nil, 0o600) }, true, "birth-v1/x"},
		"a directory":  {func(root, _ string) error { return os.Mkdir(filepath.Join(root, BirthTree, "x"), 0o700) }, true, "birth-v1/x"},
		"a launch of no start": {func(root, _ string) error {
			return os.WriteFile(filepath.Join(root, BirthTree, BirthLaunch+"x"), nil, 0o600)
		}, true, "birth-v1/launch-x"},
		"no time": {func(root, _ string) error { return os.Remove(filepath.Join(root, BirthTree, BirthSince+"77")) }, false, "has 0 files since-TIME"},
		"two times": {func(root, _ string) error {
			return os.WriteFile(filepath.Join(root, BirthTree, BirthSince+"78"), nil, 0o600)
		}, false, "has 2 files since-TIME"},
		"a time with text": {func(root, _ string) error {
			return os.WriteFile(filepath.Join(root, BirthTree, BirthSince+"79"), []byte("x"), 0o600)
		}, true, "birth-v1/since-79"},
		"a time of another form": {func(root, _ string) error {
			return os.WriteFile(filepath.Join(root, BirthTree, BirthSince+"078"), nil, 0o600)
		}, true, "birth-v1/since-078"},
		"the time 0": {func(root, _ string) error {
			return os.WriteFile(filepath.Join(root, BirthTree, BirthSince+"0"), nil, 0o600)
		}, true, "birth-v1/since-0"},
		"born is a directory": {func(_, born string) error { return errors.Join(os.Remove(born), os.Mkdir(born, 0o700)) }, true, "birth-v1/born"},
		"the record is a file": {func(root, _ string) error {
			return errors.Join(os.RemoveAll(filepath.Join(root, BirthTree)), os.WriteFile(filepath.Join(root, BirthTree), nil, 0o600))
		}, true, "birth-v1"},
	} {
		root, born := cl5Born(t)
		if err := c.spoil(root, born); err != nil {
			t.Fatal(name, err)
		}
		r, err := cl5ScanRoot(t, root)
		r.FitBirth(cl5Cluster, cl5Node, nil, 77)
		switch {
		case c.unread && (!errors.Is(err, ErrUnread) || !strings.Contains(err.Error(), c.says)):
			t.Errorf("%s: %v", name, err)
		case !c.unread && (err != nil || !strings.Contains(r.NotBorn(), c.says)):
			t.Errorf("%s: %q, %v", name, r.NotBorn(), err)
		}
	}
}

// cl5NoRead gives EIO for each read of one file, as ZFS and btrfs do for a block whose check sum is wrong.
type cl5NoRead struct {
	*vfs.Simulator
	name string
}

type cl5NoReadFile struct{ vfs.File }

func (cl5NoReadFile) ReadAt(context.Context, []byte, int64) (int, error) { return 0, syscall.EIO }

func (d cl5NoRead) Open(ctx context.Context, name string, flag int, mode fs.FileMode) (vfs.File, error) {
	f, err := d.Simulator.Open(ctx, name, flag, mode)
	if err == nil && name == d.name {
		f = cl5NoReadFile{f}
	}
	return f, err
}

// The tool refuses for as long as any copy or journal cannot be read whole at that moment (the owner's
// decision on REVIEW-cl5-7.md, S2): each file of a disk that counts fails its read in turn, and the
// scan gives no result and names the file.
func TestCl5AFileThatCannotBeReadRefuses(t *testing.T) {
	d := newDisk(t)
	other := streamBy(11, 21)
	d.copyOf("origin-v3", streamBy(10, 19), 2)
	d.copyOf("replica-v3", other, 3)
	if r, err := d.scan(nil); err != nil || r.Unproved() != "" {
		t.Fatalf("the whole disk: %q, %v", r.Unproved(), err)
	}
	for _, name := range []string{fileOf("origin-v3", streamBy(10, 19), frameName(1)), fileOf("origin-v3", streamBy(10, 19), frameName(2)),
		fileOf("replica-v3", other, frameName(1)), fileOf("replica-v3", other, frameName(3))} {
		_, err := Scan(t.Context(), cl5NoRead{d.Simulator, name}, question(), nil)
		if !errors.Is(err, ErrUnread) || !errors.Is(err, syscall.EIO) || !strings.Contains(err.Error(), name) {
			t.Errorf("%s cannot be read, and the scan says %v", name, err)
		}
	}
}
