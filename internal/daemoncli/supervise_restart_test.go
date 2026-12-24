//go:build linux

package daemoncli

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/csihostapi"
)

const (
	armed    = "one automatic restart after a kill is allowed again"
	spentLog = "the one restart was made after the kill of"
)

// restartRig is an etcdRig with nfs_restart_after_kill and a recorded stage, whose last daemon
// stopped cleanly.
func restartRig(t *testing.T) *csiRig {
	t.Helper()
	r := etcdRig(t)
	r.c.NFSRestartAfterKill = true
	writeAllOrigin(t, r.config, r.c)
	_, stop := startNFSServe(t, r.config)
	r.stage()
	if err := stop(); err != nil {
		t.Fatal(err)
	}
	return r
}

func (r *csiRig) killedJSON() killedRecord {
	r.t.Helper()
	k, err := readKilled(r.file.Dir)
	if err != nil {
		r.t.Fatal(err)
	}
	return k
}

// refuses waits for IO, the reason in the log and state, and the refusal on the disk.
func (s *supervised) refuses(why string) {
	s.t.Helper()
	s.want("refusing", why)
	s.r.wantNFS(why, nfs3StatusIO)
	s.refusedOnDisk(why)
}

// TestRestartOnce: a real daemon is killed under a stage. A guest that repeats its call never
// gets IO, and the same stage is served by one new daemon. The next kill gives IO, also under a
// new supervisor, until SIGHUP; then one restart is allowed again.
func TestRestartOnce(t *testing.T) {
	r := restartRig(t)
	s := supervise(t, r, "daemon", poolEnv+"=wait", probeEnv+"=100ms")
	pid := s.want("serving", "").PID
	stage := r.ready().Stage.Generation
	g := r.guest()
	g.want("staged", 0)
	restarted := func() {
		t.Helper()
		kill(t, pid)
		for range 50 {
			g.want("killed", 0) // it fails the test at the first IO
		}
		next := s.want("serving", "").PID
		st := r.ready()
		if next == pid || next == 0 || st.Stop != csihostapi.StopKilled || st.Stage == nil || st.Stage.Generation != stage {
			t.Fatalf("pid %d after %d, status %+v", next, pid, st)
		}
		if k := r.killedJSON(); k.Verdict != verdictRestarted || k.Stage != stage || k.PID != pid || k.Status != "signal killed" {
			t.Fatalf("evidence %+v", k)
		}
		pid = next
	}
	restarted()
	kill(t, pid)
	s.refuses(spentLog)
	if n := s.count("the daemon serves the export"); n != 2 {
		t.Fatal(n, "daemons served, want 2")
	}

	// The refusal outlives the supervisor.
	s.signal(syscall.SIGKILL)
	_ = s.ends()
	s = supervise(t, r, "daemon", poolEnv+"=wait", probeEnv+"=100ms")
	s.want("refusing", "the last supervisor refused")
	g.want("a new supervisor", nfs3StatusIO)
	s.signal(syscall.SIGHUP)
	pid = s.want("serving", "").PID
	s.logged(armed, 1)
	if _, err := os.Lstat(filepath.Join(r.file.Dir, killedFile)); !os.IsNotExist(err) {
		t.Fatal("still there:", err)
	}
	restarted()

	// So does the restart that was made: a new supervisor starts a daemon as ever, and no more.
	kill(t, s.cmd.Process.Pid)
	_ = s.ends()
	daemonGone(t, r)
	s = supervise(t, r, "daemon", poolEnv+"=wait", probeEnv+"=100ms")
	pid = s.want("serving", "").PID
	g.want("a new supervisor starts it", 0)
	time.Sleep(500 * time.Millisecond) // it was asked and serves, but no operator asked for it
	kill(t, pid)
	s.refuses(spentLog)
}

// TestRestartPlannedArms: SIGHUP to a serving daemon allows the next restart too.
func TestRestartPlannedArms(t *testing.T) {
	r := restartRig(t)
	s := supervise(t, r, "daemon", poolEnv+"=wait", probeEnv+"=100ms")
	kill(t, s.want("serving", "").PID)
	s.want("serving", "")
	s.signal(syscall.SIGHUP)
	pid := s.want("serving", "").PID
	s.logged(armed, 1)
	kill(t, pid)
	s.want("serving", "")
}

// TestRestartNot: each of these gives IO and no new daemon.
func TestRestartNot(t *testing.T) {
	for _, c := range []struct {
		what, why string
		before    func(*csiRig) // while the daemon serves
		sig       syscall.Signal
	}{
		{"another worker has the claim", "the claim: ", func(r *csiRig) {
			get, set := r.claimKey()
			set(strings.Replace(get(), `"r0"`, `"r1"`, 1))
		}, syscall.SIGKILL},
		{"the claim was lost and is back", "it said: ", (*csiRig).loseClaim, syscall.SIGKILL},
		{"a panic", "exit status 2", nil, syscall.SIGQUIT},
		{"told to end", "exit status 0", nil, syscall.SIGTERM},
		{"the evidence cannot be written", "cannot be recorded", func(r *csiRig) {
			if err := os.MkdirAll(filepath.Join(r.file.Dir, killedFile+".tmp", "x"), 0o700); err != nil {
				r.t.Fatal(err)
			}
		}, syscall.SIGKILL},
		{"the evidence cannot be read", "cannot be read", func(r *csiRig) { put(r.t, filepath.Join(r.file.Dir, killedFile), []byte("{")) }, syscall.SIGKILL},
		{"trim was set meanwhile", "only SIGHUP takes it over", func(r *csiRig) { put(r.t, r.config, r.with(func(c *Config) { c.Trim = true })) }, syscall.SIGKILL},
	} {
		t.Run(c.what, func(t *testing.T) {
			r := restartRig(t)
			s := supervise(t, r, "daemon", poolEnv+"=wait")
			pid := s.want("serving", "").PID
			r.ready()
			g := r.guest()
			if c.before != nil {
				c.before(r)
			}
			if err := syscall.Kill(pid, c.sig); err != nil {
				t.Fatal(err)
			}
			if c.sig == syscall.SIGKILL { // any other end is not at once
				g.want(c.what, nfs3StatusIO)
			}
			st := s.want("refusing", noRestartNow)
			if !strings.Contains(st.Reason, c.why) {
				t.Errorf("reason %q, want %q", st.Reason, c.why)
			}
			s.runs()
			if n := s.count("the daemon serves the export"); n != 1 {
				t.Error(n, "daemons served")
			}
			g.want("later", nfs3StatusIO)
		})
	}
}

// TestRestartDamaged: the volume cannot be recovered. The new daemon does not start, and the
// guest gets IO.
func TestRestartDamaged(t *testing.T) {
	r := restartRig(t)
	s := supervise(t, r, "daemon", poolEnv+"=wait")
	pid := s.want("serving", "").PID
	r.ready()
	var files []string
	for _, e := range listing(t, sourcePath(r.c)) {
		name := filepath.Join(sourcePath(r.c), e)
		if st, err := os.Lstat(name); err == nil && st.Mode().IsRegular() && st.Size() > 0 {
			files = append(files, name)
		}
	}
	if len(files) == 0 {
		t.Fatal("fixture: no journal")
	}
	f, err := os.OpenFile(slices.Max(files), os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Write(bytes.Repeat([]byte("x"), 100)); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	kill(t, pid)
	s.refuses("it was never ready")
	if s.count(restartNow) != 1 {
		t.Error("no restart was tried")
	}
}

// TestRestartDeadline: a new daemon that is never ready, or is ready and never serves, is ended
// at the deadline. A stop stays refused in the gap, and SIGHUP starts nothing beside it.
func TestRestartDeadline(t *testing.T) {
	for mode, end := range map[string][2]string{"later-silent": {"ready: false", "it was never ready"}, "plain": {"ready: true", "this supervisor was ending it"}} {
		t.Run(mode, func(t *testing.T) {
			r := restartRig(t)
			s := supervise(t, r, "fake", poolEnv+"=wait", restartEnv+"=4s", probeEnv+"=1h", fakeEnv+"="+mode)
			pid := s.want("serving", "").PID
			for deadline := time.Now().Add(30 * time.Second); !slices.Contains(listing(t, r.file.Dir), "printed"); time.Sleep(10 * time.Millisecond) {
				if time.Now().After(deadline) {
					t.Fatal("fixture: the first daemon never got that far")
				}
			}
			begun := time.Now()
			kill(t, pid)
			st := s.want("starting", "the only automatic restart")
			if st.PID != 0 {
				t.Fatalf("%+v", st)
			}
			if st = s.want("starting", ""); st.PID == 0 || st.PID == pid {
				t.Fatalf("%+v", st)
			}
			s.signal(syscall.SIGTERM)
			s.logged("stop refused", 1)
			s.signal(syscall.SIGHUP)
			s.logged("signal ignored", 1)
			s.want("refusing", end[0])
			if d := time.Since(begun); d < 4*time.Second || d > 30*time.Second {
				t.Error("IO after", d)
			}
			s.refusedOnDisk(end[1])
			if err := syscall.Kill(st.PID, 0); err == nil {
				t.Error("the new daemon is still there")
			}
			r.wantNFS("after the deadline", nfs3StatusIO)
		})
	}
}

func (s *supervised) refusedOnDisk(why string) {
	s.t.Helper()
	for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		k, err := readKilled(s.r.file.Dir)
		if err == nil && k.Verdict == verdictRefused && strings.Contains(k.Reason, why) {
			return
		}
		if time.Now().After(deadline) {
			s.t.Fatalf("the refusal is not recorded: %+v, %v", k, err)
		}
	}
}

// TestRestartTakenInTheGap: what the decision saw changes before the start. Then there is no
// start, and the evidence says so.
func TestRestartTakenInTheGap(t *testing.T) {
	r := newCSIRig(t)
	r.init()
	r.c.NFSRestartAfterKill = true
	writeAllOrigin(t, r.config, r.c)
	pool(t, "wait", nil)
	_, stop := startNFSServe(t, r.config)
	r.stage()
	if err := stop(); err != nil {
		t.Fatal(err)
	}
	for what, change := range map[string]func(*supervisor) func(){
		errVolumeHeld.Error(): func(*supervisor) func() {
			lock, err := flockVolume(r.c)
			if err != nil {
				t.Fatal(err)
			}
			return func() { _ = lock.Close() }
		},
		"was replaced since":        func(s *supervisor) func() { s.program = nil; return func() {} },
		"took all the time":         func(s *supervisor) func() { s.deadline = time.Now(); return func() {} },
		"only SIGHUP takes it over": func(s *supervisor) func() { s.begun.Trim = true; return func() {} },
	} {
		s, log := inProcess(t, r)
		s.startedAs(t)
		s.last, s.reason = fromOutside(""), "killed"
		s.last.at = time.Now()
		s.decide(t.Context())
		if !s.start || s.deadline.IsZero() || r.killedJSON().Verdict != verdictRestarted {
			t.Fatal(what, log)
		}
		undo := change(s)
		if err := s.begin(t.Context()); err == nil || !strings.Contains(err.Error(), what) {
			t.Errorf("%v, want %q", err, what)
		}
		undo()
		if s.keepNo(t.Context()); !s.deadline.IsZero() {
			t.Error("the deadline is left for a later start")
		}
		if k := r.killedJSON(); k.Verdict != verdictRefused || !strings.Contains(k.Reason, what) {
			t.Errorf("evidence %+v, want %q", k, what)
		}
		s.start, s.last = false, fromOutside("")
		if s.decide(t.Context()); s.start {
			t.Error("a restart after a refusal")
		}
		s.rec.close()
		if err := os.Remove(filepath.Join(r.file.Dir, killedFile)); err != nil {
			t.Fatal(err)
		}
	}
}

// startedAs makes s a supervisor whose daemon was started with the present configuration.
func (s *supervisor) startedAs(t *testing.T) {
	t.Helper()
	c, err := s.check(t.Context())
	if err != nil {
		t.Log("fixture:", err) // some tests want a broken one
	}
	cmd, err := superviseChild(s.config)
	if err != nil {
		t.Fatal(err)
	}
	s.begun, s.judges = c, true
	if s.program, err = os.Stat(cmd.Path); err != nil {
		t.Fatal(err)
	}
}

// TestRestartOtherProgram: a program that was replaced is not started by itself.
func TestRestartOtherProgram(t *testing.T) {
	name := filepath.Join(t.TempDir(), "homelabfs")
	old := superviseChild
	t.Cleanup(func() { superviseChild = old })
	superviseChild = func(string) (*exec.Cmd, error) { return exec.Command(name), nil }
	put(t, name, []byte("one"))
	s := &supervisor{}
	if err := s.asStarted(checked{}); err == nil {
		t.Error("nothing is known of the program, and it is started")
	}
	s.program, _ = os.Stat(name)
	if err := s.asStarted(checked{}); err != nil {
		t.Error(err)
	}
	put(t, name+".next", []byte("two"))
	if err := os.Rename(name+".next", name); err != nil {
		t.Fatal(err)
	}
	if err := s.asStarted(checked{}); err == nil || !strings.Contains(err.Error(), "was replaced") {
		t.Error(err)
	}
}

// TestRestartKeyOff: without the key everything is as before slice 2. The states are the same
// to the letter, no file is made, and one that is there is neither read, changed nor removed.
func TestRestartKeyOff(t *testing.T) {
	r := restartRig(t)
	r.c.NFSRestartAfterKill = false
	writeAllOrigin(t, r.config, r.c)
	for _, left := range []bool{false, true} {
		name := filepath.Join(r.file.Dir, killedFile)
		raw, err := json.Marshal(killedRecord{FormatVersion: 1, Verdict: verdictRefused, Reason: "synthetic"})
		if err != nil {
			t.Fatal(err)
		}
		if left {
			put(t, name, raw)
		}
		s := supervise(t, r, "daemon", poolEnv+"=wait", probeEnv+"=100ms")
		var got []string
		state := func() (pid int) {
			t.Helper()
			select {
			case st := <-s.states:
				got = append(got, st.Supervisor+"|"+st.Reason)
				return st.PID
			case <-time.After(60 * time.Second):
				t.Fatal("no state after", got)
				return 0
			}
		}
		state()
		state()
		kill(t, state())
		state()
		r.wantNFS("killed", nfs3StatusIO)
		s.signal(syscall.SIGHUP)
		state()
		state()
		r.ready()
		time.Sleep(500 * time.Millisecond) // the daemon was asked
		if want := []string{"starting|", "starting|", "serving|", "refusing|the daemon exited: signal: killed", "starting|", "serving|"}; !slices.Equal(got, want) {
			t.Errorf("states %q, want %q", got, want)
		}
		if n := s.count("by itself") + s.count("automatic"); n != 0 {
			t.Error(n, "lines about a restart")
		}
		if now, err := os.ReadFile(name); left != (err == nil) || left && !bytes.Equal(now, raw) {
			t.Errorf("left %t: %q, %v", left, now, err)
		}
		kill(t, s.cmd.Process.Pid)
		_ = s.ends()
		daemonGone(t, r)
	}
}

// TestRestartRepeatedCalls: what a guest gets that sends a call again because the kill took the
// answer. The duplicate cache is gone, so this is what docs/design/Restart-after-kill.md says.
func TestRestartRepeatedCalls(t *testing.T) {
	r := restartRig(t)
	s := supervise(t, r, "daemon", poolEnv+"=wait")
	pid := s.want("serving", "").PID
	g := r.guest()
	name := func(n string) []byte { return opaque(opaque(nil, g.root), []byte(n)) }
	none := make([]byte, 24)                                        // a sattr3 that sets nothing
	empty := append(be32(make([]byte, 12), 1), make([]byte, 16)...) // size 0 and nothing else, as O_TRUNC sends it
	verifier := binary.BigEndian.AppendUint64(nil, 0x6d63352d3032)  // of the exclusive CREATE
	calls := []struct {
		what          string
		proc          uint32
		args          []byte
		first, second uint32
	}{
		{"CREATE UNCHECKED", 8, append(be32(name("unchecked"), 0), none...), 0, 0},
		{"CREATE UNCHECKED, O_TRUNC", 8, append(be32(name("trunc"), 0), empty...), 0, 0},
		{"CREATE GUARDED", 8, append(be32(name("guarded"), 1), none...), 0, 17},
		{"CREATE EXCLUSIVE", 8, append(be32(name("exclusive"), 2), verifier...), 0, 0},
		{"MKDIR", 9, append(name("dir"), none...), 0, 17},
		{"REMOVE", 12, name("unchecked"), 0, 2},
	}
	for _, c := range calls {
		if st := g.status(c.proc, c.args, 30*time.Second); st != c.first {
			t.Fatalf("%s: %d, want %d", c.what, st, c.first)
		}
	}
	kill(t, pid)
	s.want("serving", "")
	for _, c := range slices.Backward(calls) { // so that REMOVE comes before the file is made anew
		if st := g.status(c.proc, c.args, 30*time.Second); st != c.second {
			t.Errorf("%s again: %d, want %d", c.what, st, c.second)
		}
	}
	if st := g.status(8, append(be32(name("exclusive"), 2), make([]byte, 8)...), 30*time.Second); st != 17 {
		t.Error("an exclusive CREATE of somebody else:", st)
	}
}

// TestRestartRecord: the refusal is kept once, and only a known file is believed.
func TestRestartRecord(t *testing.T) {
	r := newCSIRig(t)
	r.init()
	s, log := inProcess(t, r)
	s.judges, s.last, s.reason = true, fromOutside(""), "killed"
	s.last.status = 2 << 8
	s.decide(t.Context())
	s.keepNo(t.Context())
	if k := r.killedJSON(); s.start || k.Verdict != verdictRefused || !strings.Contains(k.Reason, "exit status 2") || !strings.Contains(s.reason, k.Reason) {
		t.Errorf("%+v, reason %q: %s", k, s.reason, log)
	}
	name := filepath.Join(r.file.Dir, killedFile)
	for _, text := range []string{"", "{}", `{"format_version":2,"verdict":"restarted"}`, `{"format_version":1,"verdict":"maybe"}`, `{"format_version":1,"verdict":"refused"}`} {
		put(t, name, []byte(text))
		if s.unspent() == nil || s.recall() == nil {
			t.Errorf("believed %q", text)
		}
	}
	put(t, name, []byte(`{"format_version":1,"verdict":"restarted"}`))
	if s.unspent() == nil || s.recall() != nil {
		t.Error("a restart that was made is spent, and stops no start by an operator")
	}
	s.judges = false
	put(t, name, []byte("{"))
	if err := s.recall(); err != nil {
		t.Error("read without the key:", err)
	}
}

// TestRestartProves: only an answer from the volume ends the wait of a restarted daemon. One
// that answers IO by itself, because the claim went between the two looks, is ended at once.
func TestRestartProves(t *testing.T) {
	r := newCSIRig(t)
	r.init()
	for _, c := range []struct {
		a             answer
		waits, ending bool
	}{
		{answer{err: errors.New("no answer")}, true, false},
		{answer{csi: &admin.NFSCSI{Answer: string(csihostapi.AnswerWaiting)}}, true, false},
		{answer{csi: &admin.NFSCSI{}}, true, false}, // an older daemon
		{answer{csi: &admin.NFSCSI{Answer: string(csihostapi.AnswerServing)}, err: errors.New("a disk")}, true, false},
		{answer{csi: &admin.NFSCSI{Answer: string(csihostapi.AnswerRefusing)}}, true, true},
		{answer{csi: &admin.NFSCSI{Answer: string(csihostapi.AnswerServing)}}, false, false},
	} {
		s, _ := inProcess(t, r)
		cmd := exec.Command("sleep", "60")
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		d := &child{s: s, cmd: cmd, pid: cmd.Process.Pid, ready: true, timer: time.NewTimer(time.Hour), deadline: time.Now().Add(time.Hour)}
		d.answered(t.Context(), c.a)
		if d.overdue(); d.deadline.IsZero() == c.waits || d.ending != c.ending || d.hung != "" {
			t.Errorf("%+v: deadline %v, ending %t, hung %q", c.a, d.deadline, d.ending, d.hung)
		}
		d.watch.stop()
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		s.rec.close()
	}
}

// TestRestartMemoryScore: a supervisor that the kernel is to spare when memory is short does
// not hand that on to its daemon. The scores stand in for each other here: a process may
// always raise one, but not lower it below 0.
func TestRestartMemoryScore(t *testing.T) {
	old := ownMemoryScore
	t.Cleanup(func() { ownMemoryScore = old })
	ownMemoryScore = filepath.Join(t.TempDir(), "own")
	cmd := exec.Command("sleep", "60")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _, _ = cmd.Process.Kill(), cmd.Wait() }()
	name := fmt.Sprintf("/proc/%d/oom_score_adj", cmd.Process.Pid)
	if err := os.WriteFile(name, []byte("5"), 0); err != nil {
		t.Fatal(err)
	}
	for _, c := range [][2]string{{"0", "5"}, {"3", "5"}, {"-900", "0"}} { // only the last is protected
		put(t, ownMemoryScore, []byte(c[0]+"\n"))
		err := normalMemory(cmd.Process.Pid)
		if got := strings.TrimSpace(string(get(t, name))); err != nil || got != c[1] {
			t.Errorf("own score %s: %v, the daemon has %s, want %s", c[0], err, got, c[1])
		}
	}
}
