//go:build linux

package daemoncli

import (
	"bufio"
	"io"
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

// The attacks of the review of tr3: the name of the supervisor's program, and SIGHUP without one.

// programAfter starts the program name as a supervisor that knows its own name, lets change happen
// and gives the program that it would start as a daemon then.
func programAfter(t *testing.T, name string, change func()) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), name, "-test.run=^TestSuperviseReplacedProgram$")
	cmd.Env = append(os.Environ(), replacedEnv+"=1")
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	lines := bufio.NewReader(out)
	if line, err := lines.ReadString('\n'); err != nil || line != "started\n" {
		t.Fatalf("%q, %v", line, err)
	}
	change()
	if _, err := io.WriteString(in, "\n"); err != nil {
		t.Fatal(err)
	}
	rest, _ := io.ReadAll(lines)
	if err := cmd.Wait(); err != nil {
		t.Fatalf("%v: %s", err, rest)
	}
	for line := range strings.Lines(string(rest)) {
		if path, ok := strings.CutPrefix(line, "child "); ok {
			return strings.TrimSpace(path)
		}
	}
	t.Fatalf("no child: %s", rest)
	return ""
}

func realDir(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

func noErr(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// TestReviewTr3BackupOfProgram: the old program is kept under another name, as `install -b` or an
// operator does. Linux then gives the running file's new name, so asking late starts the old
// version. This needs no FreeBSD.
func TestReviewTr3BackupOfProgram(t *testing.T) {
	name := filepath.Join(realDir(t), "homelabfs")
	copyProgram(t, name)
	got := programAfter(t, name, func() {
		noErr(t, os.Rename(name, name+".old"))
		copyProgram(t, name)
	})
	if got != name {
		t.Errorf("SIGHUP starts %s, not the %s that is installed now", got, name)
	}
}

// TestReviewTr3LinkedProgram shows a limit: the name is that of the file behind a symlink. If
// versions are switched by the link, SIGHUP starts the old version again, not what the link names.
func TestReviewTr3LinkedProgram(t *testing.T) {
	dir := realDir(t)
	link := filepath.Join(dir, "homelabfs")
	for _, version := range []string{"one", "two"} {
		noErr(t, os.Mkdir(filepath.Join(dir, version), 0o700))
	}
	one := filepath.Join(dir, "one", "homelabfs")
	copyProgram(t, one)
	noErr(t, os.Symlink("one/homelabfs", link))
	got := programAfter(t, link, func() {
		copyProgram(t, filepath.Join(dir, "two", "homelabfs"))
		noErr(t, os.Symlink("two/homelabfs", link+".next"))
		noErr(t, os.Rename(link+".next", link))
	})
	if got != one {
		t.Errorf("SIGHUP starts %s, want %s", got, one)
	}
}

// useProgram makes name the program of every daemon.
func useProgram(t *testing.T, name string) {
	t.Helper()
	old := superviseChild
	t.Cleanup(func() { superviseChild = old })
	superviseChild = func(string) (*exec.Cmd, error) { return exec.Command(name), nil }
}

// TestReviewTr3RefusedHUPTakesOverNothing: a SIGHUP that is refused, since the program is gone, is no
// operator's word for the program that comes later under the same name. After a kill the automatic
// restart must not start that one, but may start the old one if it is back.
func TestReviewTr3RefusedHUPTakesOverNothing(t *testing.T) {
	r := keyOnRig(t)
	s, log := inProcess(t, r)
	name := filepath.Join(t.TempDir(), "homelabfs")
	useProgram(t, name)
	copyProgram(t, name)
	s.startedAs(t)
	begun := s.begun
	d := sleeping(t, s)
	d.deadline = time.Time{}

	noErr(t, os.Rename(name, name+".away"))
	d.signal(t.Context(), syscall.SIGHUP)
	if d.ending || d.restart || s.asked || !strings.Contains(log.String(), "not restarted") {
		t.Fatalf("ending %t, restart %t, asked %t: %s", d.ending, d.restart, s.asked, log)
	}
	if err := s.asStarted(begun); err == nil {
		t.Error("the program is gone, and the automatic restart is allowed")
	}
	copyProgram(t, name)
	if err := s.asStarted(begun); err == nil || !strings.Contains(err.Error(), "only SIGHUP starts another version") {
		t.Errorf("the automatic restart takes over another program: %v", err)
	}
	noErr(t, os.Rename(name+".away", name))
	if err := s.asStarted(begun); err != nil {
		t.Error("the same program is back:", err)
	}
}

// TestReviewTr3HUPLookHangs: the look at the program on SIGHUP hangs for good. The daemon that serves
// stays, the loop is free again after the bound, and a second SIGHUP does not wait at all. If the
// daemon ends then, refuse-all answers although the look still has the slot. For -race too.
func TestReviewTr3HUPLookHangs(t *testing.T) {
	oldStat, oldCheck := statProgram, superviseCheck
	r := newCSIRig(t)
	r.init()
	s, log := inProcess(t, r)
	useProgram(t, "/bin/sleep")
	var open atomic.Bool
	hung, release := make(chan struct{}), make(chan struct{})
	first := sync.OnceFunc(func() { close(hung) })
	free := sync.OnceFunc(func() { open.Store(true); close(release) })
	statProgram = func(name string) (os.FileInfo, error) {
		if !open.Load() {
			first()
			<-release
		}
		return os.Stat(name)
	}
	t.Cleanup(func() {
		free()
		lookEnds(t, s)
		statProgram, superviseCheck = oldStat, oldCheck
	})
	d := sleeping(t, s)
	d.deadline = time.Time{}
	superviseCheck = 5 * time.Second // the rest of the check must be done by then
	hup := func(why string) time.Duration {
		t.Helper()
		log.Reset()
		begun := time.Now()
		d.signal(t.Context(), syscall.SIGHUP)
		if d.ending || !strings.Contains(log.String(), why) {
			t.Errorf("ending %t: %s", d.ending, log)
		}
		return time.Since(begun)
	}
	hup("did not finish")
	select {
	case <-hung:
	default:
		t.Fatal("fixture: it was not the look at the program that hung")
	}
	if took := hup("still hangs"); took >= superviseCheck {
		t.Errorf("the second SIGHUP waits %s as well", took)
	}
	if err := syscall.Kill(d.pid, 0); err != nil {
		t.Error("the daemon that served:", err)
	}

	sigs, stopped := make(chan os.Signal), make(chan struct{})
	s.sigs, s.reason = sigs, "killed"
	h := &hangingLooks{states: make(chan superviseState, 256)}
	h.open.Store(true)
	s.output = h
	go func() { defer close(stopped); s.refuse(t.Context()) }()
	h.want(t, "refusing")
	r.wantNFS("the look still hangs", nfs3StatusIO)
	sendAll(t, sigs, syscall.SIGHUP, syscall.SIGUSR1)
	r.wantNFS("after SIGHUP", nfs3StatusIO)
	sendAll(t, sigs, syscall.SIGTERM)
	within1m(t, "the stop is not carried out", stopped)
}

// TestReviewTr3BrokenProgram shows what the look before SIGHUP does not see: a file that is
// executable by its mode alone. The daemon that serves is ended for it. The supervisor must then say
// why nothing was started, and not try again.
func TestReviewTr3BrokenProgram(t *testing.T) {
	self, err := os.Executable()
	noErr(t, err)
	f, err := os.Open(self)
	noErr(t, err)
	head := make([]byte, 4096)
	_, err = io.ReadFull(f, head)
	noErr(t, err)
	noErr(t, f.Close())
	r := newCSIRig(t)
	r.init()
	s, _ := inProcess(t, r)
	name := filepath.Join(t.TempDir(), "homelabfs")
	useProgram(t, name)
	for what, raw := range map[string][]byte{"empty": nil, "of another system": []byte("\x7fELF\x01"), "a script without its shell": []byte("#!/no/such/shell\n"), "cut": head[:100]} {
		put(t, name, raw)
		noErr(t, os.Chmod(name, 0o700))
		if err := canStart(s.config); err != nil {
			t.Errorf("%s: seen now, so say so in this test: %v", what, err)
		}
		s.start = true
		s.serve(t.Context())
		if s.start || !strings.Contains(s.reason, "the daemon was not started") {
			t.Errorf("%s: start %t, %s", what, s.start, s.reason)
		}
	}
}
