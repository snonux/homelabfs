package filestore

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// While the exclusion is held no broker opens store or copy, and none can be
// excluded while it runs. The read is the newest state.
func TestExclusionKeepsBrokersOut(t *testing.T) {
	dir, copyDir := layout(t), copyLayout(t)
	b := mustOpenCopied(t, dir, copyDir)
	if _, err := ExcludeUnprivileged(dir, copyDir); !errors.Is(err, ErrLocked) {
		t.Fatalf("beside a broker: %v", err)
	}
	mustPutAll(t, b, script())
	if err := b.Close(); err != nil {
		t.Fatal(err)
	}
	e, err := ExcludeUnprivileged(dir, copyDir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := OpenCopiedUnprivileged(dir, copyDir); !errors.Is(err, ErrLocked) {
		t.Errorf("a broker beside the exclusion: %v", err)
	}
	if _, err := openWith(copyDir, os.Getuid(), copyDirs, (*os.File).Sync); !errors.Is(err, ErrLocked) {
		t.Errorf("the copy alone: %v", err)
	}
	r, err := e.Read()
	if err != nil {
		t.Fatal(err)
	}
	if got, err := r.Get(guard); err != nil || string(got) != "revision 3" {
		t.Errorf("read %q, %v", got, err)
	}
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Read(); !errors.Is(err, ErrClosed) {
		t.Errorf("read after Close: %v", err)
	}
	mustOpenCopied(t, dir, copyDir)
}

func mustPutAll(t *testing.T, c *Copied, records [][2]string) {
	t.Helper()
	for _, s := range records {
		if err := c.Put(s[0], []byte(s[1])); err != nil {
			t.Fatal(err)
		}
	}
}

// A store or copy put in place of the locked one is not excluded: another
// broker could have it open. It is noticed before and during the read.
func TestExclusionNoticesAReplacedDirectory(t *testing.T) {
	for _, which := range []int{0, 1} {
		for _, during := range []bool{false, true} {
			dirs := []string{layout(t), copyLayout(t)}
			e, err := ExcludeUnprivileged(dirs[0], dirs[1])
			if err != nil {
				t.Fatal(err)
			}
			replaced := false
			replace := func() {
				if replaced {
					return
				}
				replaced = true
				other := []func(*testing.T) string{layout, copyLayout}[which](t)
				if err := errors.Join(os.Rename(dirs[which], filepath.Join(t.TempDir(), "old")), os.Rename(other, dirs[which])); err != nil {
					t.Fatal(err)
				}
			}
			if during {
				e.read.onRead = replace
			} else {
				replace()
			}
			if _, err := e.Read(); !errors.Is(err, ErrReplaced) {
				t.Errorf("directory %d, during %v: %v", which, during, err)
			}
			_ = e.Close()
		}
	}
}

// Exclude has the checks of Open: nobody but root's own store is excluded.
func TestExcludeChecksThePlaces(t *testing.T) {
	if _, err := Exclude(layout(t), copyLayout(t)); !errors.Is(err, ErrUnsafe) {
		t.Errorf("Exclude: %v", err)
	}
}
