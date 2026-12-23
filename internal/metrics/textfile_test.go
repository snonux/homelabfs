package metrics

import (
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

// p15 review 1, B2: whoever swaps the temporary file for a symlink never
// makes the symlink's target world-readable. The swapper runs against many
// writes; a machine that never hits the window cannot fail the test falsely.
func TestWriteTextfileSwappedTemporary(t *testing.T) {
	base := t.TempDir()
	dir, secret := filepath.Join(base, "textfile"), filepath.Join(base, "secret")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(secret, []byte("private"), 0o600); err != nil {
		t.Fatal(err)
	}
	var stop atomic.Bool
	done := make(chan struct{})
	go func() {
		defer close(done)
		for !stop.Load() {
			entries, _ := os.ReadDir(dir)
			for _, e := range entries {
				if strings.HasSuffix(e.Name(), ".tmp") && e.Type().IsRegular() {
					name := filepath.Join(dir, e.Name())
					if os.Remove(name) == nil {
						_ = os.Symlink(secret, name)
					}
				}
			}
		}
	}()
	defer func() { stop.Store(true); <-done }()
	for i := range 500 {
		_ = WriteTextfile(dir, nodeA, []byte("# TYPE a gauge\na 1\n")) // may fail: its file was taken away
		st, err := os.Stat(secret)
		if err != nil {
			t.Fatal(err)
		}
		if st.Mode().Perm() != 0o600 {
			t.Fatalf("write %d: the private file became %v", i, st.Mode().Perm())
		}
	}
}

// p15 review 1, B2: a directory that group or others can write, or that
// belongs to neither the caller nor root, is refused before anything is
// written to it. In a safe one the file is readable by the exporter.
func TestWriteTextfileDirectoryOwnership(t *testing.T) {
	dir := t.TempDir()
	for _, c := range []struct {
		mode os.FileMode
		ok   bool
	}{{0o700, true}, {0o755, true}, {0o775, false}, {0o757, false}, {0o777 | os.ModeSticky, false}} {
		if err := os.Chmod(dir, c.mode); err != nil {
			t.Fatal(err)
		}
		err := WriteTextfile(dir, nodeA, []byte("# TYPE a gauge\na 1\n"))
		if (err == nil) != c.ok {
			t.Errorf("directory mode %v: %v", c.mode, err)
		}
		name := filepath.Join(dir, BridgeFileName(nodeA))
		if st, err := os.Stat(name); (err == nil) != c.ok || err == nil && st.Mode().Perm() != 0o644 {
			t.Errorf("directory mode %v: file %v %v", c.mode, st, err)
		}
		_ = os.Remove(name)
	}
	if os.Geteuid() != 0 {
		t.Log("not root: the foreign-owner case needs chown")
		return
	}
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chown(dir, 65534, 65534); err != nil {
		t.Fatal(err)
	}
	if err := WriteTextfile(dir, nodeA, nil); err == nil {
		t.Error("a directory of another user accepted")
	}
}
