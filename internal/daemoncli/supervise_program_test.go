//go:build linux

package daemoncli

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

// slowProgram makes the looks at the daemon's program hang from the moment the daemon was
// started: the state "starting" with a PID comes between the two looks. It is the supervisor's
// output. A look then has 50 ms, and what comes after it has the usual time again.
type slowProgram struct {
	hangs   atomic.Bool
	hung    chan struct{} // closed once a look hangs
	release func()
	pid     int // of the daemon, for the goroutine of the supervisor
}

func (p *slowProgram) Write(raw []byte) (int, error) {
	var st superviseState
	if err := json.Unmarshal(raw, &st); err != nil {
		return 0, err
	}
	switch {
	case st.Supervisor == "starting" && st.PID != 0:
		p.pid = st.PID
		p.hangs.Store(true)
		superviseCheck = 50 * time.Millisecond
	case st.Supervisor == "ending":
		superviseCheck = time.Minute
	}
	return len(raw), nil
}

// restartWithSlowProgram is a supervisor that is about to make its one automatic restart. No
// stage is recorded, so it accepts a stop.
func restartWithSlowProgram(t *testing.T) (*supervisor, *slowProgram, chan os.Signal) {
	t.Helper()
	oldChild, oldStat, oldCheck := superviseChild, statProgram, superviseCheck
	superviseChild = func(string) (*exec.Cmd, error) { return exec.Command("sleep", "600"), nil }
	superviseCheck = time.Minute
	r := newCSIRig(t)
	r.init()
	r.c.NFSRestartAfterKill = true
	writeAllOrigin(t, r.config, r.c)
	s, _ := inProcess(t, r)
	s.startedAs(t)
	if s.begun.digest == "" {
		t.Fatal("fixture: the configuration was not checked")
	}
	release, sigs := make(chan struct{}), make(chan os.Signal)
	p := &slowProgram{hung: make(chan struct{}), release: sync.OnceFunc(func() { close(release) })}
	first := sync.OnceFunc(func() { close(p.hung) })
	statProgram = func(name string) (os.FileInfo, error) {
		if p.hangs.Load() {
			first()
			<-release
		}
		return os.Stat(name)
	}
	s.output, s.sigs = p, sigs
	s.start, s.started, s.reason, s.deadline = true, true, "killed", time.Now().Add(time.Hour)
	t.Cleanup(func() {
		p.release()
		lookEnds(t, s)
		superviseChild, statProgram, superviseCheck = oldChild, oldStat, oldCheck
	})
	return s, p, sigs
}

// lookEnds waits until the look that hung has given back its slot.
func lookEnds(t *testing.T, s *supervisor) {
	t.Helper()
	for deadline := time.Now().Add(time.Minute); s.volume.busy.Load(); time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the look never ends")
		}
	}
}

// within1m waits until done is closed.
func within1m(t *testing.T, what string, done <-chan struct{}) {
	t.Helper()
	select {
	case <-done:
	case <-time.After(time.Minute):
		t.Fatal(what)
	}
}

// TestRestartLookHangsAndStop: the second look at the program hangs for good (review 2, N1). A
// SIGTERM that comes meanwhile still ends daemon and supervisor.
func TestRestartLookHangsAndStop(t *testing.T) {
	s, p, sigs := restartWithSlowProgram(t)
	stopped := make(chan struct{})
	go func() { defer close(stopped); s.run(t.Context()) }()
	within1m(t, "fixture: no look hangs", p.hung)
	select {
	case sigs <- syscall.SIGTERM:
	case <-time.After(time.Minute):
		t.Fatal("nobody takes the signal while the look hangs")
	}
	within1m(t, "the stop is not carried out", stopped)
	if err := syscall.Kill(p.pid, 0); !errors.Is(err, syscall.ESRCH) {
		t.Errorf("the daemon is still there: %v", err)
	}
	if !s.volume.busy.Load() {
		t.Error("fixture: the look did not hang all the time")
	}
}

// TestRestartLookHangs: nobody knows then what runs, so it is ended, the refusal is kept, and
// SIGHUP starts nothing from that disk until it answers.
func TestRestartLookHangs(t *testing.T) {
	s, p, _ := restartWithSlowProgram(t)
	served := make(chan struct{})
	go func() { defer close(served); s.serve(t.Context()) }()
	within1m(t, "the supervisor waits for the look", served)
	if err := syscall.Kill(p.pid, 0); !errors.Is(err, syscall.ESRCH) || s.start || !strings.Contains(s.reason, "the daemon's program did not finish") {
		t.Errorf("the daemon: %v, start %t, reason %q", err, s.start, s.reason)
	}
	s.decide(t.Context())
	s.keepNo(t.Context())
	if k, err := readKilled(s.rec.file.Dir); err != nil || k.Verdict != verdictRefused || s.start {
		t.Errorf("%+v, %v, start %t", k, err, s.start)
	}
	if err := s.prepare(t.Context()); err == nil || !strings.Contains(err.Error(), "still hangs") {
		t.Errorf("a start from a disk that hangs: %v", err)
	}
	p.hangs.Store(false)
	p.release()
	lookEnds(t, s)
	if err := s.prepare(t.Context()); err != nil {
		t.Error("the disk answers again:", err)
	}
}

// TestRestartFirstLookHangs: the look before the start has the same bound, and nothing is started.
func TestRestartFirstLookHangs(t *testing.T) {
	s, p, _ := restartWithSlowProgram(t)
	p.hangs.Store(true)
	superviseCheck = 50 * time.Millisecond
	launched := make(chan struct{})
	go func() {
		defer close(launched)
		if cmd, _, err := s.launch(true); err == nil || cmd != nil || !strings.Contains(err.Error(), "did not finish") {
			t.Errorf("started %v: %v", cmd, err)
		}
	}()
	within1m(t, "the supervisor waits for the look", launched)
}

// TestSuperviseHUPWithoutProgram: SIGHUP does not end a daemon that serves if no other could be
// started: the package was removed, or what has its name now cannot be run.
func TestSuperviseHUPWithoutProgram(t *testing.T) {
	r := newCSIRig(t)
	r.init()
	s, log := inProcess(t, r)
	name := filepath.Join(t.TempDir(), "homelabfs")
	old := superviseChild
	t.Cleanup(func() { superviseChild = old })
	superviseChild = func(string) (*exec.Cmd, error) { return exec.Command(name), nil }
	hup := func(ends bool, why string) {
		t.Helper()
		d := sleeping(t, s)
		d.deadline = time.Time{} // it serves; no restart has to prove itself
		log.Reset()
		if d.signal(t.Context(), syscall.SIGHUP); d.ending != ends || !strings.Contains(log.String(), why) {
			t.Errorf("ending %t, want %t: %s", d.ending, ends, log)
		}
	}
	hup(false, "no such file")
	put(t, name, []byte("not executable"))
	hup(false, "is no program")
	if err := os.Chmod(name, 0o700); err != nil {
		t.Fatal(err)
	}
	hup(true, "restarting the daemon")
}
