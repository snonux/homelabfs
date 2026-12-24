package sshexec

import (
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// What vm-bhyve 1.7.5 shows in the process table between "vm start" and the end
// of the guest. None of it lets an observation deny a replacement, also when
// "vm list" says Stopped and there is no vmm context: a guard killed after its
// start cannot lead to a proof that the guest is gone.
func TestALateStartIsNeverAPositiveObservation(t *testing.T) {
	for name, line := range map[string]string{
		"vm start":        "/bin/sh /usr/local/sbin/vm start hfs-test0",
		"vm _run":         "/bin/sh /usr/local/sbin/vm _run hfs-test0 ",
		"vm _run -f":      "/bin/sh /usr/local/sbin/vm _run -f hfs-test0 ",
		"bhyveload":       "bhyveload -c /dev/nmdm-hfs-test0.1A -m 2G -e autoboot_delay=3 -d /zroot/bhyve/homelabfs-lab/hfs-test0/disk0.img hfs-test0",
		"bhyve":           "bhyve: hfs-test0 (bhyve)",
		"bhyve by name":   "bhyve -c 2 -m 2G -AHPw -U " + vmUUID + " -s 0,hostbridge hfs-test0",
		"the guard":       "/var/db/homelabfs-fence/bin/hfs-fence launch -store /var/db/homelabfs-fence -copy /var/db/homelabfs-fence-copy -name hfs-test0",
		"guard in a doas": "doas -n /var/db/homelabfs-fence/bin/hfs-fence launch -name hfs-test0",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h := newHost(t)
			g := h.armed()
			if err := h.client.stop(t.Context(), rpc, g, request, 1); err != nil {
				t.Fatal(err)
			}
			if o, err := h.settled(g); err != nil || !o.positive() {
				t.Fatalf("without a late start: %+v %v", o, err)
			}
			h.put("processes", " 5000 "+line+"\n")
			if o, err := h.client.observe(t.Context(), rpc, g); err == nil && o.positive() {
				t.Errorf("positive beside %q: %+v", line, o)
			}
		})
	}
}

// One grant started twice: the helper keeps the first process as the launch. It
// neither arms the second under the same identity nor calls the launch ended
// while the second runs.
func TestOneIdentityStartedTwiceIsNotAttested(t *testing.T) {
	t.Parallel()
	h := newHost(t)
	g := h.armed()
	if err := h.client.stop(t.Context(), rpc, g, request, 1); err != nil {
		t.Fatal(err)
	}
	if o, err := h.settled(g); err != nil || !o.positive() {
		t.Fatalf("after the first: %+v %v", o, err)
	}
	h.put("vms/hfs-test0", "hfslab bhyveload 2 2G - No Running (5000)")
	h.put("vmm/hfs-test0", "")
	h.put("processes", " 5000 bhyve: hfs-test0 (bhyve)\n")
	if o, err := h.client.observe(t.Context(), rpc, g); err == nil && o.positive() {
		t.Errorf("positive while the second runs: %+v", o)
	}
	second := g
	second.PID = "5000"
	if err := h.client.arm(t.Context(), rpc, second); err == nil {
		t.Error("the second process was armed under the same identity")
	}
	if err := h.client.stop(t.Context(), rpc, second, request, 2); err == nil {
		t.Error("the second process was stopped as the first")
	}
}

// N2 of REVIEW-mb5-1.md. A guard killed after its "vm start" leaves processes
// that have no bhyve and no run.lock yet, so vm list says Stopped. The look names
// each of them, and a leftover vmm context; only the asking process is left out.
func TestTheLookSeesALateStart(t *testing.T) {
	t.Parallel()
	h := newHost(t)
	l := h.local()
	h.put("vms/hfs-test0", stoppedRow)
	h.put("exit", "1") // the bhyve of the fixture is gone
	h.remove("vmm/hfs-test0")
	own := strconv.Itoa(os.Getpid())
	for line, want := range map[string][]string{
		"": nil,
		" 5000 /bin/sh /usr/local/sbin/vm start hfs-test0\n":                                                            {"5000"},
		" 5000 /bin/sh /usr/local/sbin/vm _run hfs-test0 \n":                                                            {"5000"},
		" 5000 /bin/sh /usr/local/sbin/vm _run hfs-test1 \n":                                                            nil,
		" 5000 bhyveload -c /dev/nmdm-hfs-test0.1A -m 2G -d /zroot/bhyve/homelabfs-lab/hfs-test0/disk0.img hfs-test0\n": {"5000"},
		// Go's child between fork and exec, a second guard, and a wrapper.
		" 5000 /var/db/homelabfs-fence/bin/hfs-fence launch -name hfs-test0\n 5001 doas hfs-fence launch -name hfs-test0\n": {"5000", "5001"},
		" " + own + " /var/db/homelabfs-fence/bin/hfs-fence launch -name hfs-test0\n":                                       nil,
	} {
		h.put("processes", line)
		if f, err := l.Look("hfs-test0"); err != nil || !f.Stopped || f.Context || !slices.Equal(f.Others, want) {
			t.Errorf("%q: %+v %v, want %v", line, f, err, want)
		}
	}
	h.put("processes", "")
	h.put("vmm/hfs-test0", "")
	if f, err := l.Look("hfs-test0"); err != nil || !f.Context || f.Others != nil {
		t.Errorf("leftover context: %+v %v", f, err)
	}
	h.put("ps-fails", "")
	if f, err := l.Look("hfs-test0"); err == nil {
		t.Errorf("no process table: %+v", f)
	}
}

// N3 of REVIEW-mb5-1.md. No signal but SIGKILL ends the guard, which would free
// its locks; ^\ (SIGQUIT) did. SIGSTOP and the signals 32 to 34 are left out: the
// first keeps the locks, the others belong to Linux's C libraries.
func TestNoSignalEndsTheGuard(t *testing.T) {
	if os.Getenv("HFS_GUARD_CHILD") != "" {
		catching(func() {
			_, _ = os.Stdout.WriteString("ready\n")
			time.Sleep(time.Minute)
		})
		return
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestNoSignalEndsTheGuard$") //nolint:gosec // this test
	cmd.Env = append(os.Environ(), "HFS_GUARD_CHILD=1")
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	b := make([]byte, 6)
	if n, err := out.Read(b); err != nil || !strings.HasPrefix(string(b[:n]), "ready") {
		t.Fatalf("child: %q %v", b[:n], err)
	}
	ended := make(chan struct{})
	go func() { _ = cmd.Wait(); close(ended) }()
	sent := 0
	for s := syscall.Signal(1); s < 65; s++ {
		if s == syscall.SIGKILL || s == syscall.SIGSTOP || s >= 32 && s <= 34 {
			continue
		}
		if err := cmd.Process.Signal(s); err != nil {
			t.Fatalf("%v: %v", s, err)
		}
		sent++
		wait := 30 * time.Millisecond
		if s == syscall.SIGQUIT || s == 64 {
			wait = time.Second // a dump of all goroutines takes its time
		}
		select {
		case <-ended:
			t.Fatalf("%v (%d) ended the guard: %v", s, s, cmd.ProcessState)
		case <-time.After(wait):
		}
	}
	_ = cmd.Process.Kill()
	<-ended
	if w := cmd.ProcessState.Sys().(syscall.WaitStatus); sent != 59 || w.Signal() != syscall.SIGKILL {
		t.Errorf("%d signals, then %v", sent, cmd.ProcessState)
	}
}
