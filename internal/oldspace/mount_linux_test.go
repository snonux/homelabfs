package oldspace

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"git.buetow.org/homelabfs/internal/vfs"
)

// Another file system that somebody mounted in an old workspace: all of the workspace stays.
func TestMountInAWorkspaceStays(t *testing.T) {
	dir := t.TempDir()
	f, err := vfs.NewOS(t.Context(), dir)
	must(t, err)
	defer func() { _ = f.Close() }()
	workspace(t, f, id(1), 5)
	workspace(t, f, id(2), 5)
	must(t, Proven(t.Context(), f, volume, id(2)))
	at := filepath.Join(dir, id(1), "progress")
	if err := syscall.Mount("tmpfs", at, "tmpfs", 0, "size=1m"); err != nil {
		t.Skipf("no tmpfs: %v", err)
	}
	t.Cleanup(func() { _ = syscall.Unmount(at, syscall.MNT_DETACH) })
	must(t, os.WriteFile(filepath.Join(at, "foreign"), nil, 0o600))
	before := tree(t, f, id(1))
	if _, err := Remove(t.Context(), f, volume, id(1), noPause); err == nil {
		t.Fatal("removed")
	} else {
		t.Log(err)
	}
	if after := tree(t, f, id(1)); len(after) != len(before) {
		t.Fatalf("%d names before, %d after", len(before), len(after))
	}
}
