package smokeadapter

// Attacks of the review of slice A3: what L10 can take away, and when it is asked again.
// The findings E1 to E6 of that review are cured; the tests that held them are turned round.

import (
	"context"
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
	t.Parallel()
	for name, attack := range map[string]func(*testing.T){
		"StopSignalsOnlyTheRunsDaemon": stopSignalsOnlyTheRunsDaemon,
		"ChangedRecord":                changedRecord,
		"RemovalFollowsNoLink":         removalFollowsNoLink,
		"LostAnswerEndsCleanup":        lostAnswerEndsCleanup,
		"CleanupsAtTheSameTime":        cleanupsAtTheSameTime,
		"MountsThatStay":               mountsThatStay,
		"RemovalTakesWhatCreateMade":   removalTakesWhatCreateMade,
		"NoRemovalIfL10Fails":          noRemovalIfL10Fails,
		"DaemonStartedByHand":          daemonStartedByHand,
		"LogIsKept":                    logIsKept,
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
	for name, start := range sample(t, 3, map[string]func(*testing.T, *machines) *exec.Cmd{
		"any program": func(*testing.T, *machines) *exec.Cmd { return exec.Command("sleep", "60") },
		"the daemon of another volume": func(t *testing.T, m *machines) *exec.Cmd {
			other := t.TempDir()
			raw, err := os.ReadFile(m.path(volumeAt, "config.json"))
			must(t, err)
			var config map[string]any
			must(t, json.Unmarshal(raw, &config))
			config["volume_dir"], config["control_dir"] = other, other // or the lock ends it at once
			raw, err = json.Marshal(config)
			must(t, err)
			must(t, os.WriteFile(other+"/config.json", raw, 0o600))
			must(t, os.WriteFile(other+"/volume.json", nil, 0o600))
			c := exec.Command(m.path("bin/homelabfs"), "nfs-serve", "--config", other+"/config.json", "--disposable-validation")
			c.Env = append(os.Environ(), daemonEnv+"="+other)
			return c
		},
		"the words in a longer line": func(_ *testing.T, m *machines) *exec.Cmd {
			return exec.Command("sh", "-c", "sleep 60; :", m.path("bin/homelabfs"), "nfs-serve", "--config", m.path(volumeAt, "config.json"), "--disposable-validation")
		},
	}, "the daemon of another volume") {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := fakeMachinesWithAgent(t)
			m.mustCreate(t)
			c := bystander(t, start(t, m))
			serving := filepath.Join(filepath.Dir(c.Args[len(c.Args)-2]), "serving") // of the other daemon
			if name == "the daemon of another volume" {
				for end := time.Now().Add(20 * time.Second); ; time.Sleep(20 * time.Millisecond) {
					if _, err := os.Stat(serving); err == nil {
						break
					}
					if time.Now().After(end) {
						t.Fatal("the other daemon does not serve: this tests nothing")
					}
				}
			}
			m.record(t, func(r *made) { r.DaemonPID = c.Process.Pid })
			m.file(t, m.control()+".pid", strconv.Itoa(c.Process.Pid)+"\n")
			r, err := m.step(t, "L10")
			if err != nil || r.VolumeDeleted || !strings.Contains(r.Message, "stop failed: such daemon") {
				t.Errorf("%q, %v", r.Message, err)
			}
			if err := exec.Command("kill", "-0", strconv.Itoa(c.Process.Pid)).Run(); err != nil || !m.exists(volumeAt+"/volume/source/data") || !m.exists("serving") {
				t.Errorf("something ended or is gone: %v", err)
			}
			if _, err := os.Stat(serving); err != nil && name == "the daemon of another volume" {
				t.Errorf("the other daemon got a signal: %v", err)
			}
		})
	}
}

// A changed record stops L10 before anything is taken away that it does not describe.
func changedRecord(t *testing.T) {
	const other = "99999999-9999-4999-8999-999999999999"
	for name, tc := range sample(t, 3, map[string]struct {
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
		"no mark":         {func(r *made) { r.MarkSHA256 = "" }, 0},
		"mark":            {func(r *made) { r.MarkSHA256 = sum(nil) }, 6},
		"configuration":   {func(r *made) { r.ConfigSHA256 = sum(nil) }, 6},
	}) {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := fakeMachinesWithAgent(t)
			m.mustCreate(t)
			m.record(t, tc.change)
			r, err := m.step(t, "L10")
			if err != nil || r.Success || r.VolumeDeleted || !slices.Equal(m.sent(t)[len(createScripts):], cleanupScripts[:tc.sent]) || !m.exists(volumeAt+"/volume/source/data") {
				t.Errorf("%q, %v, sent %q", r.Message, err, m.sent(t)[len(createScripts):])
			}
		})
	}
}

// The removal follows no link, and a link or a file with a second name in what it would take
// stops it before anything goes.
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
	for name, tc := range sample(t, 3, map[string]struct {
		before  func(*testing.T, *machines)
		deleted bool
		kept    string
	}{
		"links in the volume": {func(t *testing.T, m *machines) {
			out := outside(t, m)
			must(t, os.Symlink(out, m.path(volumeAt, "volume/source/link")))
			must(t, os.Symlink("../../../../../outside", m.path(volumeAt, "volume/source/up")))
		}, false, "outside/deep/kept"},
		"a file with a second name": {func(t *testing.T, m *machines) {
			must(t, os.Link(outside(t, m)+"/deep/kept", m.path(volumeAt, "volume/source/second")))
		}, false, volumeAt + "/volume/source/data"},
		"a link in the control directory": {func(t *testing.T, m *machines) {
			must(t, os.Symlink(outside(t, m), m.path(m.control(), "link")))
		}, false, volumeAt + "/volume/source/data"},
		"the volume's directory is a link": {func(t *testing.T, m *machines) { swap(t, m, volumeAt) }, false, "elsewhere/volume/source/data"},
		"the control directory is a link":  {func(t *testing.T, m *machines) { swap(t, m, m.control()) }, false, "elsewhere/node.json"},
		"another volume of the run is there": {func(t *testing.T, m *machines) {
			must(t, os.MkdirAll(m.path("db/run/hfs-smoke-run-f1/volume/source"), 0o700))
			m.file(t, "db/run/hfs-smoke-run-f1/volume/source/data", "")
		}, true, "db/run/hfs-smoke-run-f1/volume/source/data"},
	}) {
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
	lose := "case \"$remote\" in *'echo \"$0 " + name + " done\"'*) exit 255;; esac\n"
	i := strings.LastIndex(string(raw), "exit $s")
	j := strings.Index(string(raw), `s=$?`)
	if i < 0 || j < 0 {
		t.Fatal("the fake ssh is another one")
	}
	must(t, writeProgram(m.adapter.ssh, string(raw)[:j+5]+lose+string(raw)[j+5:]))
}

// After a lost answer the end is unknown, and nobody goes on: not this L10 and none later,
// also not with whole answers. Only views-before is not among them: nothing was changed yet.
func lostAnswerEndsCleanup(t *testing.T) {
	for _, name := range []string{"unmount", "views-after", "stop", "log", "remove", "mount-point"} {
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
			want := cleanupScripts[:slices.Index(cleanupScripts, name)+1]
			must(t, writeProgram(m.adapter.ssh, string(whole)))
			for range 2 {
				if r, err := m.step(t, "L10"); err == nil && r.VolumeDeleted {
					t.Errorf("a later one went on: %q", r.Message)
				}
			}
			if got := m.sent(t)[len(createScripts):]; !slices.Equal(got, want) {
				t.Errorf("sent %q, want %q", got, want)
			}
			if name != "remove" && name != "mount-point" && !m.exists(volumeAt+"/volume/source/data") {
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

// Lines of a mount table that are there beside the recorded mount, or not of the export.
const (
	viewDirectory = "70 22 0:52 /a /elsewhere rw - nfs 172.31.254.1:/ rw,port=32049,addr=172.31.254.1\n"
	viewSecond    = "71 22 0:53 / /elsewhere rw - nfs 172.31.254.1:/ rw,port=32049,addr=172.31.254.1\n"
	viewByName    = "72 22 0:53 / /elsewhere rw - nfs4 server:/ rw,port=32049,addr=172.31.254.1\n"
	viewNoPort    = "73 22 0:53 / /elsewhere rw - nfs 172.31.254.1:/ rw\n"
	viewsOfOthers = "74 22 0:54 / /elsewhere rw - nfs 172.31.254.1:/ rw,port=32050,addr=172.31.254.1\n" +
		"75 22 0:55 / /elsewhere rw - nfs 172.31.254.10:/ rw,port=32049,addr=172.31.254.10\n"
)

// E1: any view of the export but the recorded mount and its copies stops L10 before the
// unmount, and any view at all after it. The daemon and the volume stay.
func mountsThatStay(t *testing.T) {
	add := func(name, line string) func(*testing.T, *machines) {
		return func(t *testing.T, m *machines) {
			raw, _ := os.ReadFile(m.path(name))
			m.file(t, name, string(raw)+line)
		}
	}
	copied := func(t *testing.T, m *machines) { // what a service with a namespace of its own has
		m.file(t, "mountinfo.copy", strings.Replace(strings.Replace(nfsLine(t), labMount, m.path("mnt/hfs-smoke-run-f0"), 1), "40 22 ", "90 80 ", 1))
	}
	for name, tc := range sample(t, 3, map[string]struct {
		before func(*testing.T, *machines)
		sent   int
		want   string
	}{
		"a directory before":    {add("mountinfo.other", viewDirectory), 1, "another view"},
		"a second mount before": {add("mountinfo.other", viewSecond), 1, "another view"},
		"a directory at the same place": {func(t *testing.T, m *machines) {
			m.file(t, "mountinfo.other", strings.Replace(viewDirectory, "/elsewhere", m.path("mnt/hfs-smoke-run-f0"), 1))
		}, 1, "another view"},
		"by a name before":            {add("mountinfo.other", viewByName), 1, "another view"},
		"no port shown":               {add("mountinfo.other", viewNoPort), 1, "another view"},
		"a detached one before":       {add("nfsfs", strings.Replace(superblock, "0:52", "0:53", 1)+"\n"), 1, "another view"},
		"no superblock of the mount":  {func(t *testing.T, m *machines) { m.file(t, "nfsfs", superblocks) }, 1, "does not find the recorded mount"},
		"unknown list of superblocks": {func(t *testing.T, m *machines) { m.file(t, "nfsfs", "x\n") }, 1, "unknown header"},
		"a directory after":           {add("view", viewDirectory), 3, "still has views"},
		"a second mount after":        {add("view", viewSecond), 3, "still has views"},
		"a detached one after":        {add("superblock-stays", ""), 3, "still has views"},
		"a copy that stays":           {copied, 3, "still has views"},
		"a connection that stays":     {add("connections", "1"), 3, "still has 1 connections"},
		"a copy that goes":            {func(t *testing.T, m *machines) { copied(t, m); m.file(t, "copy", "") }, len(cleanupScripts), ""},
		"other exports":               {add("mountinfo.other", viewsOfOthers), len(cleanupScripts), ""},
	}) {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := fakeMachinesWithAgent(t)
			m.mustCreate(t)
			tc.before(t, m)
			r, err := m.step(t, "L10")
			done := tc.want == ""
			if err != nil || !strings.Contains(r.Message, tc.want) || r.Success != done || r.ClientsStopped != done || r.VolumeDeleted != done || m.exists(volumeAt) == done || m.exists("serving") == done {
				t.Errorf("%q, %v", r.Message, err)
			}
			if got := m.sent(t)[len(createScripts):]; !slices.Equal(got, cleanupScripts[:tc.sent]) {
				t.Errorf("sent %q", got)
			}
		})
	}
}

// E2: whatever create and its daemon did not make stops the removal before anything goes.
func removalTakesWhatCreateMade(t *testing.T) {
	put := func(name string) func(*testing.T, *machines) {
		return func(t *testing.T, m *machines) { m.file(t, strings.Replace(name, "CONTROL", m.control(), 1), "x") }
	}
	for name, tc := range sample(t, 3, map[string]struct {
		before func(*testing.T, *machines)
		want   string
	}{
		"evidence beside the volume": {put(volumeAt + "/evidence.tar"), "exact contents of the host directory"},
		"a hidden file":              {put(volumeAt + "/.x"), "exact contents of the host directory"},
		"an option as a name":        {put(volumeAt + "/-n"), "exact contents of the host directory"},
		"a name like all four":       {put(volumeAt + "/config.json daemon.log run.json volume"), "exact contents of the host directory"},
		"a pattern as a name":        {put(volumeAt + "/*"), "exact contents of the host directory"},
		"a file in the volume":       {put(volumeAt + "/volume/evidence.tar"), "exact contents of the volume"},
		"a file in the control":      {put("CONTROL/x"), "exact contents of the control directory"},
		"the log is gone":            {func(t *testing.T, m *machines) { must(t, os.Remove(m.path(volumeAt, "daemon.log"))) }, "log failed: log"},
		"a pipe in the volume": {func(t *testing.T, m *machines) {
			must(t, exec.Command("mkfifo", m.path(volumeAt, "volume/source/p")).Run())
		}, "plain files"},
		"mounted in the volume": {func(t *testing.T, m *machines) {
			m.file(t, "hostmounts", "x "+m.path(volumeAt, "volume/in")+" nullfs rw 0 0\n")
		}, "place without mounts"},
		"the volume mounted elsewhere": {func(t *testing.T, m *machines) {
			m.file(t, "hostmounts", m.path(volumeAt)+" /elsewhere nullfs rw 0 0\n")
		}, "place without mounts"},
		"mounted in the control": {func(t *testing.T, m *machines) { m.file(t, "hostmounts", "x "+m.path(m.control())+" tmpfs rw 0 0\n") }, "place without mounts"},
		"the control root is a link": {func(t *testing.T, m *machines) {
			must(t, os.Rename(m.path("run"), m.path("elsewhere")))
			must(t, os.Symlink(m.path("elsewhere"), m.path("run")))
		}, "directory but a link"},
		"the run is a link to a kept copy": {keptCopy, "directory but a link"},
	}, "mounted in the control") {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := fakeMachinesWithAgent(t)
			m.mustCreate(t)
			tc.before(t, m)
			before := m.tree(t)
			r, err := m.step(t, "L10")
			if err != nil || r.VolumeDeleted || !strings.Contains(r.Message, tc.want) {
				t.Errorf("%q, %v", r.Message, err)
			}
			// Only the daemon's PID file goes, by its own end.
			if after := m.tree(t); after != strings.Replace(before, "./"+m.control()+".pid\n", "", 1) {
				t.Errorf("something is gone:\n%s\nbefore:\n%s", after, before)
			}
		})
	}
}

// keptCopy puts a link to a copy of the run in the run's place.
func keptCopy(t *testing.T, m *machines) {
	must(t, exec.Command("cp", "-a", m.path("db/run"), m.path("evidence")).Run())
	must(t, os.Rename(m.path("db/run"), m.path("first")))
	must(t, os.Symlink(m.path("evidence"), m.path("db/run")))
}

// tree lists all that is below the two roots of the host.
func (m *machines) tree(t *testing.T) string {
	t.Helper()
	c := exec.Command("sh", "-c", "find ./db/ ./run/ | sed s,//*,/,g | sort")
	c.Dir = m.dir
	out, err := c.Output()
	must(t, err)
	return string(out)
}

// E3: a run that fails keeps its volume and its daemon. Today nothing proves
// health-unchanged, so this is what a real L10 does.
func noRemovalIfL10Fails(t *testing.T) {
	for name, tc := range sample(t, 3, map[string]struct {
		health func(context.Context, *Transport, labrunner.SmokeVolume) (any, error)
		want   string
	}{
		"nobody can say": {nil, "health-unchanged (" + noHostHealth + ")"},
		"it changed": {func(context.Context, *Transport, labrunner.SmokeVolume) (any, error) {
			return "worse", refused("worse")
		}, "health-unchanged (f0: worse)"},
	}, "nobody can say") {
		m := fakeMachinesWithAgent(t)
		m.adapter.health = tc.health
		m.mustCreate(t)
		r, err := m.step(t, "L10")
		if err != nil || r.Success || !r.ClientsStopped || r.VolumeDeleted || r.NoResidue || !strings.Contains(r.Message, tc.want) || !strings.Contains(r.Message, "kept with its daemon") ||
			!m.exists(volumeAt+"/volume/source/data") || !m.exists("serving") || !slices.Equal(m.sent(t)[len(createScripts):], cleanupScripts[:3]) {
			t.Errorf("%s: %q, %v, sent %q", name, r.Message, err, m.sent(t))
		}
	}
}

// E5: somebody starts a daemon again after stop. The look sees it by its configuration, and
// by the volume's lock if it has the same volume from another configuration.
func daemonStartedByHand(t *testing.T) {
	for name, tc := range map[string]struct{ config, want string }{
		"same configuration": {volumeAt + "/config.json", "end of all processes with this configuration"},
		"a copy of it":       {"copy.json", "its lock is taken"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := fakeMachinesWithAgent(t)
			m.mustCreate(t)
			// Between stop and remove: when the log is read, the daemon is there again.
			raw, err := os.ReadFile(m.path(volumeAt, "config.json"))
			must(t, err)
			moved := strings.NewReplacer(labrunner.SmokeHostRoot, m.path("db"), labrunner.SmokeControlRoot, m.path("run")).Replace(string(raw))
			m.file(t, "copy.json", moved)
			ssh, err := os.ReadFile(m.adapter.ssh)
			must(t, err)
			start := `case "$remote" in *'echo "$0 log done"'*) "$T/bin/homelabfs" nfs-serve --config "$T/` + tc.config + `" --disposable-validation </dev/null >/dev/null 2>&1 & echo $! >"$T/byhand"; sleep 1;; esac` + "\nline="
			must(t, writeProgram(m.adapter.ssh, strings.Replace(string(ssh), "\nline=", "\n"+start, 1)))
			t.Cleanup(func() { _ = exec.Command("sh", "-c", "kill $(cat "+m.path("byhand")+")").Run() })
			r, err := m.step(t, "L10")
			if err != nil || r.VolumeDeleted || !strings.Contains(r.Message, tc.want) || !m.exists("serving") || !m.exists(volumeAt+"/volume/source/data") {
				t.Errorf("%q, %v", r.Message, err)
			}
		})
	}
}

// E4: the whole log of the daemon is on the controller before it goes on the host, and one
// that cannot be copied is not removed.
func logIsKept(t *testing.T) {
	const name = "smoke-daemon.hfs-smoke-run-f0.log"
	for what, tc := range map[string]struct {
		before func(*testing.T, *machines)
		want   string
	}{
		"copied":       {func(*testing.T, *machines) {}, ""},
		"no last line": {func(t *testing.T, m *machines) { m.appendLog(t, "\n\nhalf a line") }, ""},
		"too large":    {func(t *testing.T, m *machines) { m.appendLog(t, strings.Repeat("x", maxLog)) }, "small enough"},
		"changed on the way": {func(t *testing.T, m *machines) {
			must(t, os.Rename(m.path("bin/sha256"), m.path("bin/sha256.true")))
			must(t, writeProgram(m.path("bin/sha256"), "#!/bin/sh\ncase \"$2\" in *daemon.log) echo 0;; *) exec sha256.true \"$@\";; esac\n"))
		}, "did not arrive whole"},
		"copy is there": {func(t *testing.T, m *machines) {
			must(t, os.WriteFile(filepath.Join(m.req.Plan.EvidenceDir, name), []byte("old"), 0o600))
		}, "file exists"},
	} {
		t.Run(what, func(t *testing.T) {
			t.Parallel()
			m := fakeMachinesWithAgent(t)
			m.mustCreate(t)
			tc.before(t, m)
			r, err := m.step(t, "L10")
			kept, _ := os.ReadFile(filepath.Join(m.req.Plan.EvidenceDir, name))
			if tc.want != "" {
				if err != nil || r.VolumeDeleted || !strings.Contains(r.Message, tc.want) || !m.exists(volumeAt+"/daemon.log") || len(kept) > 3 {
					t.Errorf("%q, %v, kept %d bytes", r.Message, err, len(kept))
				}
				return
			}
			var seen map[string]json.RawMessage
			var k keptLog
			must(t, json.Unmarshal(r.Evidence["volume-deleted"], &seen))
			must(t, json.Unmarshal(seen["f0 daemon log"], &k))
			if err != nil || !r.VolumeDeleted || !strings.HasPrefix(string(kept), "serving\n") || !strings.HasSuffix(string(kept), "closed\n") || k != (keptLog{name, sum(kept), len(kept), string(kept)}) {
				t.Errorf("%q, %v, kept %q, %+v", r.Message, err, kept, k)
			}
		})
	}
}

func (m *machines) appendLog(t *testing.T, text string) {
	t.Helper()
	f, err := os.OpenFile(m.path(volumeAt, "daemon.log"), os.O_WRONLY|os.O_APPEND, 0)
	must(t, err)
	_, err = f.WriteString(text)
	must(t, err)
	must(t, f.Close())
}

// E6: the last words are one sending's own: those of the same script for another plan, step
// or volume, or of an earlier attempt, prove nothing.
func TestLastWordsAreOneSendingsOwn(t *testing.T) {
	req := labrunner.SmokeRequest{PlanHash: strings.Repeat("a", 64), Volume: "hfs-smoke-run-f0", Step: labrunner.Step{ID: "L10-0"}}
	mine := &Transport{req: req}
	tag, err := mine.newTag()
	must(t, err)
	s := script{name: "remove", body: ":", tag: tag}
	c, err := s.command()
	must(t, err)
	out, err := exec.Command("sh", "-c", c.line).Output()
	must(t, err)
	if err := s.proof(Result{Stdout: out}); err != nil || !strings.HasPrefix(string(out), "hfs-smoke:aaaaaaaaaaaa:L10-0:hfs-smoke-run-f0:") {
		t.Errorf("its own words %q: %v", out, err)
	}
	for name, change := range map[string]func(*labrunner.SmokeRequest){
		"attempt": func(*labrunner.SmokeRequest) {},
		"plan":    func(r *labrunner.SmokeRequest) { r.PlanHash = strings.Repeat("b", 64) },
		"step":    func(r *labrunner.SmokeRequest) { r.Step.ID = "L10-1" },
		"volume":  func(r *labrunner.SmokeRequest) { r.Volume = "hfs-smoke-run-f1" },
	} {
		other := req
		change(&other)
		if s.tag, err = (&Transport{req: other}).newTag(); err != nil || s.proof(Result{Stdout: out}) == nil {
			t.Errorf("another %s takes them: %v", name, err)
		}
	}
	if s.tag = ""; s.proof(Result{Stdout: out}) == nil {
		t.Error("no tag takes them")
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
