package smokeadapter

// Attacks of the review of slice A3: what L10 can take away, and when it is asked again.
// A name that ends in Today holds a finding as it is now.

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/labrunner"
)

// All of them wait more than they work, so they run beside one another.
func TestCleanupAttacks(t *testing.T) {
	t.Setenv("SSH_AUTH_SOCK", fakeAgent(t))
	for name, attack := range map[string]func(*testing.T){
		"StopSignalsOnlyTheRunsDaemon": stopSignalsOnlyTheRunsDaemon,
		"ChangedRecord":                changedRecord,
		"RemovalFollowsNoLink":         removalFollowsNoLink,
		"LostAnswerEndsCleanup":        lostAnswerEndsCleanup,
		"CleanupsAtTheSameTime":        cleanupsAtTheSameTime,
		"MountsThatStayToday":          mountsThatStayToday,
		"RemovalTakesWhatIsThereToday": removalTakesWhatIsThereToday,
		"RemovalThoughL10FailsToday":   removalThoughL10FailsToday,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			attack(t)
		})
	}
}

const volumeAt = "db/run/hfs-smoke-run-f0"

func (m *machines) control() string {
	return strings.Replace(labrunner.SmokeControlDir("run", "hfs-smoke-run-f0"), labrunner.SmokeControlRoot, "run", 1)
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// record changes create's record.
func (m *machines) record(t *testing.T, change func(*made)) {
	t.Helper()
	var r made
	must(t, labrunner.ReadJSON(madePath(m.req), &r))
	change(&r)
	raw, err := json.Marshal(r)
	must(t, err)
	must(t, os.WriteFile(madePath(m.req), raw, 0o600))
}

// bystander starts a program that no run made. It runs until the test ends.
func bystander(t *testing.T, c *exec.Cmd) *exec.Cmd {
	t.Helper()
	must(t, c.Start())
	t.Cleanup(func() { _ = c.Process.Kill(); _ = c.Wait() })
	return c
}

// A PID that was used again, and a record and a PID file that both name another process:
// nobody gets a signal.
func stopSignalsOnlyTheRunsDaemon(t *testing.T) {
	for name, start := range map[string]func(*testing.T, *machines) *exec.Cmd{
		"any program": func(*testing.T, *machines) *exec.Cmd { return exec.Command("sleep", "60") },
		"the daemon of another volume": func(t *testing.T, m *machines) *exec.Cmd {
			other := t.TempDir()
			raw, err := os.ReadFile(m.path(volumeAt, "config.json"))
			must(t, err)
			must(t, os.WriteFile(other+"/config.json", raw, 0o600))
			c := exec.Command(m.path("bin/homelabfs"), "nfs-serve", "--config", other+"/config.json", "--disposable-validation")
			c.Env = append(os.Environ(), daemonEnv+"="+other)
			return c
		},
		"the words in a longer line": func(_ *testing.T, m *machines) *exec.Cmd {
			return exec.Command("sh", "-c", "sleep 60; :", m.path("bin/homelabfs"), "nfs-serve", "--config", m.path(volumeAt, "config.json"), "--disposable-validation")
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := fakeMachinesWithAgent(t)
			m.mustCreate(t)
			c := bystander(t, start(t, m))
			m.record(t, func(r *made) { r.DaemonPID = c.Process.Pid })
			m.file(t, m.control()+".pid", strconv.Itoa(c.Process.Pid)+"\n")
			r, err := m.step(t, "L10")
			if err != nil || r.VolumeDeleted || !strings.Contains(r.Message, "stop failed: such daemon") {
				t.Errorf("%q, %v", r.Message, err)
			}
			if err := exec.Command("kill", "-0", strconv.Itoa(c.Process.Pid)).Run(); err != nil || !m.exists(volumeAt+"/volume/data") || !m.exists("serving") {
				t.Errorf("something ended or is gone: %v", err)
			}
		})
	}
}

// A changed record stops L10 before anything is taken away that it does not describe.
func changedRecord(t *testing.T) {
	const other = "99999999-9999-4999-8999-999999999999"
	for name, tc := range map[string]struct {
		change func(*made)
		sent   int
	}{
		"plan":            {func(r *made) { r.PlanHash = strings.Repeat("0", 64) }, 0},
		"volume":          {func(r *made) { r.Volume = "hfs-smoke-run-f1" }, 0},
		"volume's UUID":   {func(r *made) { r.VolumeID = other }, 0},
		"node's UUID":     {func(r *made) { r.NodeID = other }, 0},
		"no mount":        {func(r *made) { r.MountID = 0 }, 0},
		"PID 1":           {func(r *made) { r.DaemonPID = 1 }, 0},
		"negative PID":    {func(r *made) { r.DaemonPID = -1 }, 0},
		"mount":           {func(r *made) { r.MountID++ }, 0},
		"device":          {func(r *made) { r.Device = "8:1" }, 0},
		"device as a net": {func(r *made) { r.Device = "0:52 / /" }, 0},
		"source":          {func(r *made) { r.Source = "172.31.254.9:/" }, 0},
		"source as a net": {func(r *made) { r.Source = "*" }, 0},
		"no mark":         {func(r *made) { r.MarkSHA256 = "" }, 3},
		"mark":            {func(r *made) { r.MarkSHA256 = sum(nil) }, 4},
		"configuration":   {func(r *made) { r.ConfigSHA256 = sum(nil) }, 4},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := fakeMachinesWithAgent(t)
			m.mustCreate(t)
			m.record(t, tc.change)
			r, err := m.step(t, "L10")
			if err != nil || r.Success || r.VolumeDeleted || !slices.Equal(m.sent(t)[len(createScripts):], cleanupScripts[:tc.sent]) || !m.exists(volumeAt+"/volume/data") {
				t.Errorf("%q, %v, sent %q", r.Message, err, m.sent(t)[len(createScripts):])
			}
		})
	}
}

// The removal follows no link, wherever it is, and a file with a second name keeps it.
func removalFollowsNoLink(t *testing.T) {
	outside := func(t *testing.T, m *machines) string {
		dir := m.path("outside")
		must(t, os.MkdirAll(dir+"/deep", 0o700))
		m.file(t, "outside/deep/kept", "kept")
		return dir
	}
	swap := func(t *testing.T, m *machines, name string) { // the directory goes elsewhere, a link leads there
		must(t, os.Rename(m.path(name), m.path("elsewhere")))
		must(t, os.Symlink(m.path("elsewhere"), m.path(name)))
	}
	for name, tc := range map[string]struct {
		before  func(*testing.T, *machines)
		deleted bool
		kept    string
	}{
		"links in the volume": {func(t *testing.T, m *machines) {
			out := outside(t, m)
			must(t, os.Symlink(out, m.path(volumeAt, "volume/link")))
			must(t, os.Symlink("../../../../outside", m.path(volumeAt, "volume/up")))
			must(t, os.Link(out+"/deep/kept", m.path(volumeAt, "volume/second")))
			must(t, os.Symlink(out, m.path(m.control(), "link")))
		}, true, "outside/deep/kept"},
		"the volume's directory is a link": {func(t *testing.T, m *machines) { swap(t, m, volumeAt) }, false, "elsewhere/volume/data"},
		"the control directory is a link":  {func(t *testing.T, m *machines) { swap(t, m, m.control()) }, false, "elsewhere/node.json"},
		"another volume of the run is there": {func(t *testing.T, m *machines) {
			must(t, os.MkdirAll(m.path("db/run/hfs-smoke-run-f1/volume"), 0o700))
			m.file(t, "db/run/hfs-smoke-run-f1/volume/data", "")
		}, true, "db/run/hfs-smoke-run-f1/volume/data"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := fakeMachinesWithAgent(t)
			m.mustCreate(t)
			tc.before(t, m)
			r, err := m.step(t, "L10")
			if err != nil || r.VolumeDeleted != tc.deleted || !m.exists(tc.kept) || tc.deleted && m.exists(volumeAt) {
				t.Errorf("%q, %v, %s is there: %v", r.Message, err, tc.kept, m.exists(tc.kept))
			}
		})
	}
}

// losing makes the connection break after a script did its work: ssh gives 255 and no word.
func (m *machines) losing(t *testing.T, name string) {
	t.Helper()
	raw, err := os.ReadFile(m.adapter.ssh)
	must(t, err)
	lose := "case \"$remote\" in *'echo \"hfs-smoke " + name + " done\"'*) exit 255;; esac\n"
	i := strings.LastIndex(string(raw), "exit $s")
	j := strings.Index(string(raw), `s=$?`)
	if i < 0 || j < 0 {
		t.Fatal("the fake ssh is another one")
	}
	must(t, writeProgram(m.adapter.ssh, string(raw)[:j+5]+lose+string(raw)[j+5:]))
}

// After a lost answer the end is unknown, and nobody goes on: not this L10 and none later,
// also not with whole answers.
func lostAnswerEndsCleanup(t *testing.T) {
	for i, name := range []string{"unmount", "views", "stop", "remove", "mount-point"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := fakeMachinesWithAgent(t)
			m.mustCreate(t)
			whole, err := os.ReadFile(m.adapter.ssh)
			must(t, err)
			m.losing(t, name)
			if _, err := m.step(t, "L10"); !isUncertain(err) {
				t.Fatalf("%v", err)
			}
			want := cleanupScripts[:i+1]
			must(t, writeProgram(m.adapter.ssh, string(whole)))
			for range 2 {
				if r, err := m.step(t, "L10"); err == nil && r.VolumeDeleted {
					t.Errorf("a later one went on: %q", r.Message)
				}
			}
			if got := m.sent(t)[len(createScripts):]; !slices.Equal(got, want) {
				t.Errorf("sent %q, want %q", got, want)
			}
			if i < 3 && !m.exists(volumeAt+"/volume/data") {
				t.Error("the data are gone")
			}
		})
	}
}

// Several L10 at the same time: each effect is sent once at the most, and by the end
// either all of it is done or the rest stays.
func cleanupsAtTheSameTime(t *testing.T) {
	for range 2 {
		m := fakeMachinesWithAgent(t)
		m.mustCreate(t)
		// The fake ssh keeps its output in two files; at the same time each needs its own.
		raw, err := os.ReadFile(m.adapter.ssh)
		must(t, err)
		must(t, writeProgram(m.adapter.ssh, strings.NewReplacer(`"$T/out"`, `"$T/out.$$"`, `"$T/err"`, `"$T/err.$$"`).Replace(string(raw))))
		m.req.Operation, m.req.Step.ID = "L10", "L10-0"
		var group sync.WaitGroup
		deleted := make([]bool, 3)
		ctx := within(t, time.Minute)
		for i := range deleted {
			group.Go(func() {
				r, err := m.adapter.handle(ctx, m.req)
				deleted[i] = err == nil && r.VolumeDeleted
			})
		}
		group.Wait()
		count := map[string]int{}
		for _, s := range m.sent(t)[len(createScripts):] {
			count[s]++
		}
		if count["unmount"] == 0 {
			t.Error("nobody unmounted: this tests nothing")
		}
		for _, s := range []string{"unmount", "stop", "remove", "mount-point"} {
			if count[s] > 1 {
				t.Errorf("%s was sent %d times", s, count[s])
			}
		}
		if n := count["remove"]; (n == 1) == m.exists(volumeAt) || len(slices.DeleteFunc(deleted, func(d bool) bool { return !d })) > 1 {
			t.Errorf("sent %v, the volume is there: %v", count, m.exists(volumeAt))
		}
	}
}

// E1: after the unmount L10 looks only for the whole export with the mount's own device
// number. A bind mount of a directory in it, or a second mount of the export with other
// options, stays, and the daemon is stopped and the volume removed under it.
func mountsThatStayToday(t *testing.T) {
	for name, line := range map[string]string{
		"a directory of it": "70 22 0:52 /a /elsewhere rw - nfs 172.31.254.1:/ rw,port=32049\n",
		"a second mount":    "71 22 0:53 / /elsewhere rw - nfs 172.31.254.1:/ rw,port=32049\n",
	} {
		m := fakeMachinesWithAgent(t)
		m.mustCreate(t)
		m.file(t, "view", line)
		if r, err := m.step(t, "L10"); err != nil || !r.VolumeDeleted || !r.ClientsStopped {
			t.Errorf("fixed: %s: %q, %v; turn this test round", name, r.Message, err)
		}
	}
}

// E2: the removal takes whatever is in the volume's directory, also what create did not
// make, and goes through a link in the place of the run's directory.
func removalTakesWhatIsThereToday(t *testing.T) {
	for name, tc := range map[string]struct {
		before func(*testing.T, *machines)
		gone   string
	}{
		"evidence beside the volume": {func(t *testing.T, m *machines) { m.file(t, volumeAt+"/evidence.tar", "x") }, volumeAt + "/evidence.tar"},
		"the run is a link to a kept copy": {func(t *testing.T, m *machines) {
			must(t, exec.Command("cp", "-a", m.path("db/run"), m.path("evidence")).Run())
			must(t, os.Rename(m.path("db/run"), m.path("first")))
			must(t, os.Symlink(m.path("evidence"), m.path("db/run")))
		}, "evidence/hfs-smoke-run-f0/volume/data"},
	} {
		m := fakeMachinesWithAgent(t)
		m.mustCreate(t)
		tc.before(t, m)
		if !m.exists(tc.gone) {
			t.Fatalf("%s: %s is not there", name, tc.gone)
		}
		if r, err := m.step(t, "L10"); err != nil || !r.VolumeDeleted || m.exists(tc.gone) {
			t.Errorf("fixed: %s: %q, %v; turn this test round", name, r.Message, err)
		}
	}
}

// E3: L10 cannot prove health-unchanged and knows it before it contacts anybody. It still
// removes the volume of a run that fails by that.
func removalThoughL10FailsToday(t *testing.T) {
	m := fakeMachinesWithAgent(t)
	m.mustCreate(t)
	r, err := m.step(t, "L10")
	if err != nil || r.Success || !strings.Contains(r.Message, noHostHealth) || !r.VolumeDeleted || m.exists(volumeAt) {
		t.Errorf("fixed: %q, %v; turn this test round", r.Message, err)
	}
}

// E6: the last words name neither run, volume nor attempt.
func TestLastWordsAreTheSameForAllToday(t *testing.T) {
	var lines []string
	for _, volume := range []string{"hfs-smoke-run-f0", "hfs-smoke-run-f1"} {
		c, err := script{name: "remove", body: removeBody, args: []string{"run", volume}}.command()
		must(t, err)
		lines = append(lines, strings.TrimSuffix(c.line, volume))
	}
	if lines[0] != lines[1] {
		t.Error("fixed: turn this test round")
	}
}

// Every path that a script may remove or unmount comes from the plan, never from the record.
func TestRecordNamesNoPath(t *testing.T) {
	raw, err := json.Marshal(made{Volume: "v", Source: "s"})
	must(t, err)
	var all map[string]any
	must(t, json.Unmarshal(raw, &all))
	want := []string{"config_sha256", "daemon_pid", "device", "mark_sha256", "mount_id", "node_id", "plan_hash", "source", "volume", "volume_id"}
	var got []string
	for name := range all {
		got = append(got, name)
	}
	slices.Sort(got)
	if !slices.Equal(got, want) || filepath.Dir(labrunner.SmokeControlDir("run", "v")) != labrunner.SmokeControlRoot {
		t.Errorf("the record has %q: look again at what L10 takes from it", got)
	}
}
