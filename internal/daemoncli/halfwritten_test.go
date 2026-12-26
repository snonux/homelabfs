//go:build linux

package daemoncli

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/oldspace"
)

// Without trim no start takes a workspace of an earlier one for its own, whatever is in it
// (docs/spec/Durability/06-old-workspaces.md, "What a volume opens from"; task 6m5). A power cut
// leaves in one that was being written any part of what was not synced. Here every file of the
// old workspaces but the markers is what such a cut can leave, and worse: empty, half, of other
// bytes, or gone, under each marker, and named by LAST or not. Each start makes a workspace of
// its own and has every acknowledged byte.
func TestNoStartTakesAHalfWrittenWorkspace(t *testing.T) {
	const files = 3
	leaves := []struct {
		name string
		cut  func(path string, raw []byte) error
	}{
		{"empty", func(p string, _ []byte) error { return os.Truncate(p, 0) }},
		{"half", func(p string, raw []byte) error { return os.Truncate(p, int64(len(raw)/2)) }},
		{"other bytes", func(p string, raw []byte) error {
			return os.WriteFile(p, bytes.Repeat([]byte{0xa5}, len(raw)), 0o600)
		}},
		{"gone", func(p string, _ []byte) error { return os.Remove(p) }},
	}
	for _, leave := range leaves {
		for _, state := range []string{oldspace.Starting, oldspace.Marker, oldspace.Stopped, ""} {
			for _, key := range []bool{false, true} {
				for _, last := range []bool{true, false} {
					t.Run(leave.name+"/"+state, func(t *testing.T) {
						c := removingVolume(t)
						c.RemoveOldWorkspaces = key
						l := openVolumeWith(t, c, nfsDefault)
						putTailFiles(t, l, 0, files)
						id := currentOf(l)
						closeTrimVolume(t, l)
						damageWorkspace(t, c, id, leave.cut)
						setMarker(t, c, id, state)
						if !last {
							if err := os.Remove(filepath.Join(workspacesDir(c), oldspace.Pointer)); err != nil {
								t.Fatal(err)
							}
						}
						for range 2 {
							l = swept(t, c)
							if currentOf(l) == id {
								t.Fatal("the start took the old workspace")
							}
							checkTailFiles(t, l, files)
							closeTrimVolume(t, l)
						}
					})
				}
			}
		}
	}
}

// damageWorkspace puts every file below data, journal and progress of id through cut.
func damageWorkspace(t *testing.T, c Config, id string, cut func(string, []byte) error) {
	t.Helper()
	n := 0
	for _, part := range []string{"data", "journal", "progress"} {
		err := filepath.WalkDir(filepath.Join(workspacesDir(c), id, part), func(p string, e fs.DirEntry, err error) error {
			if err != nil || e.IsDir() {
				return err
			}
			n++
			raw, err := os.ReadFile(p)
			return errors.Join(err, cut(p, raw))
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if n < 8 { // two format markers, the index, and the files of the root and of three objects
		t.Fatalf("only %d files", n)
	}
}

func setMarker(t *testing.T, c Config, id, state string) {
	t.Helper()
	dir := filepath.Join(workspacesDir(c), id)
	have := markerOf(t, c, id)
	if !slices.Contains([]string{oldspace.Starting, oldspace.Marker, oldspace.Stopped}, have) {
		t.Fatalf("marker %q", have)
	}
	if state == have {
		return
	}
	was := filepath.Join(dir, have)
	var err error
	if state == "" {
		err = os.Remove(was)
	} else {
		err = os.Rename(was, filepath.Join(dir, state))
	}
	if err != nil {
		t.Fatal(err)
	}
}
