package admin

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// A daemon that is not root, as a process of its own.
const (
	o15Daemon    = 40020
	o15DaemonEnv = "HFS_TEST_O15_DAEMON"
)

func o15NonrootPolicy() Policy {
	return Policy{Schema: PolicySchema, DaemonUID: o15Daemon, Realm: entrancePolicy().Realm, Read: []uint32{0, recoveryUID, o15Daemon}, Control: []uint32{o15Daemon}, Recovery: []uint32{recoveryUID}}
}

// TestReviewO15DaemonHelper is that daemon: it serves until its input ends.
func TestReviewO15DaemonHelper(t *testing.T) {
	top := os.Getenv(o15DaemonEnv)
	if top == "" {
		t.Skip("only as a helper")
	}
	p := o15NonrootPolicy()
	c := Config{SocketPath: filepath.Join(top, "own", "admin.sock"), NodeID: "node", VolumeID: "volume", Generation: "generation", Authorize: p.Authorize(),
		Status: func(context.Context) (Status, error) { return Status{NodeID: "node"}, nil }, Audit: func(context.Context, Event) error { return nil }}
	if _, err := os.Lstat(filepath.Join(top, "e")); err == nil {
		c.Recovery = &RecoveryEntrance{Dir: filepath.Join(top, "e"), Policy: p}
	}
	s, err := Listen(context.Background(), c)
	fmt.Printf("STARTED %v\n", err)
	if err != nil {
		return
	}
	_, _ = os.Stdin.Read(make([]byte, 1))
	fmt.Printf("ENDED %v\n", s.Close())
}

// o15StartDaemon starts it with the groups given and an entrance if wanted; the answer is what
// its start said.
func o15StartDaemon(t *testing.T, entrance bool, groups ...uint32) (top, said string) {
	t.Helper()
	dir := entranceDirFor(t)
	top = filepath.Dir(dir)
	must(t, errors.Join(os.Mkdir(filepath.Join(top, "own"), 0o700), os.Chown(filepath.Join(top, "own"), o15Daemon, o15Daemon)))
	if entrance {
		must(t, os.Chown(dir, o15Daemon, entranceGID))
	} else {
		must(t, os.Remove(dir))
	}
	self, err := os.ReadFile("/proc/self/exe")
	must(t, err)
	exe := filepath.Join(top, "daemon")
	must(t, errors.Join(os.WriteFile(exe, self, 0o755), os.Chmod(exe, 0o755))) // whatever the umask
	cmd := exec.Command(exe, "-test.run=^TestReviewO15DaemonHelper$", "-test.v")
	cmd.Dir, cmd.Env = "/", []string{o15DaemonEnv + "=" + top}
	cmd.SysProcAttr = &syscall.SysProcAttr{Credential: &syscall.Credential{Uid: o15Daemon, Gid: o15Daemon, Groups: groups}}
	in, err := cmd.StdinPipe()
	must(t, err)
	out, err := cmd.StdoutPipe()
	must(t, err)
	must(t, cmd.Start())
	t.Cleanup(func() { _ = in.Close(); _ = cmd.Wait() })
	var text string
	b := make([]byte, 4096)
	for !strings.Contains(text, "STARTED") || !strings.HasSuffix(text, "\n") {
		n, err := out.Read(b)
		if text += string(b[:n]); err != nil {
			t.Fatalf("%q %v", text, err)
		}
	}
	_, said, _ = strings.Cut(text, "STARTED ")
	return top, strings.TrimSpace(strings.SplitN(said, "\n", 2)[0])
}

// A daemon that is not root serves its administrator, whose client checks for its user; without
// the group it does not start, and leaves neither socket.
func TestReviewO15NonrootDaemon(t *testing.T) {
	needsRoot(t)
	top, said := o15StartDaemon(t, true, entranceGID)
	if said != "<nil>" {
		t.Fatalf("a member of the group: %s", said)
	}
	path := filepath.Join(top, "e", RecoverySocket)
	o15As(t, recoveryUID, entranceGID, func() {
		if r, err := CallRecovery(t.Context(), path, o15Daemon, []byte(`{"version":1,"operation":"status"}`)); err != nil || !strings.Contains(string(r), `"node_id":"node"`) {
			t.Errorf("%s %v", r, err)
		}
		if _, err := CallRecovery(t.Context(), path, 0, []byte(`{"version":1,"operation":"status"}`)); err == nil {
			t.Error("the daemon passed as root")
		}
		if _, err := net.Dial("unix", filepath.Join(top, "own", "admin.sock")); !errors.Is(err, unix.EACCES) {
			t.Errorf("the daemon's own socket: %v", err)
		}
	})
	top, said = o15StartDaemon(t, true)
	if !strings.Contains(said, "the group of") {
		t.Fatalf("not in the group: %s", said)
	}
	for d, stays := range map[string]int{"own": 0, "e": 1} { // the lock file of the entrance stays, always
		if left, err := os.ReadDir(filepath.Join(top, d)); err != nil || len(left) != stays || stays == 1 && left[0].Name() != recoveryLock {
			t.Errorf("%s: %v %v", d, left, err)
		}
	}
}

// Sixteen idle connections of one listed reader, made again when they end: how long the
// administrator is locked out.
func TestReviewO15ReaderHoldsThePlaces(t *testing.T) {
	needsRoot(t)
	c, path, _ := withEntrance(t, testConfig(t))
	o15As(t, readerUID, entranceGID, func() {
		for range maxConnections {
			x, err := net.Dial("unix", path)
			if err != nil {
				t.Error(err)
				return
			}
			defer func() { _ = x.Close() }()
		}
		time.Sleep(50 * time.Millisecond)
		began := time.Now()
		o15As(t, recoveryUID, entranceGID, func() {
			var err error
			for time.Since(began) < ioTimeout+3*time.Second {
				if _, err = CallRecovery(t.Context(), path, 0, []byte(`{"version":1,"operation":"status"}`)); err == nil {
					break
				}
				time.Sleep(20 * time.Millisecond)
			}
			t.Logf("in after %v, last %v", time.Since(began), err)
			if err != nil {
				t.Error(err)
			}
		})
	})
	if r, err := call(t, c, Request{Operation: "status"}); err != nil || r.Status == nil {
		t.Errorf("%+v %v", r, err)
	}
}
