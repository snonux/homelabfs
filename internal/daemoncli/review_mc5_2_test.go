//go:build linux

package daemoncli

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// The attacks of the review of mc5, slice 2.

// gap is a supervisor in this process whose daemon was just killed, and which has decided for the
// one automatic restart and made its last look. Only the start itself is missing.
func gap(t *testing.T, r *csiRig) (*supervisor, *strings.Builder, string) {
	t.Helper()
	pool(t, "wait", nil)
	old := superviseChild
	t.Cleanup(func() { superviseChild = old })
	superviseChild = func(string) (*exec.Cmd, error) {
		cmd := exec.Command(os.Args[0], "-test.run=^TestSuperviseHelper$")
		cmd.Env = append(os.Environ(), roleEnv+"=daemon", configEnv+"="+r.config)
		return cmd, nil
	}
	s, log := inProcess(t, r)
	errs, err := os.Create(filepath.Join(filepath.Dir(r.config), "daemon-log"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = errs.Close() })
	s.stderr, s.sigs = errs, make(chan os.Signal)
	s.startedAs(t)
	s.started, s.last, s.reason = true, fromOutside(""), "killed"
	s.last.at = time.Now()
	if err := unix.Flock(int(s.rec.dir.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	s.decide(t.Context())
	if err := s.begin(t.Context()); err != nil || !s.start || s.deadline.IsZero() {
		t.Fatalf("fixture: no restart: %v\n%s", err, log)
	}
	return s, log, errs.Name()
}

// serveInGap runs the start that is due and gives what the daemon logged once it is ready, or has
// ended.
func serveInGap(t *testing.T, s *supervisor, log string) string {
	t.Helper()
	if err := unix.Flock(int(s.rec.dir.Fd()), unix.LOCK_UN); err != nil {
		t.Fatal(err)
	}
	ended := make(chan struct{})
	go func() { defer close(ended); s.serve(t.Context()) }()
	conn := func() bool { _, err := os.Lstat(socketPath(s.c)); return err == nil }
	for deadline := time.Now().Add(20 * time.Second); !conn() && time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		select {
		case <-ended:
			deadline = time.Time{}
		default:
		}
	}
	time.Sleep(500 * time.Millisecond)
	text := string(get(t, log))
	if pid := daemonPID(t, s); pid != 0 {
		kill(t, pid)
	}
	select {
	case <-ended:
	case <-time.After(30 * time.Second):
		t.Fatal("the daemon does not end")
	}
	return text
}

// daemonPID is the child of this process that is a daemon, or 0.
func daemonPID(t *testing.T, s *supervisor) int {
	t.Helper()
	all, err := filepath.Glob("/proc/[0-9]*/environ")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range all {
		raw, err := os.ReadFile(name)
		if err != nil || !strings.Contains(string(raw), roleEnv+"=daemon\x00") || !strings.Contains(string(raw), configEnv+"="+s.config+"\x00") {
			continue
		}
		st, err := os.Stat(filepath.Dir(name))
		if err == nil && st.IsDir() {
			pid := 0
			for _, c := range filepath.Base(filepath.Dir(name)) {
				pid = pid*10 + int(c-'0')
			}
			return pid
		}
	}
	return 0
}

// TestReviewTrimSetInTheGap: trim is written into the configuration after the supervisor's last
// look and before the daemon reads the file itself. A restart that nobody asked for must not run
// with it.
func TestReviewTrimSetInTheGap(t *testing.T) {
	r := restartRig(t)
	s, log, stderr := gap(t, r)
	put(t, r.config, r.with(func(c *Config) { c.Trim = true }))
	text := serveInGap(t, s, stderr)
	t.Logf("supervisor:\n%s\ndaemon:\n%s", log, text)
	if strings.Contains(text, "trim") {
		t.Error("the automatic restart runs with trim, which no operator took over")
	}
}

// TestReviewProgramReplacedInTheGap: the same for the program.
func TestReviewProgramReplacedInTheGap(t *testing.T) {
	r := restartRig(t)
	bin := filepath.Join(t.TempDir(), "homelabfs")
	put(t, bin, []byte("#!/bin/sh\nexit 7\n"))
	if err := os.Chmod(bin, 0o700); err != nil {
		t.Fatal(err)
	}
	s, _, _ := gap(t, r)
	superviseChild = func(string) (*exec.Cmd, error) { return exec.Command(bin), nil }
	was := s.program
	s.serve(t.Context())
	if !os.SameFile(was, s.program) && strings.Contains(s.reason, "exit status 7") {
		t.Error("the automatic restart started another program:", s.reason)
	}
}

// TestReviewLaunchFails: the restart is recorded and then the program cannot be started. The
// export answers IO; the supervisor after this one must not start the daemon by itself.
func TestReviewLaunchFails(t *testing.T) {
	r := restartRig(t)
	s, log, _ := gap(t, r)
	superviseChild = func(string) (*exec.Cmd, error) { return nil, errors.New("synthetic") }
	s.serve(t.Context())
	if s.start || !strings.Contains(s.reason, "synthetic") {
		t.Fatalf("fixture: start %t, %q", s.start, s.reason)
	}
	s.decide(t.Context()) // as run does before it refuses
	s.keepNo(t.Context())
	k := r.killedJSON()
	s.started = false
	if err := s.recall(); err == nil {
		t.Errorf("evidence %q; a new supervisor would start the daemon although this one refused: %s", k.Verdict, log)
	}
}

// TestReviewFenceInTheGap: an operator sends SIGUSR1 (fail for good) while the restarted daemon
// is not ready. Without the key the export answers IO by then.
func TestReviewFenceInTheGap(t *testing.T) {
	r := restartRig(t)
	s := supervise(t, r, "daemon", poolEnv+"=wait", probeEnv+"="+restartProbe)
	pid := s.want("serving", "").PID
	g := r.guest()
	g.want("staged", 0)
	kill(t, pid)
	s.want("starting", "the only automatic restart")
	s.signal(syscall.SIGUSR1)
	g.want("the operator failed the export for good", nfs3StatusIO)
}

// TestReviewSupervisorKilledInTheGap kills the supervisor at many moments after the kill of its
// daemon. A new one follows at once. The stage is served or refused, and after one more kill
// nothing starts by itself any more once a restart was recorded.
func TestReviewSupervisorKilledInTheGap(t *testing.T) {
	r := restartRig(t)
	name := filepath.Join(r.file.Dir, killedFile)
	for _, delay := range []time.Duration{0, 5, 10, 12, 13, 14, 15, 16, 17, 18, 20, 25, 40, 80, 320} {
		if err := os.Remove(name); err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		s := supervise(t, r, "daemon", poolEnv+"=wait", probeEnv+"="+restartProbe)
		kill(t, s.want("serving", "").PID)
		time.Sleep(delay * time.Millisecond)
		kill(t, s.cmd.Process.Pid)
		_ = s.ends()
		_, err := readKilled(r.file.Dir)
		spent := err == nil
		if err != nil && !os.IsNotExist(err) {
			t.Fatalf("after %d ms the evidence is damaged: %v", delay, err)
		}
		s = supervise(t, r, "daemon", poolEnv+"=wait", probeEnv+"="+restartProbe)
		var st superviseState
		for st.Supervisor != "serving" && st.Supervisor != "waiting" && st.Supervisor != "refusing" {
			select {
			case st = <-s.states:
			case <-time.After(60 * time.Second):
				t.Fatal("no state")
			}
		}
		t.Logf("%d ms: recorded %t, then %s %q", delay, spent, st.Supervisor, st.Reason)
		switch st.Supervisor {
		case "waiting": // the daemon of the killed supervisor lives on, alone
			r.ready()
			r.wantNFS("the orphan serves", 0)
			killDaemon(t, r) // s waits for the lock, and may have it before this test could look
			s.want("refusing", "has ended")
		case "serving":
			kill(t, st.PID)
			if spent {
				s.refuses(spentLog)
			} else {
				s.want("serving", "") // the one restart
			}
		}
		_ = s.cmd.Process.Kill()
		_ = s.ends()
		if pid := daemonPID(t, &supervisor{config: r.config}); pid != 0 {
			killGone(t, pid)
		}
	}
}

// TestReviewUnstageWhileProving: the node ends its stage as soon as the restarted daemon listens,
// which it waited for. That daemon is healthy; it answers IO only because no stage is left.
func TestReviewUnstageWhileProving(t *testing.T) {
	r := restartRig(t)
	s := supervise(t, r, "daemon", poolEnv+"=wait", probeEnv+"="+restartProbe)
	pid := s.want("serving", "").PID
	stage := r.ready().Stage.Generation
	kill(t, pid)
	for st := s.want("starting", "the only automatic restart"); st.PID == 0; st = s.want("starting", "") {
	}
	for deadline := time.Now().Add(30 * time.Second); !r.apiListens(); time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("fixture: no host API")
		}
	}
	r.unstage(stage)
	select {
	case st := <-s.states:
		if st.Supervisor != "serving" {
			t.Errorf("a clean Unstage, and the healthy daemon is %s: %s", st.Supervisor, st.Reason)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("no state")
	}
}
