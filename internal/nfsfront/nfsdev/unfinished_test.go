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
	want, not := "remove the directory", "do not remove"
	if opened {
		want, not = not, want
	}
	if s := err.Error(); !strings.Contains(s, path) || !strings.Contains(s, want) || strings.Contains(s, not) {
		t.Fatalf("the refusal should name %s and say %q: %v", path, want, err)
	}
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
