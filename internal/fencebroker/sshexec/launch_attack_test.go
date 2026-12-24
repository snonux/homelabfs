package sshexec

import (
	"os"
	"os/exec"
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

// KNOWN GAP (REVIEW-mb5-1.md, N2). The guard's look before the start does not
// ask for processes: beside a "vm _run" that has no bhyve and no run.lock yet,
// left by a killed guard, it says Stopped, and a second start would follow. If
// inspect refuses this one day, this test has to want that.
func TestKnownGapTheLookDoesNotSeeALateStart(t *testing.T) {
	t.Parallel()
	h := newHost(t)
	l := h.local()
	h.put("vms/hfs-test0", stoppedRow)
	h.remove("vmm/hfs-test0")
	h.put("processes", " 5000 /bin/sh /usr/local/sbin/vm _run hfs-test0 \n")
	if f, err := l.Look("hfs-test0"); err != nil || !f.Stopped {
		t.Errorf("the gap is closed: %+v %v", f, err)
	}
}

// Of the signals that a terminal sends, ^\ (SIGQUIT) is not caught: it ends the
// guard and frees its locks. KNOWN GAP (REVIEW-mb5-1.md, N3).
func TestKnownGapSIGQUITEndsTheGuard(t *testing.T) {
	if os.Getenv("HFS_GUARD_CHILD") != "" {
		catching(func() {
			_, _ = os.Stdout.WriteString("ready\n")
			time.Sleep(20 * time.Second)
		})
		return
	}
	for _, c := range []struct {
		signal syscall.Signal
		ends   bool
	}{{syscall.SIGINT, false}, {syscall.SIGTERM, false}, {syscall.SIGHUP, false}, {syscall.SIGQUIT, true}} {
		cmd := exec.Command(os.Args[0], "-test.run=^TestKnownGapSIGQUITEndsTheGuard$") //nolint:gosec // this test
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
		if err := cmd.Process.Signal(c.signal); err != nil {
			t.Fatal(err)
		}
		wait := time.Second
		if c.ends {
			wait = 15 * time.Second
		}
		got := false
		select {
		case <-ended:
			got = true
		case <-time.After(wait):
			_ = cmd.Process.Kill()
			<-ended
		}
		if got != c.ends {
			t.Errorf("%v ended the guard: %v, want %v", c.signal, got, c.ends)
		}
	}
}
