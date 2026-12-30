package admin

import (
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

// deadSocket leaves at path what a killed daemon leaves: a socket on which nobody listens.
func deadSocket(t *testing.T, path string, mode os.FileMode) {
	t.Helper()
	livingSocket(t, path, mode)()
}

func livingSocket(t *testing.T, path string, mode os.FileMode) (end func()) {
	t.Helper()
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	must(t, err)
	l.SetUnlinkOnClose(false)
	must(t, os.Chmod(path, mode))
	return func() { must(t, l.Close()) }
}

// A dead socket of ours goes, and the next Listen has its place. Everything else at its path stays as it is.
func TestRemoveStaleSocketOnlyOurDeadOne(t *testing.T) {
	c := testConfig(t)
	must(t, RemoveStaleSocket(c.SocketPath)) // nothing there
	deadSocket(t, c.SocketPath, 0o600)
	if s, err := Listen(t.Context(), c); err == nil {
		_ = s.Close()
		t.Fatal("Listen removed a socket by itself: it has no lock to know whose it is")
	}
	must(t, RemoveStaleSocket(c.SocketPath))
	testServer(t, c)

	for name, test := range map[string]struct {
		put func(t *testing.T, path string)
		why string
	}{
		"a file": {func(t *testing.T, p string) { must(t, os.WriteFile(p, []byte("mine"), 0o600)) }, "not a socket"},
		"a link to a dead socket": {func(t *testing.T, p string) {
			deadSocket(t, p+"x", 0o600)
			must(t, os.Symlink(p+"x", p))
		}, "not a socket"},
		"a fifo": {func(t *testing.T, p string) { must(t, unix.Mkfifo(p, 0o600)) }, "not a socket"},
		"somebody listens, and no mode is set yet": {func(t *testing.T, p string) { t.Cleanup(livingSocket(t, p, 0o755)) }, "answers there"},
		"a shared directory":                       {func(t *testing.T, p string) { deadSocket(t, p, 0o600); must(t, os.Chmod(filepath.Dir(p), 0o755)) }, "preserved"},
		"somebody listens":                         {func(t *testing.T, p string) { t.Cleanup(livingSocket(t, p, 0o600)) }, "answers there"},
		"a socket of datagrams":                    {datagrams, "preserved"},
	} {
		t.Run(name, func(t *testing.T) {
			path := testConfig(t).SocketPath
			test.put(t, path)
			before, err := os.Lstat(path)
			must(t, err)
			if err := RemoveStaleSocket(path); err == nil || !strings.Contains(err.Error(), test.why) {
				t.Fatalf("%v, want %q", err, test.why)
			}
			if after, err := os.Lstat(path); err != nil || !os.SameFile(before, after) {
				t.Fatalf("it did not stay: %v", err)
			}
		})
	}
}

// datagrams is a living socket that refuses a stream with another error than a dead one.
func datagrams(t *testing.T, path string) {
	l, err := net.ListenUnixgram("unixgram", &net.UnixAddr{Name: path, Net: "unixgram"})
	must(t, err)
	t.Cleanup(func() { _ = l.Close() })
	must(t, os.Chmod(path, 0o600))
}

// The audit of the socket's directory is locked by one process at a time.
func TestAuditAlone(t *testing.T) {
	name := filepath.Join(filepath.Dir(testConfig(t).SocketPath), "audit")
	one, err := OpenAudit(t.Context(), name)
	must(t, err)
	two, err := OpenAudit(t.Context(), name)
	must(t, err)
	must(t, one.Alone())
	if err := two.Alone(); err == nil {
		t.Fatal("two have it")
	}
	must(t, one.Close())
	must(t, two.Alone())
	must(t, two.Close())
}

// The recovery entrance finds a dead socket of its own and takes its place. While another daemon has the entrance nothing there
// is touched, although nobody may listen at that moment.
func TestEntranceOverADeadSocket(t *testing.T) {
	c := testConfig(t)
	dir := entranceDirFor(t)
	path := filepath.Join(dir, RecoverySocket)
	c.Recovery = &RecoveryEntrance{Dir: dir, Policy: entrancePolicy()}
	starts := func(want string) {
		t.Helper()
		before, _ := os.Lstat(path)
		s, err := Listen(t.Context(), c)
		if want == "" {
			must(t, err)
			must(t, s.Close())
			return
		}
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("%v, want %q", err, want)
		}
		if after, err := os.Lstat(path); err != nil || !os.SameFile(before, after) {
			t.Fatalf("the socket did not stay: %v", err)
		}
	}
	deadSocket(t, path, 0o660)
	starts("")

	deadSocket(t, path, 0o660)
	lock, err := lockEntrance(dir)
	must(t, err)
	starts(recoveryLock)
	must(t, lock.Close())
	must(t, os.Chmod(path, 0o600)) // killed before it had set the mode
	starts("with mode 0660")
	must(t, os.Chmod(path, 0o660))
	must(t, os.Chmod(filepath.Join(dir, recoveryLock), 0o640))
	starts("not a file of the daemon uid")
	must(t, os.Chmod(filepath.Join(dir, recoveryLock), 0o600))
	starts("")
}
