package smokeadapter

import (
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// Mounts of the guest that are not the run's: another server's, the same server's on
// another port at a longer name, and a pod's.
const productionMounts = "70 22 0:61 / /data/nfs rw,relatime shared:9 - nfs 192.0.2.7:/export rw,vers=3,hard,addr=192.0.2.7\n" +
	"71 22 0:62 / /mnt/hfs-smoke-run-f0-old rw,relatime - nfs 172.31.254.1:/ rw,vers=3,port=2049,addr=172.31.254.1\n" +
	"72 22 0:63 / /var/lib/kubelet/pods/a rw - overlay overlay rw\n"

// just runs a shell command on the fake machines right before the named script starts.
func (m *machines) just(t *testing.T, script, command string) {
	t.Helper()
	raw, err := os.ReadFile(m.adapter.ssh)
	must(t, err)
	hook := "\ncase \"$remote\" in *'echo \"$0 " + script + " done\"'*) " + command + ";; esac\nline="
	must(t, writeProgram(m.adapter.ssh, strings.Replace(string(raw), "\nline=", hook, 1)))
}

func (m *machines) table(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile(m.path("mountinfo"))
	must(t, err)
	return string(raw)
}

// What comes between a look and the effect after it.
func TestPreservationRaces(t *testing.T) {
	t.Parallel()
	const view = `echo "77 22 0:52 /sub /elsewhere rw - nfs 172.31.254.1:/ rw,addr=172.31.254.1,port=32049" >>"$T/mountinfo"; : >"$T/superblock-stays"`
	for name, tc := range map[string]struct {
		script, command, want string
		unmounts, stops       int
	}{
		"a view before the unmount":     {"unmount", view, "still has views", 1, 0},
		"a view after the unmount":      {"views-after", view, "still has views", 1, 0},
		"mounted again":                 {"unmount", `sed -i "/hfs-smoke-run-f0 /s/^[0-9]*/998/" "$T/mountinfo"`, "recorded mount", 1, 0},
		"a second mount on it":          {"unmount", `cat "$T/line" >>"$T/mountinfo"`, "single mount", 1, 0},
		"another PID before the signal": {"stop", `echo 1 >"$(ls "$T"/db/run*/*.pid "$T"/run/*/*.pid "$T"/run/*.pid 2>/dev/null | head -n 1)"`, "recorded PID", 1, 1},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := failedRun(t)
			m.file(t, "mountinfo", m.table(t)+productionMounts)
			m.just(t, tc.script, tc.command)
			r, err := m.step(t, "L10")
			if err != nil || r.Success || r.PreservedFailedData || !strings.Contains(r.Message, tc.want) || !m.exists("serving") || m.effects(t, "unmount") != tc.unmounts || m.effects(t, "stop") != tc.stops {
				t.Errorf("%q, %v, sent %q", r.Message, err, m.sent(t))
			}
			if !strings.Contains(m.table(t), productionMounts) {
				t.Errorf("a foreign mount went:\n%s", m.table(t))
			}
		})
	}
}

// The recorded PID is another process's by now, and the PID file is a stale one.
func TestPreservationSparesAUsedPID(t *testing.T) {
	t.Parallel()
	m := failedRun(t)
	other := bystander(t, exec.Command("sleep", "60"))
	pid := other.Process.Pid
	m.record(t, func(r *made) { r.DaemonPID = pid })
	m.file(t, m.control()+".pid", strconv.Itoa(pid)+"\n")
	r, err := m.step(t, "L10")
	if err != nil || r.PreservedFailedData || !strings.Contains(r.Message, "such daemon") || m.effects(t, "stop") != 1 {
		t.Errorf("%q, %v", r.Message, err)
	}
	if state, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat"); err != nil || strings.Contains(string(state), ") Z") {
		t.Errorf("the other process ended: %s, %v", state, err)
	}
}

// Options that the mount check refuses do not stop the unmount, and the receipt shows them.
func TestPreservationOfAWrongMount(t *testing.T) {
	t.Parallel()
	m := failedRun(t)
	table := m.table(t)
	wrong := strings.Replace(table, "hard", "soft", 1)
	if wrong == table {
		t.Fatal("the fixture has no such option")
	}
	m.file(t, "mountinfo", wrong)
	if r := m.withdrawn(t); r.NFS == nil || !strings.Contains(strings.Join(slices.Concat(r.NFS.Options, r.NFS.SuperOptions), ","), "soft") {
		t.Errorf("%+v", r.NFS)
	}
}

// Every end that a person can record wrongly: nothing is done to what is not proven, and
// nothing is called kept that is not.
func TestWronglyRecordedEnds(t *testing.T) {
	t.Parallel()
	itFailed := strings.Replace(itDid, `"exit": 0`, `"exit": 32`, 1)
	for name, tc := range map[string]struct {
		script, end, want string
		ran               bool
	}{
		"unmount, not run, as done":        {"unmount", itDid, "still has views", false},
		"unmount, not run, half a record":  {"unmount", `{"sent": true}`, "still has views", false},
		"unmount, done, as failed":         {"unmount", itFailed, "0 mounts", true},
		"unmount, done, as not sent":       {"unmount", itDidNot, "0 mounts", true},
		"unmount, done, an empty record":   {"unmount", `{}`, "0 mounts", true},
		"stop, not run, as done":           {"stop", itDid, "stopped daemon", false},
		"stop, not run, half a record":     {"stop", `{"sent": true}`, "stopped daemon", false},
		"stop, done, as not sent":          {"stop", itDidNot, "nfs-status", true},
		"stop, not run, an unknown member": {"stop", `{"sent": true, "status": 0}`, "", false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := failedRun(t)
			whole, err := os.ReadFile(m.adapter.ssh)
			must(t, err)
			if tc.ran {
				m.losing(t, tc.script)
			} else {
				m.just(t, tc.script, "exit 255")
			}
			if _, err := m.step(t, "L10"); !isUncertain(err) {
				t.Fatal(err)
			}
			must(t, writeProgram(m.adapter.ssh, string(whole)))
			m.recordEnd(t, "L10-0."+tc.script, tc.end)
			unmounts, stops, before := m.effects(t, "unmount"), m.effects(t, "stop"), m.tree(t)
			r, err := m.step(t, "L10")
			if r.Success || r.PreservedFailedData || !strings.Contains(r.Message, tc.want) || isUncertain(err) != (tc.want == "") {
				t.Errorf("%q, %v", r.Message, err)
			}
			if m.effects(t, "unmount") != unmounts || m.effects(t, "stop") != stops || m.tree(t) != before {
				t.Errorf("something was done: %q", m.sent(t))
			}
		})
	}
}

// A removal that was cut and recorded as not sent: what is left is not called kept.
func TestCutRemovalRecordedAsNotSent(t *testing.T) {
	t.Parallel()
	m := failedRun(t)
	m.withdrawn(t)
	must(t, os.WriteFile(m.req.Plan.StateDir+"/smoke-sent.hfs-smoke-run-f0.L10-0.remove.json", []byte("{}"), 0o600))
	m.recordEnd(t, "L10-0.remove", itDidNot)
	must(t, os.Rename(m.path(volumeAt, "run.json"), m.path(volumeAt, "run.json.removing"))) // its first change
	if r, err := m.step(t, "L10"); err != nil || r.PreservedFailedData || !strings.Contains(r.Message, "recorded mark") {
		t.Errorf("%q, %v", r.Message, err)
	}
}

func (m *machines) program(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile(m.adapter.ssh)
	must(t, err)
	return string(raw)
}
