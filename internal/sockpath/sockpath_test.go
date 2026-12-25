package sockpath

import (
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

// shortDir is a directory with a short name: t.TempDir holds the test's name.
func shortDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "sp")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(dir); err != nil {
			t.Error(err)
		}
	})
	return dir
}

// padded is a path in dir of exactly n bytes.
func padded(t *testing.T, dir string, n int) string {
	t.Helper()
	fill := n - len(dir) - 1
	if fill < 1 || fill > 200 {
		t.Fatalf("%s leaves %d bytes for a name", dir, fill)
	}
	return dir + "/" + strings.Repeat("s", fill)
}

// binds says whether the kernel takes path, and fails for any refusal but the
// one for its length.
func binds(t *testing.T, path string) bool {
	t.Helper()
	l, err := net.Listen("unix", path)
	if err == nil {
		if err := l.Close(); err != nil {
			t.Fatal(err)
		}
		return true
	}
	if !errors.Is(err, syscall.EINVAL) {
		t.Fatalf("bind %q: %v, want success or EINVAL", path, err)
	}
	return false
}

// agree fails unless Check and a real bind say the same about path.
func agree(t *testing.T, path string, want bool) {
	t.Helper()
	err := Check("key", path)
	if got := binds(t, path); got != want || (err == nil) != want {
		t.Fatalf("%d bytes: bind took it: %v, Check: %v, want taken: %v", len(path), got, err, want)
	}
}

// Max is the last length that this system's bind takes, and Check draws the
// line at the same byte, so it refuses no path that works and admits none that
// does not.
func TestCheckDrawsTheKernelsLine(t *testing.T) {
	dir := shortDir(t)
	agree(t, padded(t, dir, Max-1), true)
	agree(t, padded(t, dir, Max), true)
	agree(t, padded(t, dir, Max+1), false)
	agree(t, padded(t, dir, Max+40), false)
}

// The refusal names the key, the length and the limit.
func TestCheckSaysKeyLengthAndLimit(t *testing.T) {
	path := "/" + strings.Repeat("p", Max+4)
	err := Check("control_dir", path)
	if err == nil {
		t.Fatal("accepted")
	}
	for _, part := range []string{"control_dir", path, "too long", fmt.Sprintf(" %d bytes", Max+5), fmt.Sprintf("limit on this system is %d", Max)} {
		if !strings.Contains(err.Error(), part) {
			t.Errorf("%q lacks %q", err, part)
		}
	}
	if Check("control_dir", "") != nil || Check("control_dir", path[:Max]) != nil {
		t.Fatal("a path that fits is refused")
	}
}

// A relative path counts as it is written: a socket deep in a long directory
// binds by its short relative name and not by its absolute one.
func TestRelativePathCountsAsWritten(t *testing.T) {
	deep := filepath.Join(shortDir(t), strings.Repeat("d", Max))
	if err := os.Mkdir(deep, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Chdir(deep)
	agree(t, "r.sock", true)
	agree(t, "./"+strings.Repeat("r", Max-2), true)
	agree(t, "./"+strings.Repeat("r", Max-1), false)
	agree(t, filepath.Join(deep, "a.sock"), false)
}

// A symbolic link counts with its own name, not with its target's: a short
// link to a long directory works, a long link to a short directory does not.
func TestSymlinkCountsWithItsOwnName(t *testing.T) {
	dir := shortDir(t)
	long := filepath.Join(dir, strings.Repeat("t", Max))
	short := filepath.Join(dir, "t")
	for _, d := range []string{long, short} {
		if err := os.Mkdir(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	toLong, toShort := filepath.Join(dir, "l"), filepath.Join(dir, strings.Repeat("L", Max))
	if err := errors.Join(os.Symlink(long, toLong), os.Symlink(short, toShort)); err != nil {
		t.Fatal(err)
	}
	agree(t, filepath.Join(toLong, "a.sock"), true)
	agree(t, filepath.Join(toShort, "a.sock"), false)
}
