//go:build linux

package daemoncli

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/csihostapi"
	"git.buetow.org/homelabfs/internal/csirecord"
)

const sigkilled = syscall.WaitStatus(syscall.SIGKILL)

// fromOutside is a daemon that served and was killed from outside, having written after its ready
// line what after says.
func fromOutside(after string) *ended {
	f := newFirstLine()
	f.after = []byte(after)
	close(f.ended)
	return &ended{status: sigkilled, ready: true, tells: true, output: f}
}

// TestVerdictOnTheEnd: each condition that the end itself and the daemon's words must meet.
func TestVerdictOnTheEnd(t *testing.T) {
	for _, c := range []struct {
		want   string
		change func(*ended)
	}{
		{"", func(*ended) {}},
		{"never ready", func(e *ended) { e.ready = false }},
		{"was ending it", func(e *ended) { e.ending = true }},
		{"exit status 0", func(e *ended) { e.status = 0 }},
		{"exit status 2", func(e *ended) { e.status = 2 << 8 }}, // a panic
		{"segmentation fault", func(e *ended) { e.status = syscall.WaitStatus(syscall.SIGSEGV) }},
		{"signal terminated", func(e *ended) { e.status = syscall.WaitStatus(syscall.SIGTERM) }},
		{"SIGUSR1", func(e *ended) { e.fence = "SIGUSR1" }},
		{"SIGUSR1", func(e *ended) { e.fence, e.ready = "SIGUSR1", false }},
		{"SIGUSR1", func(e *ended) { e.fence, e.ending = "SIGUSR1", true }},
		{"SIGUSR1", func(e *ended) { e.fence, e.status = "SIGUSR1", 1<<8 }},
		{"may have hung before: a disk", func(e *ended) { e.hung = "a disk" }},
		{"older version", func(e *ended) { e.tells = false }},
		{"it said: synthetic", func(e *ended) { e.output = fromOutside(`{"no_restart":"synthetic"}` + "\n").output }},
		{"not understood", func(e *ended) { e.output = fromOutside("{}\n").output }},
		{"not understood", func(e *ended) { e.output = fromOutside(`{"no_restart":"cut`).output }},
	} {
		e := fromOutside("")
		c.change(e)
		if got := e.against(); !strings.Contains(got, c.want) || (got == "") != (c.want == "") {
			t.Errorf("%q, want %q", got, c.want)
		}
	}
	e, began := fromOutside(""), time.Now()
	e.output = newFirstLine() // something else has the pipe
	if got := e.against(); !strings.Contains(got, "stays open") || time.Since(began) > 20*time.Second {
		t.Errorf("an open pipe: %q after %s", got, time.Since(began))
	}
}

// TestVerdictOnAChild: what the supervisor saw of the daemon gets into the verdict.
func TestVerdictOnAChild(t *testing.T) {
	cmd := exec.Command("sleep", "60")
	if err := errors.Join(cmd.Start(), cmd.Process.Kill()); err != nil {
		t.Fatal(err)
	}
	_ = cmd.Wait()
	for _, c := range []struct {
		want   string
		change func(*child)
	}{
		{"", func(*child) {}},
		{"", func(d *child) { d.watch.missed, d.watch.last = 1, errors.New("refused: it was just killed") }},
		{"more than one interval", func(d *child) { d.watch.missed = 2 }},
		{"it hung", func(d *child) { d.hung = "it hung" }},
		{"one operation", func(d *child) { d.sick = errors.New("one operation") }},
		{"never ready", func(d *child) { d.ready = false }},
		{"was ending it", func(d *child) { d.ending = true }},
		{"SIGUSR1", func(d *child) { d.fence = "SIGUSR1" }},
		{"older version", func(d *child) { d.s.tells = false }},
	} {
		s := &supervisor{judges: true, tells: true}
		d := &child{s: s, cmd: cmd, ready: true, output: fromOutside("").output}
		c.change(d)
		d.reaped(errors.New("signal: killed"))
		if s.last == nil {
			t.Fatal("nothing to judge")
		}
		if got := s.last.against(); !strings.Contains(got, c.want) || (got == "") != (c.want == "") {
			t.Errorf("%q, want %q", got, c.want)
		}
		s = &supervisor{}
		d.s = s
		if d.reaped(errors.New("signal: killed")); s.last != nil {
			t.Error("judged without the key")
		}
	}
}

// TestVerdictNamesTheOperator (review 2, N3): whatever the daemon was doing when SIGUSR1 came,
// killed.json names it.
func TestVerdictNamesTheOperator(t *testing.T) {
	r := newCSIRig(t)
	r.init()
	const failed, ended, late = "SIGUSR1 had failed the volume for good", "SIGUSR1 ended the automatic restart", "; SIGUSR1 came meanwhile"
	for _, c := range []struct {
		what, want                   string
		ready, ending, restart, then bool // then: it was ended after the signal
	}{
		{"serving", failed, true, false, false, false},
		{"serving, then ended", failed, true, false, false, true},
		{"restarted, never ready", ended, false, false, true, false},
		{"restarted, ready, not proven", ended, true, false, true, false},
		{"restarted, never ready, already being ended", "it was never ready" + late, false, true, true, false},
		{"restarted, ready, already being ended", "this supervisor was ending it" + late, true, true, true, false},
		{"starting for an operator, never ready", "it was never ready" + late, false, false, false, true},
		{"already being ended for an operator", "this supervisor was ending it" + late, true, true, false, false},
	} {
		s, _ := inProcess(t, r)
		s.judges, s.tells = true, true
		d := sleeping(t, s)
		d.ready, d.ending, d.output = c.ready, c.ending, fromOutside("").output
		if !c.restart {
			d.deadline = time.Time{}
		}
		d.signal(t.Context(), syscall.SIGUSR1)
		d.ending = d.ending || c.then
		_ = d.cmd.Process.Kill()
		d.reaped(errors.Join(errors.New("ended"), d.cmd.Wait()))
		s.decide(t.Context())
		s.keepNo(t.Context())
		if k := r.killedJSON(); s.start || k.Verdict != verdictRefused || k.Reason != c.want {
			t.Errorf("%s: start %t, %+v, want %q", c.what, s.start, k, c.want)
		}
		s.rec.close()
	}
}

// TestVerdictOneStage: only one complete stage without the mark.
func TestVerdictOneStage(t *testing.T) {
	good := csirecord.Stage{Generation: 7, State: csirecord.Staged}
	marked := good
	marked.Refused = true
	for _, c := range []struct {
		want   string
		stages []csirecord.Stage
	}{{"", []csirecord.Stage{good}}, {"no stage", nil}, {"2 stages", []csirecord.Stage{good, good}}, {"marked", []csirecord.Stage{marked}},
		{"stage 7 is", []csirecord.Stage{{Generation: 7, State: csirecord.Closing}}}, {"stage 7 is", []csirecord.Stage{{Generation: 7, State: csirecord.Releasing}}},
		{"stage 7 is", []csirecord.Stage{{Generation: 7, State: csirecord.Claiming}}}} {
		if err := oneStage(c.stages); (err == nil) != (c.want == "") || err != nil && !strings.Contains(err.Error(), c.want) {
			t.Errorf("%v, want %q", err, c.want)
		}
	}
}

// pool says what the volume is on.
func pool(t *testing.T, mode string, err error) {
	t.Helper()
	old := supervisePool
	supervisePool = func(context.Context, string) (string, string, error) { return "lab", mode, err }
	t.Cleanup(func() { supervisePool = old })
}

// TestVerdictLooks: everything else that has to hold, against real records and a real check of
// the configuration. Each verdict is one line, and only a yes writes, the evidence alone.
func TestVerdictLooks(t *testing.T) {
	r := newCSIRig(t)
	r.init()
	r.c.NFSRestartAfterKill = true
	writeAllOrigin(t, r.config, r.c)
	pool(t, "wait", nil)
	judge := func(what, want string, prepare func(*supervisor)) {
		t.Helper()
		before := verdictTree(t, r.file.Dir)
		s, log := inProcess(t, r)
		defer s.rec.close()
		s.startedAs(t)
		s.last = fromOutside("")
		if prepare != nil {
			prepare(s)
		}
		s.decide(t.Context())
		s.decide(t.Context())
		text, expect := log.String(), restartNow[:len("restarting the daemon by itself")]
		if want != "" {
			expect = noRestartNow
		}
		if strings.Count(text, "restarting the daemon by itself") != 1 || !strings.Contains(text, expect) || !strings.Contains(text, want) || s.start != (want == "") {
			t.Errorf("%s: %s, want %s because of %q", what, text, expect, want)
		}
		if want == "" {
			if k := r.killedJSON(); k.Verdict != verdictRestarted || k.Stage == 0 {
				t.Errorf("%s: evidence %+v", what, k)
			}
			if err := os.Remove(filepath.Join(r.file.Dir, killedFile)); err != nil {
				t.Fatal(err)
			}
		}
		if after := verdictTree(t, r.file.Dir); after != before {
			t.Errorf("%s: the verdict changed the directory", what)
		}
	}
	judge("no stage", "no guest waits", nil)
	_, stop := startNFSServe(t, r.config)
	r.stage()
	judge("the volume is open", errVolumeHeld.Error(), nil)
	if err := stop(); err != nil {
		t.Fatal(err)
	}
	judge("all well", "", nil)
	judge("IO because of the claim", "got IO", func(s *supervisor) { s.claimIO = 1 })
	judge("another directory", "another records directory", func(s *supervisor) { s.elsewhere = true })
	own := r.claims
	r.claims.SetAvailable(false)
	judge("claim store down", "the claim", nil)
	r.claims.SetAvailable(true)
	r.claims = r.othersClaim()
	judge("claimed by another", "r1", nil)
	r.claims = csirecord.NewMemoryClaims(csiTestCluster)
	judge("no claim", csirecord.ErrNoClaim.Error(), nil)
	r.claims = own
	for _, c := range []struct {
		mode string
		err  error
		want string
	}{{"continue", nil, "failmode=continue"}, {"panic", nil, "failmode=panic"}, {"", errors.New("not on ZFS"), "not on ZFS"}} {
		pool(t, c.mode, c.err)
		judge("pool "+c.mode, c.want, nil)
	}
	pool(t, "wait", nil)
	for ms, want := range map[int64]string{120000: "", 120001: "nfs_ready_timeout_ms"} {
		c := r.c
		c.NFSReadyTimeoutMS = ms
		writeAllOrigin(t, r.config, c)
		judge("ready limit", want, nil)
	}
	writeAllOrigin(t, r.config, r.c)
	if err := os.Chmod(r.file.EtcdKey, 0o640); err != nil {
		t.Fatal(err)
	}
	judge("a key that others can read", "etcd_key", nil)
}

// verdictTree is every name and content below dir. The supervisor's own lock file is empty.
func verdictTree(t *testing.T, dir string) string {
	t.Helper()
	var out strings.Builder
	for _, e := range listing(t, dir) {
		name := filepath.Join(dir, e)
		st, err := os.Lstat(name)
		if err != nil {
			t.Fatal(err)
		}
		if e != superviseLock && st.Mode().IsRegular() {
			out.WriteString(e + "=" + string(get(t, name)) + "\n")
		}
	}
	return out.String()
}

// TestVerdictWithoutAnswering: where this supervisor cannot answer, because another process has
// the volume, the kill still gets its one line, and no look delays the retries.
func TestVerdictWithoutAnswering(t *testing.T) {
	r := newCSIRig(t)
	r.init()
	s, log := inProcess(t, r)
	local, err := openLocal(t.Context(), r.c)
	if err != nil {
		t.Fatal(err)
	}
	s.startedAs(t)
	s.last = fromOutside("")
	s.decide(t.Context())
	f := &refusal{s: s, cancel: func() {}}
	for range 3 {
		f.listen(t.Context())
	}
	if text := log.String(); f.done != nil || strings.Count(text, `msg="`+noRestartNow) != 1 || s.last != nil || s.start || r.killedJSON().Verdict != verdictRefused {
		t.Error(text)
	}
	if err := local.close(); err != nil {
		t.Fatal(err)
	}
}

// TestVerdictKnowsTheLastWord: what a daemon wrote right before a SIGKILL is always there.
func TestVerdictKnowsTheLastWord(t *testing.T) {
	r := fakeRig(t, true)
	s, _ := inProcess(t, r)
	old := superviseChild
	t.Cleanup(func() { superviseChild = old })
	superviseChild = func(config string) (*exec.Cmd, error) {
		cmd := exec.Command(os.Args[0], "-test.run=^TestSuperviseHelper$")
		cmd.Env = append(os.Environ(), roleEnv+"=fake", fakeEnv+"=told", configEnv+"="+config)
		return cmd, nil
	}
	for i := range 100 {
		cmd, first, err := s.launch(false)
		if err != nil {
			t.Fatal(err)
		}
		_ = cmd.Wait()
		e := fromOutside("")
		e.output = first
		e.status, _ = cmd.ProcessState.Sys().(syscall.WaitStatus)
		if got := e.against(); got != "it said: synthetic" {
			t.Fatalf("%d: %q", i, got)
		}
	}
}

// count is how often the log holds text.
func (s *supervised) count(text string) int { return strings.Count(string(get(s.t, s.log)), text) }

// TestSuperviseVerdict: real daemons are killed under a stage, and the log has one verdict for
// each kill. Where it is a no, the guest gets IO and no daemon is started.
func TestSuperviseVerdict(t *testing.T) {
	r := etcdRig(t)
	r.c.NFSRestartAfterKill = true
	writeAllOrigin(t, r.config, r.c)
	s := supervise(t, r, "daemon", poolEnv+"=wait", probeEnv+"="+restartProbe)
	pid := s.want("serving", "").PID
	r.stage()
	g := r.guest()
	g.want("staged", 0)
	files := listing(t, r.file.Dir)
	killed := func(what string, yes, not int) {
		t.Helper()
		kill(t, pid)
		g.want(what, nfs3StatusIO)
		s.want("refusing", "killed")
		reminded := s.count("still not served")
		s.logged("still not served", reminded+3)
		if a, b := s.count(`"restarting the daemon by itself`), s.count(`"`+noRestartNow); a != yes || b != not {
			t.Fatalf("%s: %d times yes, %d times no", what, a, b)
		}
		g.want(what, nfs3StatusIO)
	}
	again := func() {
		t.Helper()
		s.signal(syscall.SIGHUP)
		pid = s.want("serving", "").PID
		g.want("the operator's restart", 0)
	}
	kill(t, pid)
	pid = s.want("serving", "").PID
	g.want("restarted by itself", 0)
	killed("killed again", 1, 1)
	left := slices.DeleteFunc(listing(t, r.file.Dir), func(e string) bool { return e == killedFile })
	if strings.Join(left, " ") != strings.Join(files, " ") {
		t.Error("files", left, "before", files)
	}
	again()
	s.logged(armed, 1)
	if err := syscall.Kill(pid, syscall.SIGUSR1); err != nil { // not through the supervisor
		t.Fatal(err)
	}
	for deadline := time.Now().Add(30 * time.Second); r.status().Reason != csihostapi.ReasonBlocked; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("never blocked")
		}
	}
	killed("blocked, then killed", 1, 2)
	s.logged("it said: the volume is blocked: watchdog", 1)
	again()
	if err := syscall.Kill(pid, syscall.SIGQUIT); err != nil { // Go dumps and exits with 2
		t.Fatal(err)
	}
	s.want("refusing", "exit status 2")
	s.logged("it was not killed from outside: exit status 2", 1)
}

// TestSuperviseVerdictOff: without the key there is no verdict, and the daemon's ready line has
// nothing new.
func TestSuperviseVerdictOff(t *testing.T) {
	r := fakeRig(t, true)
	s := supervise(t, r, "fake", poolEnv+"=wait")
	kill(t, s.want("serving", "").PID)
	s.want("refusing", "killed")
	s.logged("still not served", 3)
	if s.count("by itself") != 0 {
		t.Error("a verdict without the key")
	}
}

// TestSuperviseVerdictOpenPipe: a process that inherited the daemon's output keeps the pipe
// open. The guest gets IO once the supervisor has waited supervisePipe for its end.
func TestSuperviseVerdictOpenPipe(t *testing.T) {
	r := fakeRig(t, true)
	r.c.NFSRestartAfterKill = true
	writeAllOrigin(t, r.config, r.c)
	s := supervise(t, r, "fake", fakeEnv+"=heir", poolEnv+"=wait")
	pid := s.want("serving", "").PID
	for deadline := time.Now().Add(30 * time.Second); !slices.Contains(listing(t, r.file.Dir), "printed"); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("fixture: the daemon left no other process")
		}
	}
	kill(t, pid)
	begun := time.Now()
	s.want("refusing", "its output stays open")
	// supervisePipe is a second, and the other process has the pipe for 40: a loaded machine has the rest.
	if d := time.Since(begun); d > 20*time.Second {
		t.Error("IO after", d)
	}
	r.wantNFS("an open pipe", nfs3StatusIO)
	s.logged("its output stays open", 1)
}
