package apply

import (
	"errors"
	"os"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/storage"
	"git.buetow.org/homelabfs/internal/vfs"
	"git.buetow.org/homelabfs/internal/vfs/vfstest"
)

// suspendable is a store with one object whose progress root is p.
func suspendable(t *testing.T, p storage.Filesystem) (*fixture, Result) {
	t.Helper()
	f := newFixture(t, "sim")
	f.create("a", oid(20))
	f.write(oid(20), 0, []byte("payload"))
	r, err := f.replay(fresh(t, "sim", vfs.Config{}), fresh(t, "sim", vfs.Config{}), p, f.config)
	if err != nil {
		t.Fatal(err)
	}
	return f, r
}

// TestImageCutAnywhere (7d5): wherever the power goes in a suspend, no image is
// unfinished, and a later suspend works, or refuses a whole image without its
// APPLIED as before.
func TestImageCutAnywhere(t *testing.T) {
	var f *fixture
	var r Result
	vfstest.Sweep(t, func(t *testing.T, c *vfstest.Cut) {
		f, r = suspendable(t, c)
	}, func(t *testing.T, _ *vfstest.Cut) error {
		_, err := r.SuspendRestart(t.Context(), f.reader(), 1<<20)
		return err
	}, func(t *testing.T, c *vfstest.Cut) {
		image := false
		for _, name := range progressFiles(t, c) {
			if !strings.HasPrefix(name, "image-") || !strings.HasSuffix(name, ".json") {
				continue
			}
			image = true
			raw, err := readFile(t.Context(), c, name, 0, 1<<20)
			if err == nil {
				_, err = storage.DecodeImage(raw, f.config.Storage.Limits)
			}
			if err != nil {
				t.Fatalf("the cut shows %s unfinished: %v", name, err)
			}
		}
		_, err := r.SuspendRestart(t.Context(), f.reader(), 1<<20)
		if err != nil && (!image || !errors.Is(err, fsapi.Stale)) {
			t.Fatalf("the suspend after the cut: %v", err)
		}
	})
}

// TestUnfinishedImageIsNamed (7d5): an unfinished image of an older version is
// refused and kept; the refusal names it. A missing one is written.
func TestUnfinishedImageIsNamed(t *testing.T) {
	for state, size := range map[string]int64{"empty": 0, "short": 40, "missing": -1} {
		t.Run(state, func(t *testing.T) {
			p := fresh(t, "sim", vfs.Config{})
			f, r := suspendable(t, p)
			if _, err := r.SuspendRestart(t.Context(), f.reader(), 1<<20); err != nil {
				t.Fatal(err)
			}
			name := imageName(f.config.Workspace, uint64(len(f.selection.Effects)-1))
			err := p.Unlink(t.Context(), "APPLIED")
			if err == nil && size < 0 {
				err = p.Unlink(t.Context(), name)
			}
			if err != nil {
				t.Fatal(err)
			}
			if size >= 0 {
				file, err := p.Open(t.Context(), name, os.O_WRONLY, 0)
				if err != nil {
					t.Fatal(err)
				}
				if err := file.Truncate(t.Context(), size); err != nil {
					t.Fatal(err)
				}
			}
			_, err = r.SuspendRestart(t.Context(), f.reader(), 1<<20)
			if size < 0 {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), name) || !strings.Contains(err.Error(), "unfinished") {
				t.Fatalf("the refusal does not name the unfinished %s: %v", name, err)
			}
		})
	}
}
