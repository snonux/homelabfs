package tornwitness

import (
	"errors"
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
	for _, id := range launches {
		if err := os.WriteFile(filepath.Join(root, BirthTree, BirthLaunch+id), nil, 0o600); err != nil {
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
		got.FitBirth(c.cluster, c.node, c.starts)
		if (got.NotBorn() == "") != (c.says == "") || !strings.Contains(got.NotBorn(), c.says) {
			t.Errorf("%s: %q", name, got.NotBorn())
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
		r.FitBirth(cl5Cluster, cl5Node, nil)
		switch {
		case c.unread && (!errors.Is(err, ErrUnread) || !strings.Contains(err.Error(), c.says)):
			t.Errorf("%s: %v", name, err)
		case !c.unread && (err != nil || !strings.Contains(r.NotBorn(), c.says)):
			t.Errorf("%s: %q, %v", name, r.NotBorn(), err)
		}
	}
}
