package nfsdev

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestUnfinishedVolume (7d5): a volume whose volume.json is empty, short or
// missing is refused by Open and by Init. The refusal names the file, and says
// that the directory can go only when no start ever opened the volume.
func TestUnfinishedVolume(t *testing.T) {
	for _, state := range []string{"empty", "short", "missing"} {
		for _, opened := range []bool{false, true} {
			name := state + ", never opened"
			if opened {
				name = state + ", opened before"
			}
			t.Run(name, func(t *testing.T) {
				dir := filepath.Join(t.TempDir(), "volume")
				if err := Init(t.Context(), dir, 0o755); err != nil {
					t.Fatal(err)
				}
				if opened {
					v, err := Open(t.Context(), dir)
					if err != nil {
						t.Fatal(err)
					}
					if err := v.Close(); err != nil {
						t.Fatal(err)
					}
				}
				cutManifest(t, filepath.Join(dir, "volume.json"), state)
				_, openErr := Open(t.Context(), dir)
				initErr := Init(t.Context(), dir, 0o755)
				if !errors.Is(initErr, fs.ErrExist) {
					t.Fatalf("Init over the volume: %v", initErr)
				}
				for _, err := range []error{openErr, initErr} {
					wantAdvice(t, err, filepath.Join(dir, "volume.json"), opened)
				}
				if _, err := os.Stat(filepath.Join(dir, "source")); err != nil {
					t.Fatal(err)
				}
			})
		}
	}
}

func cutManifest(t *testing.T, path, state string) {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err == nil {
		err = os.Remove(path)
	}
	switch {
	case err != nil:
	case state == "empty":
		err = os.WriteFile(path, nil, 0o600)
	case state == "short":
		err = os.WriteFile(path, raw[:len(raw)/2], 0o600)
	}
	if err != nil {
		t.Fatal(err)
	}
}

func wantAdvice(t *testing.T, err error, path string, opened bool) {
	t.Helper()
	if err == nil {
		t.Fatal("the unfinished volume was accepted")
	}
	want, not := "if nothing is to be mounted here and no init runs now, remove the directory", "do not remove"
	if opened {
		want, not = not, want
	}
	if s := err.Error(); !strings.Contains(s, path) || !strings.Contains(s, want) || strings.Contains(s, not) {
		t.Fatalf("the refusal should name %s and say %q: %v", path, want, err)
	}
}

// TestAdviceForAnEmptyMountPoint (rc5, review 7d5 N6): the directory of a volume
// whose file system is not mounted looks like an interrupted init. The advice to
// remove it has to say so, or a new volume is made that a later mount hides.
func TestAdviceForAnEmptyMountPoint(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "volume.json")
	_, err := Open(t.Context(), dir)
	wantAdvice(t, err, path, false)
	wantAdvice(t, Init(t.Context(), dir, 0o755), path, false)
}

// TestInitOverAWholeVolume: the advice is only for an unfinished one.
func TestInitOverAWholeVolume(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "volume")
	if err := Init(t.Context(), dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := Init(t.Context(), dir, 0o755); !errors.Is(err, fs.ErrExist) || strings.Contains(err.Error(), "unfinished") {
		t.Fatalf("Init over a whole volume: %v", err)
	}
}

// wantNoRemoval wants a refusal that names path, says that data may be there and
// gives no advice to remove anything.
func wantNoRemoval(t *testing.T, err error, path string) {
	t.Helper()
	if err == nil {
		t.Fatal("the directory was accepted")
	}
	s := err.Error()
	if !strings.Contains(s, path) || !strings.Contains(s, "data may be there") || !strings.Contains(s, "do not remove or change anything") || strings.Contains(s, "remove the directory") {
		t.Fatalf("the refusal should name %s and advise to change nothing: %v", path, err)
	}
}

// TestNoRemovalOfAForeignDirectory (7d5, review B1): a wrong path is a directory
// that was never opened as a volume, and it holds somebody's data.
func TestNoRemovalOfAForeignDirectory(t *testing.T) {
	for _, alone := range []bool{true, false} {
		dir := filepath.Join(t.TempDir(), "volume")
		if alone {
			if err := os.Mkdir(dir, 0o700); err != nil {
				t.Fatal(err)
			}
		} else {
			if err := Init(t.Context(), dir, 0o755); err != nil {
				t.Fatal(err)
			}
			cutManifest(t, filepath.Join(dir, "volume.json"), "missing")
		}
		if err := os.WriteFile(filepath.Join(dir, "thesis.txt"), []byte("mine"), 0o600); err != nil {
			t.Fatal(err)
		}
		_, err := Open(t.Context(), dir)
		wantNoRemoval(t, err, filepath.Join(dir, "volume.json"))
		wantNoRemoval(t, Init(t.Context(), dir, 0o755), filepath.Join(dir, "volume.json"))
	}
}

// TestNoRemovalOfACopyWithData (7d5, review B1): a copy of a used volume without
// the contents of workspaces holds all its data in source.
func TestNoRemovalOfACopyWithData(t *testing.T) {
	for _, state := range []string{"empty", "short", "missing"} {
		t.Run(state, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "volume")
			if err := Init(t.Context(), dir, 0o755); err != nil {
				t.Fatal(err)
			}
			v, err := Open(t.Context(), dir)
			if err != nil {
				t.Fatal(err)
			}
			create(t, v, "kept")
			if err := v.Close(); err != nil {
				t.Fatal(err)
			}
			ws := filepath.Join(dir, "workspaces")
			if err := errors.Join(os.RemoveAll(ws), os.Mkdir(ws, 0o700)); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(dir, "volume.json")
			cutManifest(t, path, state)
			_, err = Open(t.Context(), dir)
			wantNoRemoval(t, err, path)
			wantNoRemoval(t, Init(t.Context(), dir, 0o755), path)
		})
	}
}
