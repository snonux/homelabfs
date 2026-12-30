package daemoncli

import (
	"errors"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

// deadSocket leaves at path what a killed daemon leaves.
func deadSocket(t *testing.T, path string) os.FileInfo {
	t.Helper()
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	l.SetUnlinkOnClose(false)
	if err := errors.Join(os.Chmod(path, 0o600), l.Close()); err != nil {
		t.Fatal(err)
	}
	st, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	return st
}

func staysSocket(t *testing.T, path string, st os.FileInfo) {
	t.Helper()
	if now, err := os.Lstat(path); err != nil || !os.SameFile(now, st) {
		t.Fatalf("the socket did not stay: %v", err)
	}
}

// A daemon of one volume starts over the socket that a killed one left. A copy of the volume with the same control directory has a
// volume lock of its own, so it is refused by the audit's, and the socket of the daemon that lives stays.
func TestLocalStartOverADeadSocket(t *testing.T) {
	c, _ := nfsFixture(t, loopbackNFS(t, "127.0.0.1"))
	deadSocket(t, socketPath(c))
	open := func(c Config) (*localService, *adminService, error) {
		t.Helper()
		local, err := openLocal(t.Context(), c)
		if err != nil {
			t.Fatal(err)
		}
		server, err := startAdmin(t.Context(), c, local, nil)
		return local, server, err
	}
	local, server, err := open(c)
	if err != nil {
		t.Fatal(err)
	}
	living, err := os.Lstat(socketPath(c))
	if err != nil {
		t.Fatal(err)
	}
	twin := c
	twin.VolumeDir += "-copy"
	if out, err := exec.CommandContext(t.Context(), "cp", "-a", c.VolumeDir, twin.VolumeDir).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	other, _, err := open(twin)
	if err == nil || !strings.Contains(err.Error(), "another process has the audit") {
		t.Fatalf("a copy beside a living daemon: %v", err)
	}
	staysSocket(t, socketPath(c), living)
	if err := errors.Join(other.close(), server.close(), local.close()); err != nil {
		t.Fatal(err)
	}
}

// replication-serve removes a dead socket only under the lock of its control directory: not while another daemon of the node holds
// that, also if it has just not begun to listen, and not without the key that makes the socket.
func TestServeStartOverADeadSocket(t *testing.T) {
	s := newServeCluster(t)
	c := s.configs[0]
	c.AllOriginAdmin = true
	writeAllOrigin(t, configName(c), c)
	loaded, err := loadConfig(t.Context(), configName(c))
	if err != nil {
		t.Fatal(err)
	}
	socket := filepath.Join(c.ControlDir, serveAdminSocket)
	dead := deadSocket(t, socket)

	off := loaded
	off.AllOriginAdmin = false
	if err := clearServeSocket(off); err != nil {
		t.Fatal(err)
	}
	staysSocket(t, socket, dead)

	inUse, journal, err := openServedJournal(t.Context(), filepath.Join(c.ControlDir, "normal-journal"))
	if err != nil {
		t.Fatal(err)
	}
	refused, err := startReplicationServe(t.Context(), loaded, slog.New(slog.DiscardHandler), defaultServeOptions)
	if refused != nil || !errors.Is(err, unix.EWOULDBLOCK) || !strings.Contains(err.Error(), "existing admin socket path preserved") {
		t.Fatalf("beside another daemon of the node: %v", err)
	}
	staysSocket(t, socket, dead)
	if err := errors.Join(journal.Close(), inUse.Close()); err != nil {
		t.Fatal(err)
	}

	_, stop := runSolo(t, s, 0, defaultServeOptions, func(c *Config) { c.AllOriginAdmin = true })
	conn, err := net.Dial("unix", socket) //nolint:noctx // a local socket
	if err != nil {
		t.Fatal(err)
	}
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	living, err := os.Lstat(socket)
	if err != nil {
		t.Fatal(err)
	}
	if err := clearServeSocket(loaded); !errors.Is(err, unix.EWOULDBLOCK) {
		t.Fatalf("beside a daemon that answers: %v", err)
	}
	staysSocket(t, socket, living)
	if err := stop(); err != nil {
		t.Fatal(err)
	}
}
