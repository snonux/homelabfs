package daemoncli

import (
	"bufio"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/testport"
)

// labRig runs the roles of TestGuestVMLab as processes, as guest-vm-host.sh does on f3.
type labRig struct {
	t    *testing.T
	base string
	env  []string
}

func newLabRig(t *testing.T) *labRig {
	r := &labRig{t: t, base: filepath.Join(shortBase(t), "lab")}
	vm := filepath.Join(filepath.Dir(r.base), "vm")
	r.env = append(os.Environ(), "HOMELABFS_LAB_DIR="+r.base, "HOMELABFS_LAB_FAKE_VM="+vm,
		"HOMELABFS_LAB_LISTEN=127.0.0.2", "HOMELABFS_LAB_CLIENT=127.0.0.1", "HOMELABFS_LAB_VM=guest",
		"HOMELABFS_LAB_PORT="+itoa(testport.Reserve(t)), "HOMELABFS_LAB_API_PORT="+itoa(testport.Reserve(t)),
		"HOMELABFS_LAB_ETCD_PORT="+itoa(testport.Reserve(t)), "HOMELABFS_LAB_PEER_PORT="+itoa(testport.Reserve(t)))
	r.runs("run-1")
	return r
}

// runs lets the made-up VM have one more launch. Every earlier one has ended.
func (r *labRig) runs(launch string) {
	r.t.Helper()
	f, err := os.OpenFile(filepath.Join(filepath.Dir(r.base), "vm"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		r.t.Fatal(err)
	}
	if _, err := f.WriteString(launch + "\n"); err != nil || f.Close() != nil {
		r.t.Fatal("cannot write the made-up VM", err)
	}
}

func (r *labRig) command(role string, env ...string) *exec.Cmd {
	r.t.Helper()
	bin, err := os.Executable()
	if err != nil {
		r.t.Fatal(err)
	}
	c := exec.CommandContext(r.t.Context(), bin, "-test.run=^TestGuestVMLab$", "-test.v")
	c.Env = append(append(r.env[:len(r.env):len(r.env)], "HOMELABFS_LAB_ROLE="+role), env...)
	return c
}

// once runs a role to its end and returns what it said.
func (r *labRig) once(role string, env ...string) (said labSaid) {
	r.t.Helper()
	out, err := r.command(role, env...).CombinedOutput()
	if err != nil {
		r.t.Fatalf("%s: %v\n%s", role, err, out)
	}
	for line := range strings.Lines(string(out)) {
		if raw, ok := strings.CutPrefix(line, labPrefix); ok {
			if err := json.Unmarshal([]byte(raw), &said); err != nil {
				r.t.Fatal(err)
			}
			return said
		}
	}
	r.t.Fatalf("%s said nothing:\n%s", role, out)
	return said
}

// start runs a role until kill, and returns when it says that it is ready.
func (r *labRig) start(role string, env ...string) (kill func()) {
	r.t.Helper()
	c := r.command(role, env...)
	c.Stderr = os.Stderr
	out, err := c.StdoutPipe()
	if err != nil {
		r.t.Fatal(err)
	}
	if err := c.Start(); err != nil {
		r.t.Fatal(err)
	}
	ready := make(chan bool, 1)
	go func() {
		for s := bufio.NewScanner(out); s.Scan(); {
			if strings.HasPrefix(s.Text(), labPrefix) {
				ready <- true
			}
		}
		close(ready)
	}()
	if !<-ready {
		r.t.Fatal(role, "ended before it was ready:", c.Wait())
	}
	done := false
	kill = func() {
		if !done {
			done = true
			_ = c.Process.Kill()
			_ = c.Wait()
		}
	}
	r.t.Cleanup(kill)
	return kill
}

func (r *labRig) until(what string, ok func(labSaid) bool) (said labSaid) {
	r.t.Helper()
	for deadline := time.Now().Add(60 * time.Second); ; time.Sleep(100 * time.Millisecond) {
		if said = r.once("records"); ok(said) {
			return said
		}
		if time.Now().After(deadline) {
			r.t.Fatalf("never %s: %+v", what, said)
		}
	}
}

func (r *labRig) wantProbe(what string, status uint32) {
	r.t.Helper()
	if said := r.once("probe"); said.NFS == nil || *said.NFS != status {
		r.t.Fatalf("%s: %+v, want %d", what, said, status)
	}
}

// TestGuestVMLabRehearsal is `install`, `guest-end` and the part after Rocky's return in
// docs/lab/Guest-vm-window.md, with a made-up VM: the claim store is down while the
// guest's end is decided, so that end cannot complete, and the daemon is killed right
// there. The next daemon finishes it.
func TestGuestVMLabRehearsal(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("needs root: the real client of the host API, which asks for the stage, takes a source port below 1024")
	}
	r := newLabRig(t)
	r.once("prepare")
	stopEtcd := r.start("etcd")
	kill := r.start("serve")
	r.once("claim")
	r.wantProbe("not staged", nfs3StatusIO)
	first := r.once("stage", "HOMELABFS_LAB_BOOT="+uuidN(61).String())
	r.wantProbe("staged", 0)

	stopEtcd()
	r.runs("run-2")
	r.until("in the middle of the end", func(s labSaid) bool { return s.State == "releasing" && s.End == "rebooted" })
	kill()
	r.start("etcd")
	r.start("serve", "HOMELABFS_LAB_AFTER_KILL=1")
	ended := r.until("ended", func(s labSaid) bool { return s.State == "" })
	if ended.Claim == nil || ended.Claim.Stage != 0 || ended.Claim.Unproven != 1 {
		t.Fatalf("after the end %+v", ended)
	}
	r.wantProbe("the old boot's stage is over", nfs3StatusIO)

	second := r.once("stage", "HOMELABFS_LAB_BOOT="+uuidN(62).String())
	r.wantProbe("the new boot", 0)
	last := r.once("records")
	if second.Stage <= first.Stage || last.Claim == nil || last.Claim.Stage != second.Stage || last.Claim.Unproven != 1 || last.Boot != uuidN(62).String() {
		t.Fatalf("first %+v, second %+v, records %+v", first, second, last)
	}
}
