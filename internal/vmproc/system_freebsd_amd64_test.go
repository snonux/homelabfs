package vmproc

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

// TestRealTable reads the running kernel: this process, a child while it lives, and
// the child after it was reaped. It needs no VM and no privilege. It skips where
// processes are hidden, unless HOMELABFS_VMPROC_LAB is set: then that is a failure.
func TestRealTable(t *testing.T) {
	o, err := New("no-such-vm", testClient)
	if err != nil {
		t.Fatal(err)
	}
	if err := visible(); err != nil {
		if os.Getenv("HOMELABFS_VMPROC_LAB") != "" {
			t.Fatal("on the lab this must run, not skip:", err)
		}
		t.Skip(err)
	}
	name := func(pid int) string {
		t.Helper()
		table, err := o.look(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		p, ok := table.pids[pid]
		if !ok {
			t.Fatal("not in the table:", pid)
		}
		return launch{vm: o.vm, host: table.host, init: table.init, pid: pid, started: p.started}.String()
	}
	ended := func(launch string) bool {
		t.Helper()
		over, err := o.Ended(t.Context(), launch)
		if err != nil {
			t.Fatal(err)
		}
		return over
	}
	if me := name(os.Getpid()); ended(me) || name(os.Getpid()) != me {
		t.Fatal("this process:", me)
	}
	child := exec.Command("/bin/sleep", "60")
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	run := name(child.Process.Pid)
	if ended(run) {
		t.Error("the child runs")
	}
	if title, err := o.sys.title(child.Process.Pid); err != nil || !strings.Contains(title, "sleep\x0060") {
		t.Errorf("title %q %v", title, err)
	}
	if err := child.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = child.Wait()
	if !ended(run) {
		t.Error("the child was reaped")
	}
}
