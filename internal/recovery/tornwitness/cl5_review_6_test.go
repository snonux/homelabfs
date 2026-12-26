package tornwitness

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"git.buetow.org/homelabfs/internal/vfs"
)

// Sixth review of cl5 (REVIEW-cl5-6.md), place 4: what cl5Row does not build, on a real file system. None of these may count.
func TestRcl6DisksThatNoRowBuilds(t *testing.T) {
	for name, put := range map[string]func(root string) error{
		"replica-lost-v3 is a link to an empty directory": func(root string) error { return os.Symlink(t.TempDir(), filepath.Join(root, lostTree)) },
		"replica-lost-v3 is a link to nothing":            func(root string) error { return os.Symlink("nowhere", filepath.Join(root, lostTree)) },
		"replica-lost-v3 is a file":                       func(root string) error { return os.WriteFile(filepath.Join(root, lostTree), nil, 0o600) },
		"the tree of a later version":                     func(root string) error { return os.Mkdir(filepath.Join(root, "replica-lost-v4"), 0o700) },
		"replica-lost-v3 cannot be read":                  func(root string) error { return os.Mkdir(filepath.Join(root, lostTree), 0) },
		"a frame straight in replica-lost-v3": func(root string) error {
			return errors.Join(os.Mkdir(filepath.Join(root, lostTree), 0o700), os.WriteFile(filepath.Join(root, lostTree, frameName(1)), nil, 0o600))
		},
		"moved away within the root": func(root string) error { return os.Mkdir(filepath.Join(root, lostTree+"-old"), 0o700) },
	} {
		root := filepath.Join(t.TempDir(), "root")
		if err := errors.Join(os.Mkdir(root, 0o700), put(root)); err != nil {
			t.Fatal(name, err)
		}
		d, err := vfs.NewOS(t.Context(), root)
		if err != nil {
			t.Fatal(name, err)
		}
		r, err := Scan(t.Context(), d, Question{Stream: torn, Sequence: 3}, nil)
		if err == nil && r.Unproved() == "" {
			t.Errorf("%s: the disk counts", name)
		}
		t.Logf("%s: %q, %v", name, r.Unproved(), err)
		if err := d.Close(); err != nil {
			t.Fatal(err)
		}
	}
}
