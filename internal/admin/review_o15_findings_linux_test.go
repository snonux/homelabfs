package admin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// FINDING when it fails: the docs say "Control never" at the entrance.
func TestReviewO15ControlNeverAtTheEntrance(t *testing.T) {
	e := &o15Effects{}
	c := testConfig(t)
	c.EnableTestHooks, c.ToggleFault = true, func(context.Context, string, bool) error { e.add("fault"); return nil }
	_, path, _ := withEntrance(t, c)
	reply, err := CallRecovery(t.Context(), path, uint32(os.Geteuid()), []byte(`{"version":1,"operation":"test-fault","fault":"x","enabled":true}`))
	if seen := e.take(); err == nil || len(seen) != 0 {
		t.Fatalf("a control ran at the entrance: %v %s %v", seen, reply, err)
	}
}

// FINDING when it fails: a reader, who has only the Read level, fills the bounded audit log, and
// from then on this daemon refuses every control and recovery.
func TestReviewO15ReaderFillsTheAudit(t *testing.T) {
	needsRoot(t)
	c := testConfig(t)
	a, err := OpenAudit(t.Context(), filepath.Join(filepath.Dir(c.SocketPath), "audit.jsonl"))
	must(t, err)
	defer func() { _ = a.Close() }()
	c.Audit = a.Record
	c.EnableTestHooks, c.ToggleFault = true, func(context.Context, string, bool) error { return nil }
	c, path, _ := withEntrance(t, c)
	long := strings.Repeat("<", 60) // six bytes each in JSON
	frame := fmt.Sprintf(`{"version":1,"operation":%q,"fault":%q,"enabled":true,"expected_node":%q,"expected_volume":%q,"expected_generation":%q}`+"\n", "x"+long, long, long, long, long)
	var sent atomic.Int64
	began := time.Now()
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			o15As(t, readerUID, entranceGID, func() {
				for sent.Load() < 5000 { // about 2000 filled it
					s, _ := o15Raw(path, frame)
					sent.Add(1)
					if strings.Contains(s, "audit unavailable") {
						return
					}
				}
			})
		})
	}
	wg.Wait()
	if _, err := call(t, c, Request{Operation: "test-fault", Fault: "x", Enabled: true}); err != nil {
		t.Fatalf("after %d requests of a reader in %v the owner's control: %v", sent.Load(), time.Since(began).Round(time.Millisecond), err)
	}
}

// FINDING when it fails: a Read operation that takes its documented time gets no answer.
func TestReviewO15SlowReadThroughTheClient(t *testing.T) {
	c := testConfig(t)
	c.TakeoverPlan = func(ctx context.Context, r TakeoverPlanRequest) (TakeoverPlan, error) {
		select {
		case <-ctx.Done():
		case <-time.After(ioTimeout + backupReleaseTimeout + time.Second):
		}
		return TakeoverPlan{}, ctx.Err()
	}
	_, path, _ := withEntrance(t, c)
	frame, err := json.Marshal(TakeoverPlanRequest{Version: 1, Operation: OpTakeoverPlan})
	must(t, err)
	if _, err := CallRecovery(t.Context(), path, uint32(os.Geteuid()), frame); err != nil {
		t.Fatal(err)
	}
}

// A stranger who knocks all the time: the owner's socket does not notice. How often the
// listed administrator is turned away is what this measures.
func TestReviewO15StrangerFlood(t *testing.T) {
	needsRoot(t)
	c, path, _ := withEntrance(t, testConfig(t))
	stop := make(chan struct{})
	var flood sync.WaitGroup
	for range 1 {
		flood.Go(func() {
			o15As(t, strangerUID, entranceGID, func() {
				for {
					select {
					case <-stop:
						return
					default:
						if x, err := net.Dial("unix", path); err == nil {
							_ = x.Close()
						}
					}
				}
			})
		})
	}
	time.Sleep(100 * time.Millisecond)
	const asks = 200
	turned := map[string]int{}
	o15As(t, recoveryUID, entranceGID, func() {
		for range asks {
			if _, err := CallRecovery(t.Context(), path, 0, []byte(`{"version":1,"operation":"status"}`)); err != nil {
				turned[err.Error()]++
			}
		}
	})
	for range 5 {
		if r, err := call(t, c, Request{Operation: "status"}); err != nil || r.Status == nil {
			t.Errorf("the owner: %+v %v", r, err)
		}
	}
	close(stop)
	flood.Wait()
	n := 0
	for _, k := range turned {
		n += k
	}
	t.Logf("turned away %d of %d: %v", n, asks, turned)
	if n > asks/20 {
		t.Errorf("a stranger turns the administrator away %d times of %d", n, asks)
	}
}

// FINDING when it fails: root, whom the policy lists for Read, is admitted on the daemon's own
// socket as soon as there is an entrance. Administration.md: "Only the daemon's effective UID is
// admitted here".
func TestReviewO15RootOnTheOwnSocket(t *testing.T) {
	needsRoot(t)
	for _, entrance := range []bool{false, true} {
		top, said := o15StartDaemon(t, entrance, entranceGID)
		if said != "<nil>" {
			t.Fatal(said)
		}
		s, err := o15Raw(filepath.Join(top, "own", "admin.sock"), `{"version":1,"operation":"status"}`+"\n")
		var r Response
		if err != nil || json.Unmarshal([]byte(s), &r) != nil || r.Error != "permission denied" {
			t.Errorf("entrance %v: root on the own socket: %q %v", entrance, s, err)
		}
	}
}

// FINDING when it fails: who can write a directory above the entrance swaps the entrance during
// the start of a root daemon, whose chmod follows a link to any file.
func TestReviewO15SwapAboveTheEntrance(t *testing.T) {
	needsRoot(t)
	dir := entranceDirFor(t)
	top := filepath.Dir(dir)
	must(t, errors.Join(os.Chown(dir, 0, entranceGID), os.Chown(top, strangerUID, 0)))
	secret := filepath.Join(t.TempDir(), "secret")
	must(t, os.WriteFile(secret, []byte("root's"), 0o600))
	evil := filepath.Join(top, "evil")
	stop, gone := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(gone)
		o15As(t, strangerUID, 0, func() {
			if err := errors.Join(os.Mkdir(evil, 0o755), os.Symlink(secret, filepath.Join(evil, RecoverySocket))); err != nil {
				t.Error(err)
				return
			}
			for {
				select {
				case <-stop:
					return
				default:
					_ = unix.Renameat2(unix.AT_FDCWD, evil, unix.AT_FDCWD, dir, unix.RENAME_EXCHANGE)
					time.Sleep(20 * time.Microsecond)
				}
			}
		})
	}()
	defer func() { close(stop); <-gone }()
	for i, began := 0, time.Now(); i < 1500 && time.Since(began) < 20*time.Second; i++ {
		c := testConfig(t)
		c.Recovery = &RecoveryEntrance{Dir: dir, Policy: entrancePolicy()}
		if s, err := Listen(t.Context(), c); err == nil {
			_ = s.Close()
		}
		for _, d := range []string{dir, evil} { // the operator tidies up after a failed start
			if st, err := os.Lstat(filepath.Join(d, RecoverySocket)); err == nil && st.Mode()&os.ModeSocket != 0 {
				_ = os.Remove(filepath.Join(d, RecoverySocket))
			}
		}
		if st, err := os.Stat(secret); err != nil || st.Mode().Perm() != 0o600 {
			t.Fatalf("start %d: root's file has mode %v (%v)", i, st.Mode(), err)
		}
	}
}
