package apply

import (
	"context"
	"errors"
	"sort"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/storage"
	"git.buetow.org/homelabfs/internal/vfs"
)

// progressFiles lists the regular files of a progress root, sorted.
func progressFiles(t *testing.T, p storage.Filesystem) []string {
	t.Helper()
	dir, err := p.OpenDir(t.Context(), ".")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = dir.Close() }()
	var names []string
	for {
		page, err := dir.ReadDir(t.Context(), 64)
		for _, e := range page {
			if e.Info.Mode.IsRegular() {
				names = append(names, e.Name)
			}
		}
		if err != nil || len(page) == 0 {
			break
		}
	}
	sort.Strings(names)
	return names
}

func images(names []string) int {
	n := 0
	for _, name := range names {
		if strings.HasPrefix(name, "image-") {
			n++
		}
	}
	return n
}

// TestSuspendWritesOneImage (storage step S4a, plan 2.1): applying effects
// writes no catalog image and no APPLIED, at replay and at every Advance;
// only a controlled suspend (the restart of the removed 9p path) publishes one image and
// APPLIED, a second suspend without a commit between reuses that image, and
// the published cut reopens through the barriered restart.
func TestSuspendWritesOneImage(t *testing.T) {
	f := newFixture(t, "sim")
	f.create("a", oid(20))
	for i := range 40 {
		f.write(oid(20), i, []byte{byte(i)})
	}
	data, journal, progress := fresh(t, "sim", vfs.Config{}), fresh(t, "sim", vfs.Config{}), fresh(t, "sim", vfs.Config{})
	result, err := f.replay(data, journal, progress, f.config)
	if err != nil {
		t.Fatal(err)
	}
	if got := progressFiles(t, progress); len(got) != 0 {
		t.Fatalf("replay of %d effects left %d progress files (%d images), want none", len(f.selection.Effects), len(got), images(got))
	}
	for i := range 40 {
		f.write(oid(20), 40+i, []byte{byte(i)})
		if err = result.Advance(t.Context(), f.reader(), f.selection); err != nil {
			t.Fatal(err)
		}
	}
	if got := progressFiles(t, progress); len(got) != 0 {
		t.Fatalf("40 advances left %d progress files (%d images), want none", len(got), images(got))
	}
	f.oracle(result.Store)
	token, err := result.SuspendRestart(t.Context(), f.reader(), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	if got := progressFiles(t, progress); len(got) != 2 || images(got) != 1 || got[0] != "APPLIED" {
		t.Fatalf("suspend published %v, want APPLIED and one image", got)
	}
	// A second suspend of the same cut (no commit between) reuses the image.
	if _, err = result.SuspendRestart(t.Context(), f.reader(), 1<<20); err != nil {
		t.Fatal(err)
	}
	if got := progressFiles(t, progress); len(got) != 2 || images(got) != 1 {
		t.Fatalf("second suspend of the same cut published %v", got)
	}
	reopened, err := token.Reopen(t.Context(), data, journal, progress, f.reader(), f.config.Authorizer)
	if err != nil {
		t.Fatal(err)
	}
	f.oracle(reopened.Store)
	// A later commit, then a suspend: one more image, APPLIED moves on.
	f.write(oid(20), 0, []byte("later"))
	if err = reopened.Advance(t.Context(), f.reader(), f.selection); err != nil {
		t.Fatal(err)
	}
	if got := progressFiles(t, progress); images(got) != 1 {
		t.Fatalf("advance after reopen published an image: %v", got)
	}
	if _, err = reopened.SuspendRestart(t.Context(), f.reader(), 1<<20); err != nil {
		t.Fatal(err)
	}
	if got := progressFiles(t, progress); len(got) != 3 || images(got) != 2 {
		t.Fatalf("suspend after a commit published %v, want APPLIED and two images", got)
	}
	// A fresh replay accepts the published APPLIED of the suspended workspace.
	f.config.Workspace = uid(1001)
	again, err := f.replay(fresh(t, "sim", vfs.Config{}), fresh(t, "sim", vfs.Config{}), progress, f.config)
	if err != nil {
		t.Fatal(err)
	}
	f.oracle(again.Store)
}

// TestSuspendRespectsProgressBudget: the image budget now limits suspends
// only. A suspend that does not fit is refused with NoSpace and publishes
// nothing; the result stays usable and applying more effects still works.
func TestSuspendRespectsProgressBudget(t *testing.T) {
	f := newFixture(t, "sim")
	f.create("a", oid(20))
	f.write(oid(20), 0, []byte("payload"))
	config := f.config
	config.MaxProgressBytes = progressSize + 16
	progress := fresh(t, "sim", vfs.Config{})
	result, err := f.replay(fresh(t, "sim", vfs.Config{}), fresh(t, "sim", vfs.Config{}), progress, config)
	if err != nil {
		t.Fatalf("replay under a progress budget smaller than one image: %v", err)
	}
	if _, err = result.SuspendRestart(t.Context(), f.reader(), 1<<20); !errors.Is(err, fsapi.NoSpace) {
		t.Fatalf("suspend over the progress budget: %v", err)
	}
	if got := progressFiles(t, progress); len(got) != 0 {
		t.Fatalf("refused suspend left %v", got)
	}
	f.write(oid(20), 0, []byte("more"))
	if err = result.Advance(t.Context(), f.reader(), f.selection); err != nil {
		t.Fatal(err)
	}
	f.oracle(result.Store)
}

// TestSuspendRefusesForeignOrHalfPublishedImage: an image of the cut that
// differs from the store's, or one whose APPLIED was never written (a
// suspend stopped between the two), refuses the suspend with Stale and
// changes nothing; a fresh replay still opens.
func TestSuspendRefusesForeignOrHalfPublishedImage(t *testing.T) {
	for _, test := range []string{"other-bytes", "half-published"} {
		t.Run(test, func(t *testing.T) {
			f := newFixture(t, "sim")
			f.create("a", oid(20))
			f.write(oid(20), 0, []byte("payload"))
			progress := fresh(t, "sim", vfs.Config{})
			config := f.config
			stop := errors.New("stop after the image")
			armed := test == "half-published"
			config.Hook = func(_ context.Context, b Boundary) error {
				if armed && b == ImageDurable {
					armed = false
					return stop
				}
				return nil
			}
			result, err := f.replay(fresh(t, "sim", vfs.Config{}), fresh(t, "sim", vfs.Config{}), progress, config)
			if err != nil {
				t.Fatal(err)
			}
			if test == "other-bytes" {
				name := imageName(config.Workspace, uint64(len(f.selection.Effects)-1))
				if err = writeFile(t.Context(), progress, name, []byte(`{"not":"this cut"}`)); err != nil {
					t.Fatal(err)
				}
			} else if _, err = result.SuspendRestart(t.Context(), f.reader(), 1<<20); !errors.Is(err, stop) {
				t.Fatalf("first suspend: %v", err)
			}
			before := progressFiles(t, progress)
			if _, err = result.SuspendRestart(t.Context(), f.reader(), 1<<20); !errors.Is(err, fsapi.Stale) {
				t.Fatalf("suspend over %s image: %v", test, err)
			}
			if after := progressFiles(t, progress); strings.Join(after, ",") != strings.Join(before, ",") {
				t.Fatalf("refused suspend changed the progress root: %v -> %v", before, after)
			}
			config.Hook = nil
			config.Workspace = uid(1001)
			again, err := f.replay(fresh(t, "sim", vfs.Config{}), fresh(t, "sim", vfs.Config{}), progress, config)
			if err != nil {
				t.Fatal(err)
			}
			f.oracle(again.Store)
		})
	}
}
