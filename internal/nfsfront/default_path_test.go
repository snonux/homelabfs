package nfsfront

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// Default-path proof (task 455). The NFS front end is off by default in two
// ways, and both are pinned here:
//
//  1. Only two packages import it: cmd/hfs-nfs1-dev and, since task 855
//     (NFS5), internal/daemoncli, whose nfs-serve command is the only
//     caller; daemoncli's default path is pinned by its own
//     TestNFSKeysAbsentChangeNothing. Every other command reaches nfsfront
//     only by importing daemoncli.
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

// ownProcess reports whether this process runs t alone, and else runs t in one that does:
// goroutines and open files are counted for the whole process, and those that an earlier
// test left behind end while t counts.
func ownProcess(t *testing.T) bool {
	t.Helper()
	const alone = "HFS_TEST_ALONE"
	if os.Getenv(alone) == t.Name() {
		return true
	}
	c := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^"+t.Name()+"$", "-test.v", "-test.count=1")
	c.Env = append(os.Environ(), alone+"="+t.Name())
	out, err := c.CombinedOutput()
	t.Logf("%s", out)
	switch said := string(out); {
	case err == nil && strings.Contains(said, "--- SKIP: "+t.Name()):
		t.Skip("in a process of its own")
	case err != nil || !strings.Contains(said, "--- PASS: "+t.Name()):
		t.Errorf("in a process of its own: %v", err)
	}
	return false
}

// stubFS is a filesystem that must never be called.
type stubFS struct{ t *testing.T }

func (f stubFS) Dispatch(context.Context, *fsapi.Request, fsapi.Command) error {
	f.t.Error("disabled front end dispatched a command")
	return fsapi.Unavailable
}

func TestOffByDefaultStartsNothing(t *testing.T) {
	if !ownProcess(t) {
		return
	}
	volume := fsapi.UUID{1, 2, 3, 4, 5, 6, 0x40, 8, 0x80, 10, 11, 12, 13, 14, 15, 16}
	valid := Config{Enabled: true, Service: stubFS{t}, Volume: volume, Root: fsapi.ObjectID{Home: volume, Allocation: fsapi.UUID{9, 6: 0x40, 8: 0x80}}, IOBytes: 65536, Clients: []netip.Addr{netip.MustParseAddr("127.0.0.1")}}
	// The control: the same configuration is accepted when enabled, so
	// Enabled is the only reason the disabled one is refused.
	if s, err := New(valid); err != nil || s == nil {
		t.Fatal("valid enabled configuration refused:", err)
	}
	disabled := valid
	disabled.Enabled = false
	g0, f0 := settledGoroutines(), openFiles(t)
	for _, c := range []Config{{}, {Enabled: false, IOBytes: 65536, MaxConnections: 4}, disabled} {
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
	out, err := exec.Command(gobin, "list", "-f", `{{.ImportPath}} {{join .Imports ","}} {{join .Deps " "}}`, "git.buetow.org/homelabfs/cmd/...", "git.buetow.org/homelabfs/internal/daemoncli").CombinedOutput()
	if err != nil {
		t.Fatal(err, string(out))
	}
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	if len(lines) < 8 {
		t.Fatal("unexpected package listing", string(out))
	}
	const front, cli = "git.buetow.org/homelabfs/internal/nfsfront", "git.buetow.org/homelabfs/internal/daemoncli"
	for _, line := range lines {
		pkg, rest, _ := strings.Cut(line, " ")
		imports, deps, _ := strings.Cut(rest, " ")
		direct := slices.Contains(strings.Split(imports, ","), front)
		if want := pkg == "git.buetow.org/homelabfs/cmd/hfs-nfs1-dev" || pkg == cli; direct != want {
			t.Errorf("%s imports nfsfront: %v, want %v", pkg, direct, want)
		}
		reaches := strings.Contains(" "+deps+" ", " "+front+" ")
		viaCLI := pkg == cli || strings.Contains(" "+deps+" ", " "+cli+" ")
		if want := pkg == "git.buetow.org/homelabfs/cmd/hfs-nfs1-dev" || viaCLI; reaches != want {
			t.Errorf("%s reaches nfsfront: %v, want %v", pkg, reaches, want)
		}
	}
}

// TestServeAfterCloseReturnsNil pins the Close/Serve race: a listener handed
// to Serve after Close is closed and Serve returns nil, as documented.
func TestServeAfterCloseReturnsNil(t *testing.T) {
	volume := fsapi.UUID{1, 6: 0x40, 8: 0x80}
	root := fsapi.ObjectID{Home: volume, Allocation: fsapi.UUID{2, 6: 0x40, 8: 0x80}}
	s, err := New(Config{Enabled: true, Service: stubFS{t}, Volume: volume, Root: root, IOBytes: 65536, Clients: []netip.Addr{netip.MustParseAddr("127.0.0.1")}})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Serve(l); err != nil {
		t.Fatal("Serve after Close:", err)
	}
	// A deadline turns a listener left open into a failure, not a hang.
	_ = l.(*net.TCPListener).SetDeadline(time.Now().Add(2 * time.Second))
	if _, err := l.Accept(); !errors.Is(err, net.ErrClosed) {
		t.Fatal("listener left open:", err)
	}
}
