package daemoncli

// Review of the removal of a dead socket (docs/reviews/REVIEW-dead-sockets.md). A test with Shows in its name passes while its finding is there.

import (
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

// Finding 1. The supervisor removed a dead socket of the daemon's user with any mode before. Now one of a daemon that died between its bind and its
// chmod stays, and nobody but a person brings the volume back.
func TestReviewSocketsShowsASupervisorThatRefuses(t *testing.T) {
	c, _ := nfsFixture(t, loopbackNFS(t, "127.0.0.1"))
	dead := deadSocket(t, socketPath(c))
	if err := os.Chmod(socketPath(c), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := removeStaleSocket(c); err == nil || !strings.Contains(err.Error(), "with mode 0600") {
		t.Fatalf("finding 1 is cured, turn this round: %v", err)
	}
	staysSocket(t, socketPath(c), dead)
}

// A daemon that has closed its listener and still waits for a request keeps its locks: a start beside it is refused, by a link to the control
// directory too, and leaves the socket.
func TestReviewSocketsBesideADaemonThatStops(t *testing.T) {
	c, _ := nfsFixture(t, loopbackNFS(t, "127.0.0.1"))
	local, err := openLocal(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	server, err := startAdmin(t.Context(), c, local, nil)
	if err != nil {
		t.Fatal(err)
	}
	// The listener is closed first and the name removed last. In between it looks dead.
	if err := os.Remove(socketPath(c)); err != nil {
		t.Fatal(err)
	}
	between := deadSocket(t, socketPath(c))
	if err := removeStaleSocket(c); !errors.Is(err, unix.EWOULDBLOCK) {
		t.Errorf("the supervisor: %v", err)
	}
	if other, err := openLocal(t.Context(), c); err == nil {
		t.Error("a second daemon has the volume", other.close())
	}
	staysSocket(t, socketPath(c), between)
	if err := server.close(); err == nil {
		t.Error("the end took a socket that is not its own")
	}
	if err := local.close(); err != nil {
		t.Fatal(err)
	}
	if err := removeStaleSocket(c); err != nil {
		t.Error(err)
	}
}

// Finding 2. A refused start over the journals of a daemon that lost its power ended behind them before: the socket refused it as the last thing. Now the
// socket refuses it before a journal is opened. A log of the socket that is not private still does it late.
func TestReviewSocketsTheRefusalThatComesLate(t *testing.T) {
	s := newServeCluster(t)
	c := s.configs[0]
	c.AllOriginAdmin = true
	writeAllOrigin(t, configName(c), c)
	loaded, err := loadConfig(t.Context(), configName(c))
	if err != nil {
		t.Fatal(err)
	}
	journal, socket := filepath.Join(c.ControlDir, "normal-journal"), filepath.Join(c.ControlDir, serveAdminSocket)
	start := func() error {
		t.Helper()
		serve, err := startReplicationServe(t.Context(), loaded, slog.New(slog.DiscardHandler), defaultServeOptions)
		if serve != nil || err == nil {
			t.Fatal("it started")
		}
		return err
	}
	deadSocket(t, socket)
	if err := start(); !strings.Contains(err.Error(), "existing admin socket path preserved") || present(journal) {
		t.Errorf("the socket refuses late: %v", err)
	}
	if err := errors.Join(os.Remove(socket), os.WriteFile(filepath.Join(c.ControlDir, serveAdminAudit), nil, 0o644)); err != nil { //nolint:gosec // that is what is wrong with it
		t.Fatal(err)
	}
	if err := start(); !strings.Contains(err.Error(), "audit must be") || !present(journal) {
		t.Errorf("the log refuses early: %v", err)
	}
}
