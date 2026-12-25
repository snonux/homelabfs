//go:build linux || freebsd

package oldspace

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/oldspace/oldspacetest"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Attacks of the second look at fl5 (849fa1c6): mounts in an old workspace. The same cases run on
// Linux (bind mount, tmpfs) and on FreeBSD (nullfs, child dataset, tmpfs), where they need root:
//
//	GOOS=freebsd GOARCH=amd64 CGO_ENABLED=0 go test -c -o oldspace.test ./internal/oldspace
//	./oldspace.test -test.v -test.run '^TestReviewFl5bMounts$'
//
// On FreeBSD the child dataset needs a dataset that the test may make another one in:
// HFS_ZFS_MOUNTS=POOL/fl5. Without it that case is skipped, and the log says so. It is on ZFS as
// a whole then, also with nullfs, and leaves datasets below it that its log names.

// mounter puts something foreign on the directory at. It returns the path by which the foreign
// files are seen without the mount, or at itself.
type mounter struct {
	name string
	// dir is the parent of the test's directories, "" for a temporary one.
	dir   string
	mount func(t *testing.T, foreign, at string) (seen string)
}

// atChange runs do before the first change of a removal that was already looked through: the
// n-th change, counted from 0. Change 0 is the rename of the marker.
type atChange struct {
	FS
	n  int
	do func()
}

func (a *atChange) Place(ctx context.Context) (vfs.Place, error) {
	return oldspacetest.Before(ctx, a.FS, func() error {
		if a.n--; a.n == -1 {
			a.do()
		}
		return nil
	})
}

func TestReviewFl5bMounts(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("needs root to mount")
	}
	for _, m := range mounters(t) {
		for _, part := range []string{"progress", "journal", "data", "data/objects", "data/objects/3"} {
			// before the look; just after it; after the marker's rename and sync; in the middle
			for _, when := range []int{-1, 0, 2, 5} {
				t.Run(strings.Join([]string{m.name, strings.ReplaceAll(part, "/", "_"), []string{"before", "after-look", "", "after-marker", "", "", "middle"}[when+1]}, "/"), func(t *testing.T) {
					mountCase(t, m, part, when)
				})
			}
		}
		t.Run(m.name+"/whole-workspace", func(t *testing.T) { mountCase(t, m, ".", -1) })
	}
}

func mountCase(t *testing.T, m mounter, part string, when int) {
	base := m.dir
	if base == "" {
		base = t.TempDir()
	} else {
		var err error
		base, err = os.MkdirTemp(base, "case")
		must(t, err)
	}
	dir, foreign := filepath.Join(base, "workspaces"), filepath.Join(base, "source")
	must(t, os.Mkdir(dir, 0o700))
	must(t, os.Mkdir(foreign, 0o700))
	f, err := vfs.NewOS(t.Context(), dir)
	must(t, err)
	t.Cleanup(func() { _ = f.Close() })
	workspace(t, f, id(1), 5)
	workspace(t, f, id(2), 5)
	must(t, Proven(t.Context(), f, volume, id(2)))
	present := len(tree(t, f, id(2)))
	at, seen := filepath.Join(dir, id(1), part), ""
	put := func() {
		if _, err := os.Stat(at); err != nil {
			t.Skipf("%s went before the mount: this order has no case", part)
		}
		seen = m.mount(t, foreign, at)
		must(t, os.WriteFile(filepath.Join(seen, "journal"), []byte("all acknowledged data"), 0o600))
		must(t, os.MkdirAll(filepath.Join(seen, "sub"), 0o700))
		must(t, os.WriteFile(filepath.Join(seen, "sub", "more"), nil, 0o600))
		// The test shows nothing if the mount did not take.
		if _, err := os.Stat(filepath.Join(at, "journal")); err != nil {
			t.Fatalf("the mount does not show its files: %v", err)
		}
	}
	var fs FS = f
	if when < 0 {
		put()
	} else {
		fs = &atChange{f, when, put}
	}
	_, err = Remove(t.Context(), fs, volume, id(1), noPause)
	t.Logf("Remove: %v", err)
	if err == nil {
		t.Error("the workspace with a mount in it went")
	}
	if seen == "" {
		t.Fatal("nothing was mounted")
	}
	for _, name := range []string{"journal", "sub/more"} {
		if _, err := os.Stat(filepath.Join(seen, name)); err != nil {
			t.Errorf("a file behind the mount is gone: %v", err)
		}
	}
	if have := len(tree(t, f, id(2))); have != present {
		t.Errorf("the present workspace had %d names and has %d", present, have)
	}
	p, err := List(t.Context(), f, volume, id(2))
	t.Logf("a later start: free %v, kept %v, %v", p.Free, p.Kept, err)
}
