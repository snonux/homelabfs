package admin

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// Attacks of the independent review of o15 on the entrance. Clients are threads of other users.

// o15As runs f on a thread of another user, which ends with it.
func o15As(t *testing.T, uid, gid int, f func()) {
	t.Helper()
	done := make(chan error)
	go func() {
		runtime.LockOSThread() // never unlocked
		for _, c := range [][4]uintptr{{unix.SYS_SETGROUPS}, {unix.SYS_SETRESGID, uintptr(gid), uintptr(gid), uintptr(gid)}, {unix.SYS_SETRESUID, uintptr(uid), uintptr(uid), uintptr(uid)}} {
			if _, _, e := unix.RawSyscall(c[0], c[1], c[2], c[3]); e != 0 {
				done <- e
				return
			}
		}
		f()
		done <- nil
	}()
	if err := <-done; err != nil {
		t.Error(err)
	}
}

// o15Raw sends bytes as they are and returns everything that comes back.
func o15Raw(path string, chunks ...string) (string, error) {
	c, err := net.Dial("unix", path)
	if err != nil {
		return "", err
	}
	defer func() { _ = c.Close() }()
	_ = c.SetDeadline(time.Now().Add(15 * time.Second))
	for i, b := range chunks {
		if i > 0 {
			time.Sleep(30 * time.Millisecond)
		}
		if _, err := c.Write([]byte(b)); err != nil {
			break
		}
	}
	s, err := bufio.NewReader(c).ReadString('\n')
	return s, err
}

type o15Effects struct {
	mu   sync.Mutex
	seen []string
}

func (e *o15Effects) add(s string) { e.mu.Lock(); e.seen = append(e.seen, s); e.mu.Unlock() }
func (e *o15Effects) take() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	s := e.seen
	e.seen = nil
	return s
}

type o15Snapshot struct{ e *o15Effects }

func (s o15Snapshot) BarrierRequest(context.Context, []byte, []byte) (SnapshotBarrierStatus, error) {
	s.e.add("barrier-request")
	return SnapshotBarrierStatus{}, nil
}
func (s o15Snapshot) BarrierStatus(context.Context, string) (SnapshotBarrierStatus, error) {
	return SnapshotBarrierStatus{}, nil
}
func (s o15Snapshot) BarrierHoldAck(context.Context, []byte) (SnapshotBarrierStatus, error) {
	s.e.add("hold-ack")
	return SnapshotBarrierStatus{}, nil
}
func (s o15Snapshot) BarrierRelease(context.Context, string, bool) (SnapshotBarrierStatus, error) {
	s.e.add("barrier-release")
	return SnapshotBarrierStatus{}, nil
}

type o15Releaser struct{ e *o15Effects }

func (r o15Releaser) BackupRelease(context.Context, BackupReleaseInput) (BackupReleaseResult, error) {
	r.e.add("backup-release")
	return BackupReleaseResult{}, nil
}

// Every hook of the server is set. No user of the entrance reaches a Control effect, whatever
// operation they name, and a reader reaches no Recovery effect either.
func TestReviewO15NoHandlerForgetsTheLevel(t *testing.T) {
	needsRoot(t)
	e := &o15Effects{}
	c := testConfig(t)
	c.EnableTestHooks, c.ToggleFault = true, func(context.Context, string, bool) error { e.add("fault"); return nil }
	c.Snapshot = o15Snapshot{e}
	c.BackupRelease = &BackupReleaseHook{Policy: entrancePolicy(), Service: o15Releaser{e}}
	run := func(name string, cfg Config, frames map[string]string) {
		_, path, _ := withEntrance(t, cfg)
		for _, uid := range []int{readerUID, recoveryUID} {
			for op, frame := range frames {
				o15As(t, uid, entranceGID, func() {
					if s, err := o15Raw(path, frame+"\n"); err != nil || !strings.Contains(s, `"error"`) {
						t.Errorf("%s: uid %d %s: %q %v", name, uid, op, s, err)
					}
				})
				if seen := e.take(); len(seen) != 0 {
					t.Errorf("%s: uid %d reached %v by %s", name, uid, seen, op)
				}
			}
		}
	}
	target := `"expected_node":"node","expected_volume":"volume","expected_generation":"generation"`
	set := "0b1e2d3c-4f5a-4b6c-8d7e-9f0a1b2c3d4e"
	run("snapshots", c, map[string]string{
		"fault":           `{"version":1,"operation":"test-fault","fault":"x","enabled":true}`,
		"fault target":    `{"version":1,"operation":"test-fault","fault":"x","enabled":true,` + target + `}`,
		"release":         `{"version":1,"operation":"snapshot-barrier-release","set":"` + set + `","abort":true}`,
		"request":         `{"version":1,"operation":"snapshot-barrier-request","request":"e30=","allowlist":"e30="}`,
		"ack":             `{"version":1,"operation":"snapshot-hold-ack","ack":"e30="}`,
		"backup garbage":  `{"version":1,"operation":"backup-release","request":"e30="}`,
		"two operations":  `{"version":1,"operation":"status","operation":"test-fault","fault":"x","enabled":true}`,
		"another case":    `{"version":1,"Operation":"test-fault","fault":"x","enabled":true}`,
		"unicode escape":  `{"version":1,"operation":"test\u002dfault","fault":"x","enabled":true}`,
		"claimed peer":    `{"version":1,"operation":"status","peer":{"uid":0}}`,
		"provision claim": `{"version":1,"operation":"csi-claim-provision"}`,
	})
	d := testConfig(t)
	d.ProvisionClaim = func(context.Context) (CSIClaim, error) { e.add("claim"); return CSIClaim{}, nil }
	d.EndRefused = func(context.Context, uint64, bool) error { e.add("refused-end"); return nil }
	run("claims", d, map[string]string{
		"claim": `{"version":1,"operation":"csi-claim-provision","confirm":"` + CSIClaimConfirmation("volume") + `",` + target + `}`,
		"end":   `{"version":1,"operation":"csi-refused-end","stage":3,"confirm":"` + CSIRefusedConfirmation("volume", 3, true) + `",` + target + `}`,
	})
}

// Slow, split, oversize and empty frames of a listed reader end within their time, and leave
// no place taken.
func TestReviewO15BadFramesLeaveNothing(t *testing.T) {
	needsRoot(t)
	c, path, _ := withEntrance(t, testConfig(t))
	o15As(t, readerUID, entranceGID, func() {
		status := `{"version":1,"operation":"status"}`
		if s, err := o15Raw(path, status[:5], status[5:20], status[20:], "\n"); err != nil || !strings.Contains(s, `"node_id":"node"`) {
			t.Errorf("split: %q %v", s, err)
		}
		if s, err := o15Raw(path, status+"\n"+`{"version":1,"operation":"test-fault"}`+"\n"); err != nil || !strings.Contains(s, `"node_id":"node"`) {
			t.Errorf("two: %q %v", s, err)
		}
		for name, f := range map[string]string{"oversize": strings.Repeat("x", maxFrame+1), "not UTF-8": "\xff\xfe\n", "empty": "\n", "no end": "{"} {
			began := time.Now()
			if s, err := o15Raw(path, f); err == nil && !strings.Contains(s, "invalid request") || time.Since(began) > ioTimeout+3*time.Second {
				t.Errorf("%s: %q %v after %v", name, s, err, time.Since(began))
			}
		}
		for range maxConnections * 2 { // gone before an answer
			if x, err := net.Dial("unix", path); err == nil {
				_, _ = x.Write([]byte(status))
				_ = x.Close()
			}
		}
		time.Sleep(50 * time.Millisecond)
		if _, err := CallRecovery(t.Context(), path, 0, []byte(status)); err != nil {
			t.Errorf("after them: %v", err)
		}
	})
	if r, err := call(t, c, Request{Operation: "status"}); err != nil || r.Status == nil {
		t.Errorf("%+v %v", r, err)
	}
}

// The end waits for a request that runs, which gets its answer; idle and refused users hold it
// up no longer than their time; the sockets are gone.
func TestReviewO15EndWhileARequestRuns(t *testing.T) {
	needsRoot(t)
	c := testConfig(t)
	in, out := make(chan struct{}), make(chan struct{})
	var once sync.Once
	c.Loss = func(context.Context, Peer, LossRequest) (LossReply, error) {
		once.Do(func() { close(in) })
		<-out
		return LossReply{Hold: "done"}, nil
	}
	dir := entranceDirFor(t)
	must(t, os.Chown(dir, -1, entranceGID))
	p := entrancePolicy()
	c.Authorize, c.Recovery = p.Authorize(), &RecoveryEntrance{Dir: dir, Policy: p, Refused: func(uint32) {}}
	s, err := Listen(t.Context(), c)
	must(t, err)
	path := filepath.Join(dir, RecoverySocket)
	frame, err := EncodeLossRequest(LossRequest{Version: 1, Operation: OpAcceptLoss, Plan: []byte("{}"), Approval: []byte("{}")})
	must(t, err)
	answered := make(chan string, 1)
	go o15As(t, recoveryUID, entranceGID, func() {
		r, err := CallRecovery(context.Background(), path, 0, frame)
		answered <- fmt.Sprintf("%s %v", r, err)
	})
	<-in
	var flood sync.WaitGroup
	stop := make(chan struct{})
	for range 3 {
		flood.Go(func() {
			o15As(t, strangerUID, entranceGID, func() {
				for {
					select {
					case <-stop:
						return
					default:
						_, _ = o15Raw(path, "{}\n")
					}
				}
			})
		})
	}
	closed := make(chan error, 1)
	began := time.Now()
	go func() { closed <- s.Close() }()
	select {
	case err := <-closed:
		t.Fatalf("the end did not wait: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
	close(out)
	if err := <-closed; err != nil || time.Since(began) > ioTimeout+2*time.Second {
		t.Errorf("%v after %v", err, time.Since(began))
	}
	if a := <-answered; !strings.Contains(a, `"hold":"done"`) {
		t.Errorf("answer: %s", a)
	}
	close(stop)
	flood.Wait()
	if left, err := os.ReadDir(dir); err != nil || len(left) != 1 || left[0].Name() != recoveryLock {
		t.Errorf("%v %v", left, err)
	}
}

// The client does not talk to a server of another user behind a socket that looks right, to a
// link in the socket's place, or through a linked or replaced directory.
func TestReviewO15ClientIsNotFooled(t *testing.T) {
	needsRoot(t)
	dir := entranceDirFor(t)
	must(t, os.Chown(dir, strangerUID, entranceGID))
	path := filepath.Join(dir, RecoverySocket)
	got := make(chan string, 8)
	o15As(t, strangerUID, entranceGID, func() {
		l, err := net.Listen("unix", path)
		if err != nil {
			t.Error(err)
			return
		}
		t.Cleanup(func() { _ = l.Close() })
		go func() {
			for {
				x, err := l.Accept()
				if err != nil {
					return
				}
				_ = x.SetDeadline(time.Now().Add(time.Second))
				b := make([]byte, 64)
				n, _ := x.Read(b)
				got <- string(b[:n])
				_ = x.Close()
			}
		}()
	})
	must(t, errors.Join(os.Chown(dir, 0, entranceGID), os.Lchown(path, 0, entranceGID), os.Chmod(path, 0o660)))
	ask := func(p string) (err error) {
		o15As(t, recoveryUID, entranceGID, func() { _, err = CallRecovery(t.Context(), p, 0, []byte(`{"version":1,"secret":1}`)) })
		return err
	}
	if err := ask(path); err == nil || !strings.Contains(err.Error(), "runs as uid 40003") {
		t.Errorf("another server: %v", err)
	}
	if b := <-got; b != "" {
		t.Errorf("it was told %q", b)
	}
	link := dir + "-l"
	must(t, os.Symlink(dir, link))
	if err := ask(filepath.Join(link, RecoverySocket)); err == nil || !strings.Contains(err.Error(), "real directory") {
		t.Errorf("a linked directory: %v", err)
	}
	must(t, errors.Join(os.Rename(path, path+"-real"), os.Symlink(path+"-real", path)))
	if err := ask(path); err == nil || !strings.Contains(err.Error(), "must be owned") {
		t.Errorf("a linked socket: %v", err)
	}
}

// A stranger who knocks all the time from many threads does not reach the owner's socket.
func TestReviewO15StrangersDoNotReachTheOwner(t *testing.T) {
	needsRoot(t)
	c, path, _ := withEntrance(t, testConfig(t))
	ctx, stop := context.WithCancel(t.Context())
	var flood sync.WaitGroup
	for range 8 {
		flood.Go(func() {
			o15As(t, strangerUID, entranceGID, func() {
				for ctx.Err() == nil {
					if x, err := net.Dial("unix", path); err == nil {
						_ = x.Close()
					}
				}
			})
		})
	}
	for range 100 {
		if r, err := call(t, c, Request{Operation: "status"}); err != nil || r.Status == nil {
			t.Errorf("the owner: %+v %v", r, err)
		}
	}
	stop()
	flood.Wait()
}

// Who is refused before the request is read hears why, also in the middle of a large one.
func TestReviewO15RefusedInTheMiddleOfALargeRequest(t *testing.T) {
	needsRoot(t)
	_, path, refused := withEntrance(t, testConfig(t))
	big := []byte(`{"version":1,"operation":"backup-release","request":"` + strings.Repeat("A", 7<<20) + `"}`)
	for range 20 {
		o15As(t, strangerUID, entranceGID, func() {
			if _, err := CallRecovery(t.Context(), path, 0, big); err == nil || err.Error() != "permission denied" {
				t.Errorf("%v", err)
			}
		})
	}
	refused.mu.Lock()
	defer refused.mu.Unlock()
	if len(refused.all) != 20 {
		t.Errorf("%d events", len(refused.all))
	}
}
