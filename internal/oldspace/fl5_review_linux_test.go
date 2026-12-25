package oldspace

import (
	"context"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"git.buetow.org/homelabfs/internal/oldspace/oldspacetest"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Attacks of the independent review of fl5 (77c9d83b). TestReviewFl5F<N>_* are its findings,
// red until settled; the others are guards.

// atFirst runs do once, just before the first name of a removal goes.
type atFirst struct {
	FS
	do func()
}

// The removal goes through open directories now. Its first change is the name of the marker,
// which is no name that goes: do runs after it and its sync, before the third change.
func (a *atFirst) Place(ctx context.Context) (vfs.Place, error) {
	n := 0
	return oldspacetest.Before(ctx, a.FS, func() error {
		if n++; n == 3 && a.do != nil {
			do := a.do
			a.do = nil
			do()
		}
		return nil
	})
}

// two is a directory with an old workspace and the one that LAST names, and a foreign one
// beside it on the same file system.
func two(t *testing.T) (dir, foreign string, f *vfs.OS) {
	t.Helper()
	base := t.TempDir()
	dir, foreign = filepath.Join(base, "workspaces"), filepath.Join(base, "source")
	must(t, os.Mkdir(dir, 0o700))
	must(t, os.Mkdir(foreign, 0o700))
	must(t, os.WriteFile(filepath.Join(foreign, "journal"), []byte("all acknowledged data"), 0o600))
	f, err := vfs.NewOS(t.Context(), dir)
	must(t, err)
	t.Cleanup(func() { _ = f.Close() })
	workspace(t, f, id(1), 5)
	workspace(t, f, id(2), 5)
	must(t, Proven(t.Context(), f, volume, id(2)))
	return dir, foreign, f
}

func bind(t *testing.T, from, to string) {
	t.Helper()
	if err := syscall.Mount(from, to, "", syscall.MS_BIND, ""); err != nil {
		t.Skipf("no bind mount: %v", err)
	}
	t.Cleanup(func() { _ = syscall.Unmount(to, syscall.MNT_DETACH) })
}

func whole(t *testing.T, foreign string) {
	t.Helper()
	if _, err := os.Stat(filepath.Join(foreign, "journal")); err != nil {
		t.Errorf("the removal took a file from outside the workspace: %v", err)
	}
}

// A bind mount of the same file system has the same device number on Linux, so the look
// through the workspace does not see it.
func TestReviewFl5F1_ABindMountInAnOldWorkspace(t *testing.T) {
	dir, foreign, f := two(t)
	bind(t, foreign, filepath.Join(dir, id(1), "progress"))
	_, err := Remove(t.Context(), f, volume, id(1), noPause)
	t.Log(err)
	whole(t, foreign)
}

// The device is asked in the look only. Something mounted after it, another file system too,
// is emptied.
func TestReviewFl5F1_AMountAfterTheLook(t *testing.T) {
	dir, _, f := two(t)
	at := filepath.Join(dir, id(1), "progress")
	a := &atFirst{FS: f, do: func() {
		if err := syscall.Mount("tmpfs", at, "tmpfs", 0, "size=1m"); err != nil {
			t.Skipf("no tmpfs: %v", err)
		}
		t.Cleanup(func() { _ = syscall.Unmount(at, syscall.MNT_DETACH) })
		must(t, os.WriteFile(filepath.Join(at, "journal"), []byte("x"), 0o600))
	}}
	_, err := Remove(t.Context(), a, volume, id(1), noPause)
	t.Log(err)
	whole(t, at)
}

// Directories of the old workspace become symlinks to those of the present one, or to a
// foreign one, after the look: nothing behind them goes.
func TestReviewFl5ASymlinkAfterTheLook(t *testing.T) {
	for _, part := range []string{"progress", "journal", "data/objects", "data"} {
		for _, target := range []string{"present", "foreign"} {
			t.Run(part+" "+target, func(t *testing.T) {
				dir, foreign, f := two(t)
				before := len(tree(t, f, id(2)))
				a := &atFirst{FS: f, do: func() {
					at := filepath.Join(dir, id(1), part)
					must(t, os.Rename(at, filepath.Join(filepath.Dir(dir), "away")))
					to := foreign
					if target == "present" {
						to = filepath.Join(dir, id(2), part)
						if rel, err := filepath.Rel(filepath.Dir(at), to); err == nil {
							to = rel
						}
					}
					must(t, os.Symlink(to, at))
				}}
				_, err := Remove(t.Context(), a, volume, id(1), noPause)
				t.Log(err)
				whole(t, foreign)
				if after := len(tree(t, f, id(2))); after != before {
					t.Errorf("the present workspace had %d names and has %d", before, after)
				}
			})
		}
	}
}

// A hard link from an old workspace leaves the other name and its bytes.
func TestReviewFl5AHardLink(t *testing.T) {
	dir, foreign, f := two(t)
	must(t, os.Link(filepath.Join(foreign, "journal"), filepath.Join(dir, id(1), "data", "linked")))
	_, err := Remove(t.Context(), f, volume, id(1), noPause)
	must(t, err)
	whole(t, foreign)
}
