package admin

// Review of the removal of a dead socket (docs/reviews/REVIEW-dead-sockets.md). A test with Shows in its name passes while its finding is there.

import (
	"errors"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// Many starts at once over one directory and one entrance, as of daemons that are killed or stop at any moment. Whoever has the lock never finds
// a socket that it may not remove, serves alone, and keeps both of its sockets until it ends.
func TestReviewSocketsOneDaemonAtATime(t *testing.T) {
	c := testConfig(t)
	dir := entranceDirFor(t)
	c.Recovery = &RecoveryEntrance{Dir: dir, Policy: entrancePolicy()}
	audit := filepath.Join(filepath.Dir(c.SocketPath), "audit")
	var living, served, killed atomic.Int32
	life := func() {
		time.Sleep(time.Duration(rand.IntN(500)) * time.Microsecond)
		a, err := OpenAudit(t.Context(), audit)
		if err != nil {
			t.Error(err)
			return
		}
		defer func() { _ = a.Close() }()
		if a.Alone() != nil {
			return
		}
		if err := RemoveStaleSocket(c.SocketPath); err != nil {
			t.Error("under the lock:", err)
			return
		}
		s, err := Listen(t.Context(), c)
		if err != nil {
			t.Error("under the lock:", err)
			return
		}
		if living.Add(1) != 1 {
			t.Error("two at once")
		}
		time.Sleep(time.Duration(rand.IntN(3)) * time.Millisecond)
		for path, mine := range map[string]os.FileInfo{c.SocketPath: s.socket, filepath.Join(dir, RecoverySocket): s.entrance.socket} {
			if now, err := os.Lstat(path); err != nil || !os.SameFile(now, mine) {
				t.Errorf("%s of a living daemon is gone: %v", path, err)
			}
		}
		served.Add(1)
		living.Add(-1)
		if rand.IntN(2) == 0 {
			if err := s.Close(); err != nil {
				t.Error(err)
			}
			return
		}
		killed.Add(1) // the kernel closes the sockets and lets go of the locks, and the names stay
		_ = errors.Join(s.listener.Close(), s.entrance.listener.Close(), s.entrance.lock.Close())
		<-s.done
		<-s.entrance.done
	}
	var all sync.WaitGroup
	for range 8 {
		all.Go(func() {
			for served.Load() < 100 && !t.Failed() {
				life()
			}
		})
	}
	all.Wait()
	t.Logf("%d served, %d of them killed", served.Load(), killed.Load())
}

// Another daemon with another control directory and the same directory of the entrance: it takes neither the living socket nor leaves one of its own.
func TestReviewSocketsTwoDaemonsWithOneEntrance(t *testing.T) {
	one, two := testConfig(t), testConfig(t)
	dir := entranceDirFor(t)
	one.Recovery = &RecoveryEntrance{Dir: dir, Policy: entrancePolicy()}
	two.Recovery = one.Recovery
	s := testServer(t, one)
	if other, err := Listen(t.Context(), two); !errors.Is(err, unix.EWOULDBLOCK) {
		if err == nil {
			_ = other.Close()
		}
		t.Fatal(err)
	}
	if now, err := os.Lstat(filepath.Join(dir, RecoverySocket)); err != nil || !os.SameFile(now, s.entrance.socket) {
		t.Fatal("the living one is gone:", err)
	}
	if _, err := os.Lstat(two.SocketPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("the refused daemon left its own socket:", err)
	}
}

// The lock file is a link or something else that nobody of ours made.
func TestReviewSocketsAStrangeLockFile(t *testing.T) {
	for name, put := range map[string]func(path string) error{
		"a link":      func(p string) error { return os.Symlink(p+"x", p) },
		"a directory": func(p string) error { return os.Mkdir(p, 0o600) },
		"a fifo":      func(p string) error { return unix.Mkfifo(p, 0o600) },
	} {
		dir := entranceDirFor(t)
		must(t, put(filepath.Join(dir, recoveryLock)))
		deadSocket(t, filepath.Join(dir, RecoverySocket), 0o660)
		if e, err := openEntrance(RecoveryEntrance{Dir: dir, Policy: entrancePolicy()}); err == nil {
			_ = errors.Join(e.listener.Close(), e.remove())
			t.Errorf("%s: it is taken for the lock", name)
		}
		if _, err := os.Lstat(filepath.Join(dir, RecoverySocket)); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// Finding 1. Listen binds first and sets the mode after it, and between the two the socket has the mode that the umask leaves. A daemon that dies there, or whose
// chmod the power cut took away, leaves a dead socket that no start removes.
func TestReviewSocketsShowsADeathBeforeTheMode(t *testing.T) {
	for _, mode := range []os.FileMode{0o755, 0o700} { // umask 022 and 077
		c := testConfig(t)
		deadSocket(t, c.SocketPath, mode)
		if err := RemoveStaleSocket(c.SocketPath); err == nil || !strings.Contains(err.Error(), "with mode 0600") {
			t.Fatalf("finding 1 is cured, turn this round: %v", err)
		}
	}
}
