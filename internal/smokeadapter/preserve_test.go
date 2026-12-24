package smokeadapter

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/labrunner"
)

// preserveScripts are those of L10 after a failed run on a volume that is mounted.
var preserveScripts = []string{"views-before", "names", "unmount", "views-after", "stop", "kept"}

const failingL03 = "\ndef fails(self):\n    os.mkdir('directory')\n    open('.nfs0001', 'w').close()\n    raise RuntimeError('squashed')\nProbe.semantics = fails\n"

// preserves makes the next steps those of a failed run.
func (m *machines) preserves(t *testing.T) {
	t.Helper()
	m.req.Plan.Live.FailedRun, m.req.PreserveFailedData = true, true
	if m.exists("export") { // the fake mount shows what the probe wrote
		must(t, exec.Command("cp", "-a", m.path("export")+"/.", m.path("mnt/hfs-smoke-run-f0")).Run())
	}
}

// failedRun is a lab in which L02 passed and L03 failed in the middle.
func failedRun(t *testing.T) *machines {
	t.Helper()
	m := writing(t, failingL03)
	if r, err := m.step(t, "L02"); err != nil || !r.Success {
		t.Fatalf("L02: %q, %v", r.Message, err)
	}
	if r, err := m.step(t, "L03"); err != nil || r.Success || !strings.Contains(r.Message, "squashed") {
		t.Fatalf("L03: %q, %v", r.Message, err)
	}
	m.preserves(t)
	return m
}

// since are the scripts that went out after the first n.
func (m *machines) since(t *testing.T, n int) []string { t.Helper(); return m.sent(t)[n:] }

// effects counts what was sent of a command with effects.
func (m *machines) effects(t *testing.T, name string) int {
	t.Helper()
	n := 0
	for _, s := range m.sent(t) {
		if s == name {
			n++
		}
	}
	return n
}

// withdrawn runs L10 and wants all of it done and all data there.
func (m *machines) withdrawn(t *testing.T) labrunner.SmokeReceipt {
	t.Helper()
	r, err := m.step(t, "L10")
	if err != nil || r.Success || !r.ClientsStopped || !r.PreservedFailedData || r.VolumeDeleted || r.NoResidue || len(r.RetainedVolumes) != 0 || !slices.Equal(r.Checks, []string{"clients-stopped", "normal-unpublish", "failed-data-preserved", "health-unchanged"}) {
		t.Fatalf("%q, %+v, %v", r.Checks, r, err)
	}
	if m.exists("serving") || !m.exists(volumeAt+"/run.json") || !m.exists(volumeAt+"/daemon.log") || !m.exists(volumeAt+"/volume/volume.json") || !m.exists(m.control()+"/node.json") || !m.exists("mnt/hfs-smoke-run-f0") {
		t.Errorf("still served, or something is gone:\n%s", m.tree(t))
	}
	if table, err := os.ReadFile(m.path("mountinfo")); err != nil || string(table) != otherLine {
		t.Errorf("mounts: %q, %v", table, err)
	}
	return r
}

func TestFailedRunKeepsTheVolume(t *testing.T) {
	t.Parallel()
	m := failedRun(t)
	segments := func() string {
		out, err := exec.Command("sh", "-c", `cd "$0" && find . -type f -exec sha256sum {} + | sort`, m.path(volumeAt, "volume")).Output()
		must(t, err)
		return string(out)
	}
	before, n := segments(), len(m.sent(t))
	r := m.withdrawn(t)
	if got := m.since(t, n); !slices.Equal(got, preserveScripts) {
		t.Errorf("sent %q", got)
	}
	if r.Message != "not proven: retained-inventory ("+noUsedBytes+")" || r.Epoch != 1 || r.Filesystem != "nfs" || r.NFS == nil || r.HostFilesystem != labrunner.SmokeHostFilesystem {
		t.Errorf("%q, %+v", r.Message, r)
	}
	inventory := string(r.Evidence["retained-inventory"])
	for _, want := range []string{`"files":`, `"disk_kib":`, `hfs-smoke-run-L03/.nfs0001`, `"published":false`} {
		if !strings.Contains(inventory, want) {
			t.Errorf("no %s in %s", want, inventory)
		}
	}
	// Once more: it only looks.
	n = len(m.sent(t))
	again := m.withdrawn(t)
	if got := m.since(t, n); !slices.Equal(got, []string{"views-after", "kept"}) || !strings.Contains(again.Message, "mount-identity") || again.NFS != nil {
		t.Errorf("sent %q: %q", got, again.Message)
	}
	if segments() != before {
		t.Error("the volume changed")
	}
}

// What a real run does: L10 of a clean run unmounts and fails, because nothing tells the
// health; then the runner asks for preservation.
func TestPreservationAfterACleanL10(t *testing.T) {
	t.Parallel()
	m := fakeMachinesWithAgent(t)
	health := m.adapter.health
	m.adapter.health = nil
	m.mustCreate(t)
	if r, err := m.step(t, "L10"); err != nil || r.Success || !m.exists("serving") {
		t.Fatalf("%q, %v", r.Message, err)
	}
	m.preserves(t)
	n := len(m.sent(t))
	if r, err := m.step(t, "L10"); err != nil || r.Success || !strings.Contains(r.Message, noHostHealth) || !r.PreservedFailedData || !slices.Equal(m.since(t, n), []string{"views-after", "stop", "kept"}) {
		t.Fatalf("%q, %v, %q", r.Message, err, m.since(t, n))
	}
	m.adapter.health = health
	m.withdrawn(t)
}

// recordEnd is what a person writes after a look at a command with an open end.
func (m *machines) recordEnd(t *testing.T, key, end string) {
	t.Helper()
	at := m.req.Plan.StateDir + "/smoke-ended.hfs-smoke-run-f0." + key + ".json"
	if _, err := os.Stat(at); err == nil {
		t.Fatal(key + " has an end already")
	}
	must(t, os.WriteFile(at, []byte(end), 0o600))
}

const (
	itDid    = `{"sent": true, "exit": 0, "busy": false, "at": "2026-12-24T00:00:00Z"}`
	itDidNot = `{"sent": false, "exit": 0, "busy": false, "at": "2026-12-24T00:00:00Z"}`
)

// The connection dies at each script, before it runs or after it did its work. A lost read is
// repeated. A lost effect stops every L10 until a person records its end; then L10 ends the
// rest, and nothing is done twice.
func TestPreservationCutAnywhere(t *testing.T) {
	t.Parallel()
	for _, name := range preserveScripts {
		for _, ran := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s/ran=%v", name, ran), func(t *testing.T) {
				t.Parallel()
				m := failedRun(t)
				whole, err := os.ReadFile(m.adapter.ssh)
				must(t, err)
				if ran {
					m.losing(t, name)
				} else {
					must(t, writeProgram(m.adapter.ssh, strings.Replace(string(whole), "\nline=", "\ncase \"$remote\" in *'echo \"$0 "+name+" done\"'*) exit 255;; esac\nline=", 1)))
				}
				if r, err := m.step(t, "L10"); !isUncertain(err) {
					t.Fatalf("%q, %v", r.Message, err)
				}
				must(t, writeProgram(m.adapter.ssh, string(whole)))
				if name == "unmount" || name == "stop" {
					n := len(m.calls(t))
					if _, err := m.step(t, "L10"); !isUncertain(err) || len(m.calls(t)) != n {
						t.Fatalf("it went on after an open end: %v", err)
					}
					m.recordEnd(t, "L10-0."+name, map[bool]string{true: itDid, false: itDidNot}[ran])
				}
				m.withdrawn(t)
				for _, effect := range []string{"unmount", "stop"} {
					want := 1
					if effect == name && !ran {
						want = 2 // the first never arrived
					}
					if got := m.effects(t, effect); got != want {
						t.Errorf("%s was sent %d times, want %d", effect, got, want)
					}
				}
			})
		}
	}
}

// A person records the end of a killed probe: its names are known, and L10 goes on.
func TestPreservationAfterAKilledProbe(t *testing.T) {
	t.Parallel()
	m := writing(t, "\ndef dies(self):\n    os.mkdir('directory')\n    open('.nfs0001', 'w').close()\n    os._exit(1)\nProbe.semantics = dies\n")
	if _, err := m.step(t, "L03"); !isUncertain(err) {
		t.Fatal(err)
	}
	m.preserves(t)
	n := len(m.calls(t))
	if _, err := m.step(t, "L10"); !isUncertain(err) || len(m.calls(t)) != n {
		t.Fatalf("%v", err)
	}
	m.recordEnd(t, "L03-0.probe", strings.Replace(itDid, `"exit": 0`, `"exit": 137`, 1))
	m.withdrawn(t)
}

// Each doubt before the unmount leaves everything as it was.
func TestPreservationRefuses(t *testing.T) {
	t.Parallel()
	add := func(name, text string) func(*testing.T, *machines) {
		return func(t *testing.T, m *machines) {
			raw, err := os.ReadFile(m.path(name))
			must(t, err)
			m.file(t, name, string(raw)+text)
		}
	}
	for name, tc := range map[string]struct {
		before func(*testing.T, *machines)
		want   string
	}{
		"another mount":     {func(t *testing.T, m *machines) { m.record(t, func(r *made) { r.MountID++ }) }, "is not the one that create made"},
		"another view":      {add("mountinfo", "77 22 0:52 /sub /elsewhere rw - nfs 172.31.254.1:/ rw,addr=172.31.254.1,port=32049\n"), "another view"},
		"no daemon":         {func(t *testing.T, m *machines) { must(t, os.Remove(m.path("serving"))) }, "nfs-status"},
		"another volume":    {func(t *testing.T, m *machines) { m.record(t, func(r *made) { r.NodeID = r.VolumeID }) }, "create made"},
		"another epoch":     {func(_ *testing.T, m *machines) { m.req.Plan.Live.Volumes[0].Epoch = 2 }, "serves epoch 1"},
		"another record":    {func(t *testing.T, m *machines) { m.record(t, func(r *made) { r.PlanHash = "x" }) }, "for a person"},
		"no record":         {func(t *testing.T, m *machines) { must(t, os.Remove(madePath(m.req))) }, "for a person"},
		"another candidate": {func(t *testing.T, m *machines) { m.pin(t, "candidate", "other"); m.authorize(t) }, "versions"},
		"a removal": {func(t *testing.T, m *machines) {
			must(t, os.WriteFile(m.req.Plan.StateDir+"/smoke-sent.hfs-smoke-run-f0.L10-0.remove.json", []byte("{}"), 0o600))
			m.recordEnd(t, "L10-0.remove", strings.Replace(itDid, `"exit": 0`, `"exit": 10`, 1))
		}, "a removal of this volume"},
		"in use": {func(t *testing.T, m *machines) { m.file(t, "busy", "") }, "in use"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := failedRun(t)
			tc.before(t, m)
			before := m.tree(t)
			r, err := m.step(t, "L10")
			if err != nil || r.Success || r.ClientsStopped || r.PreservedFailedData || !strings.Contains(r.Message, tc.want) || m.tree(t) != before || m.effects(t, "stop") != 0 || (m.effects(t, "unmount") != 0) != (name == "in use") {
				t.Errorf("%q, %v, sent %q", r.Message, err, m.sent(t))
			}
			if name == "in use" { // one try for each L10, and the next may end it
				must(t, os.Remove(m.path("busy")))
				m.withdrawn(t)
			}
		})
	}
}

// After the unmount every L10 looks again for views and connections, and the daemon is not
// stopped while there is one; nor is a stop that did not do its work taken for one that did.
func TestPreservationWaitsForTheLastClient(t *testing.T) {
	t.Parallel()
	m := failedRun(t)
	refuses := func(want, last string) {
		t.Helper()
		r, err := m.step(t, "L10")
		if sent := m.sent(t); err != nil || r.PreservedFailedData || !strings.Contains(r.Message, want) || sent[len(sent)-1] != last || m.effects(t, "stop") != 0 || !m.exists("serving") {
			t.Fatalf("%q, %v, sent %q", r.Message, err, sent)
		}
	}
	m.file(t, "superblock-stays", "")
	refuses("still has views", "views-after")
	refuses("still has views", "views-after")
	m.file(t, "nfsfs", superblocks)
	m.file(t, "connections", "1")
	refuses("still has 1 connections", "views-after")
	must(t, os.Remove(m.path("connections")))
	sent := m.req.Plan.StateDir + "/smoke-sent.hfs-smoke-run-f0.L10-0.stop.json"
	must(t, os.WriteFile(sent, []byte("{}"), 0o600))
	m.recordEnd(t, "L10-0.stop", strings.Replace(itDid, `"exit": 0`, `"exit": 10`, 1))
	refuses("normal-unpublish", "views-after")
}

// restFault is one thing wrong with the volume at rest; begin returns what ends it.
type restFault struct {
	begin func() func()
	want  string
}

func (m *machines) restFaults(t *testing.T) map[string]restFault {
	t.Helper()
	at := func(name string) string { return m.path(volumeAt, name) }
	swap := func(name string) func() func() { // a file that is gone, until the end of the case
		return func() func() {
			must(t, os.Rename(at(name), m.path("away")))
			return func() { must(t, os.Rename(m.path("away"), at(name))) }
		}
	}
	changed := func(name string) func() func() {
		return func() func() {
			raw, err := os.ReadFile(at(name))
			must(t, err)
			must(t, os.WriteFile(at(name), append(slices.Clone(raw), ' '), 0o600))
			return func() { must(t, os.WriteFile(at(name), raw, 0o600)) }
		}
	}
	running := func(args ...string) func() func() {
		return func() func() {
			c := exec.Command(args[0], args[1:]...)
			must(t, c.Start())
			return func() { _ = c.Process.Kill(); _ = c.Wait() }
		}
	}
	return map[string]restFault{
		"mark":          {changed("run.json"), "recorded mark"},
		"configuration": {changed("config.json"), "recorded configuration"},
		"no volume":     {swap("volume/volume.json"), "kept failed: volume"},
		"a link": {func() func() {
			end := swap("volume")()
			must(t, os.Symlink(m.path("away"), at("volume")))
			return func() { must(t, os.Remove(at("volume"))); end() }
		}, "directory but a link"},
		"a process": {running("tail", "-f", at("config.json")), "end of all processes"},
		"another volume": {func() func() {
			var node string
			m.record(t, func(r *made) { node, r.NodeID = r.NodeID, r.VolumeID })
			return func() { m.record(t, func(r *made) { r.NodeID = node }) }
		}, "holds another volume"},
		"a PID file": {func() func() {
			m.file(t, m.control()+".pid", "1\n")
			return func() { must(t, os.Remove(m.path(m.control()+".pid"))) }
		}, "stopped daemon"},
		"the lock": {func() func() {
			end := running("sh", "-c", `exec 9<"$0"; flock 9; exec sleep 60`, at("volume/volume.json"))()
			for exec.Command("flock", "-n", at("volume/volume.json"), "true").Run() == nil { // until it has it
				continue
			}
			return end
		}, "lock is taken"},
	}
}

// What is wrong with the volume at rest is said, and nothing is touched.
func TestKeptLooksAtTheVolume(t *testing.T) {
	t.Parallel()
	m := failedRun(t)
	m.withdrawn(t)
	for name, tc := range m.restFaults(t) {
		end := tc.begin()
		before := m.tree(t)
		r, err := m.step(t, "L10")
		if err != nil || r.PreservedFailedData || !strings.Contains(r.Message, tc.want) || m.tree(t) != before {
			t.Errorf("%s: %q, %v", name, r.Message, err)
		}
		end()
	}
	m.withdrawn(t)
}

// Nothing was ever sent for the volume: its absence is looked up, not assumed.
func TestPreservationWithoutAVolume(t *testing.T) {
	t.Parallel()
	m := fakeMachinesWithAgent(t)
	m.preserves(t)
	r, err := m.step(t, "L10")
	if err != nil || !r.Success || !slices.Equal(r.Checks, labrunner.SmokeChecks(m.req)) || !r.ClientsStopped || !r.PreservedFailedData || r.VolumeDeleted || r.NoResidue || r.Epoch != 0 || r.Filesystem != "" || r.HostFilesystem != "" || r.NFS != nil || len(r.RetainedVolumes) != 1 {
		t.Fatalf("%+v, %v", r, err)
	}
	if k := r.RetainedVolumes[0]; k.Exists || k.Published || k.UsedBytes != 0 || k.ID != m.req.Volume || !k.RetainUntil.Equal(retainUntil(m.req.Plan)) {
		t.Errorf("%+v", k)
	}
	for _, there := range []string{volumeAt, m.control(), m.control() + ".pid", "mnt/hfs-smoke-run-f0"} {
		must(t, os.MkdirAll(m.path(there), 0o700))
		if r, err := m.step(t, "L10"); err != nil || r.Success || r.PreservedFailedData || !strings.Contains(r.Message, "create was never sent, but there is") {
			t.Errorf("%s: %q, %v", there, r.Message, err)
		}
		must(t, os.Remove(m.path(there)))
	}
	m.file(t, "mountinfo", otherLine+"77 22 0:52 / /elsewhere rw - nfs 172.31.254.1:/ rw,addr=172.31.254.1,port=32049\n")
	if r, err := m.step(t, "L10"); err != nil || r.Success || !strings.Contains(r.Message, "still has views") {
		t.Errorf("%q, %v", r.Message, err)
	}
	for _, effect := range []string{"unmount", "stop"} {
		if m.effects(t, effect) != 0 {
			t.Errorf("%s was sent", effect)
		}
	}
}

// create stopped before the mount was on record: nothing is touched, and a daemon may run.
func TestPreservationAfterAHalfCreate(t *testing.T) {
	t.Parallel()
	m := fakeMachinesWithAgent(t)
	m.file(t, "mount-fails", "")
	if r, err := m.step(t, "create"); err != nil || r.Success {
		t.Fatalf("%q, %v", r.Message, err)
	}
	m.preserves(t)
	n := len(m.calls(t))
	if r, err := m.step(t, "L10"); err != nil || r.Success || !strings.Contains(r.Message, "create did not end") || len(m.calls(t)) != n || !m.exists("serving") {
		t.Errorf("%q, %v", r.Message, err)
	}
}

// Names that no step left are said, and the volume is unmounted and kept all the same.
func TestForeignNamesAreSaid(t *testing.T) {
	t.Parallel()
	m := failedRun(t)
	m.file(t, "mnt/hfs-smoke-run-f0/of somebody", "x")
	r, err := m.step(t, "L10")
	if err != nil || !r.PreservedFailedData || !strings.Contains(r.Message, "foreign: of somebody") || m.exists("serving") || !m.exists("mnt/hfs-smoke-run-f0/of somebody") {
		t.Errorf("%q, %v", r.Message, err)
	}
}

func TestUnexpectedNames(t *testing.T) {
	t.Parallel()
	steps := map[string]operation{"s3": {Step: "L03-0", Directory: "s3", Files: []writtenFile{{Name: "b", Size: 2}}, OnlyIfCut: []string{cutDirectory, "a", nfsNames}},
		"s6": {Step: "L06-0", Directory: "s6", Unpredicted: []string{"db"}, OnlyIfCut: []string{"db-wal"}}}
	both := []name{{"s3", true, 1}, {"s3/b", false, 2}, {"s6", true, 1}, {"s6/db", false, 9}}
	for text, tc := range map[string]struct {
		list  []name
		whole bool
		want  string
	}{
		"whole":                      {both, true, ""},
		"cut, all there":             {both, false, ""},
		"cut, nothing there":         {nil, false, ""},
		"cut, more":                  {append(slices.Clone(both), name{"s3/directory", true, 0}, name{"s3/a", false, 7}, name{"s3/.nfs01", false, 0}, name{"s6/db-wal", false, 5}), false, ""},
		"whole, more":                {append(slices.Clone(both), name{"s3/a", false, 7}), true, "foreign: s3/a"},
		"whole, .nfs":                {append(slices.Clone(both), name{"s3/.nfs01", false, 0}), true, "foreign: s3/.nfs01"},
		"whole, another size":        {[]name{both[0], {"s3/b", false, 3}, both[2], both[3]}, true, "missing or not of 2 bytes: s3/b"},
		"whole, a file less":         {both[:3], true, "missing: s6/db"},
		"whole, nothing":             {nil, true, "missing"},
		"another step's name":        {[]name{{"s6/a", false, 1}}, false, "foreign: s6/a"},
		"a file for the directory":   {[]name{{"s3/directory", false, 1}}, false, "foreign"},
		"a directory for a file":     {[]name{{"s3/b", true, 1}}, false, "foreign: s3/b"},
		"a directory for .nfs":       {[]name{{"s3/.nfs01", true, 1}}, false, "foreign"},
		"in the directory":           {[]name{{"s3/directory/a", false, 1}}, false, "foreign"},
		"a file for the step":        {[]name{{"s3", false, 1}}, false, "foreign: s3"},
		"a directory without record": {[]name{{"s4", true, 1}}, false, "foreign: s4"},
		"beside them":                {[]name{{".nfs01", false, 1}}, false, "foreign: .nfs01"},
	} {
		err := unexpected(tc.list, steps, func(string) bool { return tc.whole })
		if (err == nil) != (tc.want == "") || err != nil && !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v", text, err)
		}
	}
	for _, line := range []string{"regular file,1", "symbolic link,1,./a", "regular file,x,./a", "regular file,1,/a", "a name with\n"} {
		if _, err := readNames(line + "\n"); err == nil {
			t.Errorf("%q passes", line)
		}
	}
}

// The real probe, killed before each of its calls: what the guest's script lists is never
// foreign, and after a whole run it is exactly the record.
func TestNamesAfterEachKill(t *testing.T) {
	t.Parallel()
	if os.Geteuid() != 0 {
		t.Skip("NOT TESTED: needs root")
	}
	for op := range probeChecks {
		t.Run(op, func(t *testing.T) {
			t.Parallel()
			// As runProbe has it.
			req := labrunner.SmokeRequest{Operation: op, PlanHash: strings.Repeat("a", 64)}
			req.Plan.RunID, req.Plan.Live = "run", &labrunner.LivePlan{UID: 21001, GID: 21001}
			o := operationOf(req, nil, 1)
			for kill := 0; ; kill += every(5) {
				dir := t.TempDir()
				_, _, killed := runProbe(t, dir, op, kill)
				c, err := script{name: "names", body: namesBody, args: []string{dir}}.command()
				must(t, err)
				raw, err := exec.CommandContext(context.Background(), "sh", "-c", c.line).Output()
				must(t, err)
				said, _ := lastLine(string(raw))
				list, err := readNames(said)
				must(t, err)
				if err := unexpected(list, map[string]operation{o.Directory: o}, func(string) bool { return killed == nil }); err != nil {
					t.Errorf("killed at %s: %v", strconv.Itoa(kill), err)
				}
				if killed == nil {
					return
				}
			}
		})
	}
}
