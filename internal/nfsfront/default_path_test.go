package nfsfront

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// Default-path proof (task 455). The NFS front end is off by default in two
// ways, and both are pinned here:
//
//  1. No existing binary or package can reach it: the daemon command, the
//     daemon CLI and every other existing command do not import nfsfront.
//     Only cmd/hfs-nfs1-dev does. Their code is therefore byte-identical
//     to main, and so are their goroutines, files and listeners.
//  2. A zero or disabled Config starts nothing: no goroutine, no open file,
//     no listener.

func settledGoroutines() int {
	n := runtime.NumGoroutine()
	for range 50 {
		time.Sleep(2 * time.Millisecond)
		m := runtime.NumGoroutine()
		if m == n {
			return n
		}
		n = m
	}
	return n
}

func openFiles(t *testing.T) []string {
	t.Helper()
	entries, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		t.Skip("no /proc/self/fd:", err)
	}
	var out []string
	for _, e := range entries {
		target, _ := os.Readlink(filepath.Join("/proc/self/fd", e.Name()))
		out = append(out, e.Name()+"="+target)
	}
	return out
}

func TestOffByDefaultStartsNothing(t *testing.T) {
	g0, f0 := settledGoroutines(), openFiles(t)
	for _, c := range []Config{{}, {Enabled: false, IOBytes: 65536, MaxConnections: 4}} {
		s, err := New(c)
		if err == nil || s != nil {
			t.Fatal("disabled configuration produced a server")
		}
	}
	if g1, f1 := settledGoroutines(), openFiles(t); g1 != g0 || strings.Join(f1, ",") != strings.Join(f0, ",") {
		t.Fatalf("goroutines %d -> %d, files %v -> %v", g0, g1, f0, f1)
	}
}

func TestNoExistingCommandImportsNFSFront(t *testing.T) {
	gobin, err := exec.LookPath("go")
	if err != nil {
		t.Skip("go tool not available:", err)
	}
	out, err := exec.Command(gobin, "list", "-f", `{{.ImportPath}} {{join .Deps " "}}`, "git.buetow.org/homelabfs/cmd/...", "git.buetow.org/homelabfs/internal/daemoncli").CombinedOutput()
	if err != nil {
		t.Fatal(err, string(out))
	}
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	if len(lines) < 8 {
		t.Fatal("unexpected package listing", string(out))
	}
	for _, line := range lines {
		pkg, deps, _ := strings.Cut(line, " ")
		reaches := strings.Contains(" "+deps+" ", " git.buetow.org/homelabfs/internal/nfsfront ")
		if want := pkg == "git.buetow.org/homelabfs/cmd/hfs-nfs1-dev"; reaches != want {
			t.Errorf("%s imports nfsfront: %v, want %v", pkg, reaches, want)
		}
	}
}
