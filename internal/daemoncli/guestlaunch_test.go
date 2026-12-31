package daemoncli

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"git.buetow.org/homelabfs/internal/fencebroker/handin"
)

// A guest whose firmware says nothing keeps no launch file, also none that a person put there, and a place that is wrong is not touched.
func TestGuestLaunchLeavesNoOldFile(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "guest")
	out := filepath.Join(dir, "launch")
	if err := errors.Join(os.Mkdir(dir, 0o755), os.WriteFile(out, []byte("old"), 0o600)); err != nil { //nolint:gosec // as on a guest
		t.Fatal(err)
	}
	fine := func(string) error { return nil }
	disk := errors.New("on a disk")
	is := func(want bool, when string) {
		t.Helper()
		if raw, err := os.ReadFile(out); (err == nil && string(raw) == "old") != want { //nolint:gosec // of this test
			t.Errorf("%s: %q, %v", when, raw, err)
		}
	}
	empty := bytes.NewReader(make([]byte, 1<<20))
	if err := (guestLaunch{empty, func(string) error { return disk }}).write(out, &bytes.Buffer{}); !errors.Is(err, disk) {
		t.Error(err)
	}
	is(true, "on a disk")
	if err := os.Chmod(dir, 0o777); err != nil { //nolint:gosec // that is the case
		t.Fatal(err)
	}
	if err := (guestLaunch{empty, fine}).write(out, &bytes.Buffer{}); err == nil || errors.Is(err, handin.ErrNone) {
		t.Error("a directory for everybody:", err)
	}
	is(true, "a directory for everybody")
	if err := os.Chmod(dir, 0o755); err != nil { //nolint:gosec // as on a guest
		t.Fatal(err)
	}
	for range 2 {
		if err := (guestLaunch{empty, fine}).write(out, &bytes.Buffer{}); !errors.Is(err, handin.ErrNone) {
			t.Error(err)
		}
		is(false, "no launch")
	}
	if left, err := os.ReadDir(dir); err != nil || len(left) != 0 {
		t.Error(left, err)
	}
}
