//go:build linux

package daemoncli

// Attacks of the third review of mc5 (slice 3): the disk of the daemon's program hangs around the
// automatic restart, in the whole loop of the supervisor.

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// hangingLooks makes the look number hangAt at the program hang, and each one after it. It is also
// the supervisor's output, whose states it passes on.
type hangingLooks struct {
	hangAt  int32
	looks   atomic.Int32
	open    atomic.Bool // the disk answers again
	release chan struct{}
	states  chan superviseState
}

func (h *hangingLooks) stat(name string) (os.FileInfo, error) {
	if h.looks.Add(1) >= h.hangAt && !h.open.Load() {
		<-h.release
	}
	return os.Stat(name)
}

// Write is called by the loop alone, and so it may set superviseCheck: 50 ms where the look will
// hang, and a minute for everything else, however slow the machine is.
func (h *hangingLooks) Write(raw []byte) (int, error) {
	var st superviseState
	if err := json.Unmarshal(raw, &st); err != nil {
		return 0, err
	}
	superviseCheck = time.Minute
	soon := h.hangAt == 1 || h.hangAt == 3 && st.PID != 0 // the next look is the one that hangs
	if st.Supervisor == "starting" && soon && !h.open.Load() {
		superviseCheck = 50 * time.Millisecond
	}
	h.states <- st
	return len(raw), nil
}

func (h *hangingLooks) want(t *testing.T, state string) superviseState {
	t.Helper()
	for limit := time.After(time.Minute); ; {
		select {
		case st := <-h.states:
			if st.Supervisor == state {
				return st
			}
		case <-limit:
			t.Fatalf("never %s", state)
		}
	}
}

func sendAll(t *testing.T, sigs chan<- os.Signal, all ...os.Signal) {
	t.Helper()
	for _, sig := range all {
		select {
		case sigs <- sig:
		case <-time.After(time.Minute):
			t.Fatal("nobody takes", sig)
		}
	}
}

// hangingRig is a supervisor that is about to make its automatic restart, with a disk of the
// program that hangs at one of the looks. No stage is recorded.
func hangingRig(t *testing.T, at int32) (*csiRig, *supervisor, *hangingLooks, chan os.Signal) {
	t.Helper()
	oldChild, oldStat, oldCheck := superviseChild, statProgram, superviseCheck
	h := &hangingLooks{hangAt: at, release: make(chan struct{}), states: make(chan superviseState, 256)}
	superviseChild = func(string) (*exec.Cmd, error) { return exec.Command("sleep", "600"), nil }
	superviseCheck = time.Minute
	r := keyOnRig(t)
	s, _ := inProcess(t, r)
	s.startedAs(t)
	statProgram = h.stat
	sigs := make(chan os.Signal)
	s.output, s.sigs = h, sigs
	s.start, s.started, s.reason, s.deadline = true, true, "killed", time.Now().Add(time.Hour)
	s.spent = s.record(verdictRestarted, "killed from outside", 1, fromOutside(""))
	free := sync.OnceFunc(func() { h.open.Store(true); close(h.release) })
	t.Cleanup(func() {
		free()
		lookEnds(t, s)
		superviseChild, statProgram, superviseCheck = oldChild, oldStat, oldCheck
	})
	return r, s, h, sigs
}

// TestReviewProgramDiskHangs: the first look before the start, the one in launch and the one after
// the start hang in turn, for good. Refuse-all must answer all the same, neither SIGHUP nor
// SIGUSR1 may start anything, and a stop must work. No two daemons ever run at once. Look 1 is
// also for -race: the abandoned look in prepare must read nothing that the loop writes, as s.deadline.
func TestReviewProgramDiskHangs(t *testing.T) {
	for at := int32(1); at <= 3; at++ {
		t.Run(fmt.Sprint("look ", at), func(t *testing.T) { programDiskHangs(t, at) })
	}
}

func programDiskHangs(t *testing.T, at int32) {
	t.Helper()
	r, s, h, sigs := hangingRig(t, at)
	if at == 2 {
		// launch asks for the program in the loop's own goroutine, asStarted before it does not.
		child, calls := superviseChild, 0
		superviseChild = func(c string) (*exec.Cmd, error) {
			if calls++; calls == 2 {
				superviseCheck = 50 * time.Millisecond
			}
			return child(c)
		}
	}
	stopped := make(chan struct{})
	go func() { defer close(stopped); s.run(t.Context()) }()
	daemon := 0
	if at == 3 {
		for daemon == 0 {
			daemon = h.want(t, "starting").PID
		}
	}
	h.want(t, "refusing")
	r.wantNFS("the program's disk hangs", nfs3StatusIO)
	if daemon != 0 {
		if err := syscall.Kill(daemon, 0); !errors.Is(err, syscall.ESRCH) {
			t.Errorf("look %d: the daemon is still there beside refuse-all: %v", at, err)
		}
	}
	if !s.volume.busy.Load() {
		t.Errorf("fixture: look %d does not hang", at)
	}
	sendAll(t, sigs, syscall.SIGHUP, syscall.SIGUSR1, syscall.SIGHUP, syscall.SIGUSR1)
	r.wantNFS("after SIGHUP", nfs3StatusIO)
	select {
	case st := <-h.states:
		t.Errorf("look %d: something began: %+v", at, st)
	default:
	}
	if k := r.killedJSON(); at != 3 && k.Verdict != verdictRefused {
		t.Errorf("look %d: %+v", at, k)
	}
	sendAll(t, sigs, syscall.SIGTERM)
	within1m(t, "the stop is not carried out", stopped)
}

// TestReviewReplacedProgramWhileLookHangs shows what a program can do whose look hangs: it is the
// whole daemon, it opens the volume and answers the guest. Then the look ends with a no, and it is
// killed. The volume must be usable afterwards.
func TestReviewReplacedProgramWhileLookHangs(t *testing.T) {
	r := restartRig(t)
	s, log, _ := gap(t, r)
	old, oldCheck := statProgram, superviseCheck
	superviseCheck = 2 * time.Minute // so that the test, not the machine, says when it is over
	t.Cleanup(func() { statProgram, superviseCheck = old, oldCheck })
	var looks atomic.Int32
	release := make(chan struct{})
	statProgram = func(name string) (os.FileInfo, error) {
		if looks.Add(1) == 1 {
			return old(name) // the one in launch
		}
		<-release
		return nil, errors.New("replaced")
	}
	if err := unix.Flock(int(s.rec.dir.Fd()), unix.LOCK_UN); err != nil {
		t.Fatal(err)
	}
	begun, ended := time.Now(), make(chan struct{})
	go func() { defer close(ended); s.serve(t.Context()) }()
	for {
		if conn, err := net.Dial("tcp", r.c.NFSListen); err == nil {
			_ = conn.Close()
			break
		}
		select {
		case <-ended:
			t.Fatal("fixture: the daemon has ended:", log)
		case <-time.After(10 * time.Millisecond):
		}
	}
	g := r.guest()
	g.want("the look hangs", 0)
	t.Logf("a program that nobody knows answered the guest from the volume %s after its start", time.Since(begun).Round(time.Millisecond))
	close(release)
	within1m(t, "it is not ended", ended)
	s.decide(t.Context())
	s.keepNo(t.Context())
	if k := r.killedJSON(); s.start || k.Verdict != verdictRefused || !k.Spent && s.used {
		t.Errorf("start %t, %+v\n%s", s.start, k, log)
	}
	statProgram = old                              // an operator's start looks at the program too (tr3), and this one is good
	if err := s.prepare(t.Context()); err != nil { // as SIGHUP does: the killed one left its socket
		t.Fatal("an operator's start:", err)
	}
	_, stop := startNFSServe(t, r.config)
	r.ready()
	g.want("an operator's start", 0)
	if err := stop(); err != nil {
		t.Error("the volume afterwards:", err)
	}
}
