package smokeadapter

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"git.buetow.org/homelabfs/internal/labrunner"
)

// realProbe is tools/lab/smoke-probe.py with one change: it opens a directory of the test
// instead of the mount, and reports the mount that the shared fixture accepts. "more" comes
// after it.
func (m *machines) realProbe(t *testing.T, more string) {
	t.Helper()
	raw, err := os.ReadFile("../../tools/lab/smoke-probe.py")
	must(t, err)
	seen := acceptedMount(t)
	mount, err := json.Marshal(seen)
	must(t, err)
	must(t, os.MkdirAll(m.path("export"), 0o700))
	change := fmt.Sprintf(`
def open_directory(self):
    self.nfs = json.loads(%q)
    self.nfs.update(root_file_id=self.request["root_file_id"], root_inode=self.request["root_file_id"])
    return os.open(%q, os.O_RDONLY | os.O_DIRECTORY)


Probe.open_mount = open_directory
%s

if __name__ == "__main__":`, mount, m.path("export"), more)
	head, tail, ok := strings.Cut(string(raw), "\nif __name__ == \"__main__\":")
	if !ok {
		t.Fatal("the probe is another one")
	}
	m.pin(t, "probe", head+change+tail)
}

// writing is a lab with a volume that create made and a plan that lets the probe write.
func writing(t *testing.T, more string) *machines {
	t.Helper()
	m := fakeMachinesWithAgent(t)
	m.letWrite(t, more)
	m.mustCreate(t)
	// Steps can fail here and nobody writes that down, so the lab does not say that none did.
	must(t, os.Remove(filepath.Join(m.req.Plan.StateDir, journalName)))
	return m
}

// letWrite is for a lab without a volume: the plan lets the probe write, and the volume gets a
// mirror.
func (m *machines) letWrite(t *testing.T, more string) {
	t.Helper()
	p := &m.req.Plan
	p.Budget.IOBytes, p.Live.MaxOperations, p.Live.GuestWrites = 16<<20, 1000, true
	p.Live.UID, p.Live.GID, p.Live.DeniedUID = 21001, 21001, 21002
	if os.Geteuid() != 0 { // nobody else may give a file away
		p.Live.UID, p.Live.GID = os.Getuid(), os.Getgid()
	}
	m.realProbe(t, more)
	m.file(t, "mirrors", "")
}

// ranClean writes the journal of a runner that saw no step fail.
func (m *machines) ranClean(t *testing.T) {
	t.Helper()
	m.stateFile(t, journalName, `{"plan_hash":"`+m.req.PlanHash+`","results":[{"id":"L10-0","phase":"cleanup","status":"started"}]}`)
}

func (m *machines) recorded(t *testing.T) operation {
	t.Helper()
	var o operation
	must(t, labrunner.ReadJSON(operationPath(m.req), &o))
	return o
}

// Each step passes with the real probe's own code, and leaves exactly what the controller
// wrote down before. L09 names what is missing.
func TestProbeWritesWhatTheRecordSays(t *testing.T) {
	t.Parallel()
	for operation, checks := range probeChecks {
		t.Run(operation, func(t *testing.T) {
			t.Parallel()
			if operation == "L04" && os.Geteuid() != 0 {
				t.Skip("NOT TESTED: other identities need root")
			}
			m := writing(t, "")
			r, err := m.step(t, operation)
			if err != nil || r.Success != (operation != "L09") || operation != "L09" && !slices.Equal(r.Checks, checks) || r.IOBytes <= 0 || r.Operations <= 0 {
				t.Fatalf("%+v, %v", r, err)
			}
			if operation == "L09" && (!slices.Equal(r.Checks, []string{"bounded-mix", "health-after"}) || !strings.Contains(r.Message, noReplicas) || !strings.Contains(r.Message, noUsedBytes)) {
				t.Errorf("%q, %q", r.Checks, r.Message)
			}
			if err := labrunner.CheckSmokeMount(m.req.Plan.Live.Volumes[0], r.NFS); err != nil || r.Epoch != 1 || r.Filesystem != "nfs" || r.HostFilesystem != labrunner.SmokeHostFilesystem {
				t.Errorf("%+v, %v", r, err)
			}
			for _, check := range checks {
				if len(r.Evidence[check]) < 100 {
					t.Errorf("%s: evidence %s", check, r.Evidence[check])
				}
			}
			m.compare(t, m.recorded(t))
			// Never twice.
			before := len(m.calls(t))
			again, err := m.step(t, operation)
			if err != nil || again.Success || !strings.Contains(again.Message, "record of the operation") || strings.Contains(strings.Join(m.calls(t)[before:], ""), "hashlib") {
				t.Errorf("again: %q, %v", again.Message, err)
			}
		})
	}
}

// compare holds what is in the export to a record.
func (m *machines) compare(t *testing.T, o operation) {
	t.Helper()
	entries, err := os.ReadDir(m.path("export", o.Directory))
	must(t, err)
	want := slices.Clone(o.Unpredicted)
	for _, f := range o.Files {
		want = append(want, f.Name)
		at := m.path("export", o.Directory, f.Name)
		raw, err := os.ReadFile(at)
		must(t, err)
		info, err := os.Stat(at)
		must(t, err)
		st := info.Sys().(*syscall.Stat_t)
		if len(raw) != f.Size || sum(raw) != f.SHA256 || f.Owner != nil && *f.Owner != (owner{int(st.Uid), int(st.Gid)}) || f.Mode != "" && f.Mode != fmt.Sprintf("%04o", info.Mode().Perm()) {
			t.Errorf("%s: %d bytes, %v, %d:%d; the record says %+v", f.Name, len(raw), info.Mode(), st.Uid, st.Gid, f)
		}
	}
	var got []string
	for _, e := range entries {
		got = append(got, e.Name())
	}
	slices.Sort(want)
	if !slices.Equal(got, want) || len(got) == 0 || o.PlanHash != m.req.PlanHash || o.Step != m.req.Step.ID {
		t.Errorf("the export has %q, the record says %q: %+v", got, want, o)
	}
}

// Without the plan's word nothing is sent, also not over a volume that is ready for it.
func TestGuestWritesAreOff(t *testing.T) {
	t.Parallel()
	m := writing(t, "")
	m.req.Plan.Live.GuestWrites = false
	before := len(m.calls(t))
	for operation := range probeChecks {
		r, err := m.step(t, operation)
		if err != nil || r.Success || !r.Terminal || !strings.Contains(r.Message, "is off") || len(m.calls(t)) != before {
			t.Errorf("%s: %+v, %v", operation, r, err)
		}
		if _, err := os.Stat(operationPath(m.req)); err == nil {
			t.Errorf("%s: a record", operation)
		}
	}
	raw, err := json.Marshal(m.req.Plan)
	must(t, err)
	if strings.Contains(string(raw), "guest_writes") {
		t.Error("the switch is in a plan that does not set it, so the hashes of all plans change")
	}
}

// Whatever differs before the probe keeps it from being sent.
func TestWorkloadStopsBeforeTheProbe(t *testing.T) {
	t.Parallel()
	table := func(from, to string) func(*testing.T, *machines) {
		return func(t *testing.T, m *machines) {
			raw, err := os.ReadFile(m.path("mountinfo"))
			must(t, err)
			if !strings.Contains(string(raw), from) {
				t.Fatal(string(raw))
			}
			m.file(t, "mountinfo", strings.Replace(string(raw), from, to, 1))
		}
	}
	for name, tc := range sample(t, 3, map[string]struct {
		before func(*testing.T, *machines)
		want   string
	}{
		"no record of create": {func(t *testing.T, m *machines) { must(t, os.Remove(madePath(m.req))) }, "no record of what create made"},
		"another volume":      {func(t *testing.T, m *machines) { m.record(t, func(r *made) { r.NodeID = r.VolumeID }) }, "create made"},
		"another mount":       {table("40 22 ", "50 22 "), "not the one that create made"},
		"another option":      {table("hard", "soft"), "mount"},
		"no mount":            {func(t *testing.T, m *machines) { m.file(t, "mountinfo", otherLine) }, "0 mounts"},
		"no daemon":           {func(t *testing.T, m *machines) { must(t, os.Remove(m.path("serving"))) }, "nfs-status on the host"},
		"another binary":      {func(t *testing.T, m *machines) { m.pin(t, "candidate", "other"); m.authorize(t) }, "SHA-256"},
		"expired":             {func(_ *testing.T, m *machines) { m.req.Plan.Expires = m.req.Plan.Created }, "not valid now"},
		"open end": {func(t *testing.T, m *machines) {
			must(t, os.WriteFile(m.req.Plan.StateDir+"/smoke-sent.hfs-smoke-run-f0.L02-0.probe.json", []byte("{}"), 0o600))
		}, "earlier command is unknown"},
	}) {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := writing(t, "")
			tc.before(t, m)
			r, err := m.step(t, "L03")
			said := r.Message
			if err != nil {
				said = err.Error()
			}
			if r.Success || isUncertain(err) != (name == "open end") || !strings.Contains(said, tc.want) || strings.Contains(strings.Join(m.calls(t), ""), "hashlib") {
				t.Errorf("%q, %v", r.Message, err)
			}
			if left, err := os.ReadDir(m.path("export")); err != nil || len(left) != 0 {
				t.Errorf("written: %v, %v", left, err)
			}
		})
	}
}

// What the probe says is held to the plan and to the record, and what is not certified is
// uncertain: then neither another step nor L10 sends anything with effects.
func TestWorkloadJudgesTheProbe(t *testing.T) {
	t.Parallel()
	const run = "\nplain = Probe.run\ndef run(self):\n    said = plain(self)\n    %s\n    return said\nProbe.run = run\n"
	for name, tc := range sample(t, 3, map[string]struct {
		more, want string
		uncertain  bool
	}{
		"a failed assertion":  {"\ndef bad(*_):\n    raise RuntimeError('squashed')\nProbe.bytes_io = bad\n", "failed with status 10: squashed", false},
		"no owner change":     {"\nos.fchown = lambda *_: None\nos.stat = (lambda real: lambda p, **k: real('/' if p == 'payload' else p, **k))(os.stat)\n", "numeric-identities", false},
		"another content":     {fmt.Sprintf(run, `said["history"][0]["sha256"] = "0" * 64`), "the record says", false},
		"another owner":       {fmt.Sprintf(run, `said["history"][0]["uid"] += 1`), "the record says", false},
		"no history":          {fmt.Sprintf(run, `said["history"] = []`), "the record says", false},
		"a check less":        {fmt.Sprintf(run, `said["checks"].pop()`), "proved", false},
		"a check more":        {fmt.Sprintf(run, `said["checks"].append("health-after")`), "proved", false},
		"too many bytes":      {fmt.Sprintf(run, `said["io_bytes"] = 1 << 30`), "beyond the plan's share", false},
		"too many operations": {fmt.Sprintf(run, `said["operations"] = 143`), "beyond the plan's share", false},
		"no operations":       {fmt.Sprintf(run, `said["operations"] = 0`), "beyond the plan's share", false},
		"another inode":       {fmt.Sprintf(run, `said["nfs"]["root_file_id"] = 5`), "compared with inode 5", false},
		"another device":      {fmt.Sprintf(run, `said["nfs"]["device"] = "0:53"`), "is now on", false},
		"a child left":        {fmt.Sprintf(run, `said["uncertain_children"] = [42]`), "all its processes ended", true},
		"it dies":             {"\ndef dies(*_):\n    os._exit(1)\nProbe.bytes_io = dies\n", "status 1", true},
	}, "another device", "another owner", "no operations", "too many operations") {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := writing(t, tc.more)
			r, err := m.step(t, "L02")
			said := r.Message
			if err != nil {
				said = err.Error()
			}
			if r.Success || isUncertain(err) != tc.uncertain || !strings.Contains(said, tc.want) || len(r.Checks) != 0 {
				t.Fatalf("%q, %q, %v", r.Checks, r.Message, err)
			}
			if m.recorded(t).Operation != "L02" {
				t.Error("no record")
			}
			if !tc.uncertain {
				return
			}
			for _, next := range []string{"L03", "L10"} {
				before := len(m.calls(t))
				if _, err := m.step(t, next); !isUncertain(err) || len(m.calls(t)) != before {
					t.Errorf("%s goes on: %v", next, err)
				}
			}
		})
	}
}

// The daemon is asked again when the probe has ended: a step over two of its lives, or with
// one that is gone, proves nothing.
func TestDaemonAfterTheProbe(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct{ then, want string }{
		"gone":    {"os.unlink(%q)", "f0 after: nfs-status"},
		"another": {"open(%q, 'w').write('later')", "started again during the step"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := fakeMachinesWithAgent(t)
			at := map[string]string{"gone": m.path("serving"), "another": m.path("restarted")}[name]
			p := &m.req.Plan
			p.Budget.IOBytes, p.Live.MaxOperations, p.Live.GuestWrites = 16<<20, 1000, true
			m.file(t, "mirrors", "")
			m.realProbe(t, "\nplain = Probe.run\ndef run(self):\n    said = plain(self)\n    "+fmt.Sprintf(tc.then, at)+"\n    return said\nProbe.run = run\n")
			m.mustCreate(t)
			r, err := m.step(t, "L03")
			if err != nil || r.Success || !strings.Contains(r.Message, tc.want) || slices.Contains(r.Checks, "mkdir-rmdir") {
				t.Errorf("%q, %q, %v", r.Checks, r.Message, err)
			}
		})
	}
}

// A whole run on one volume: create, all steps that write, L10.
func TestWorkloadsAndCleanup(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("NOT TESTED: L04 needs root")
	}
	t.Parallel()
	m := writing(t, "")
	for _, operation := range probeOperations[1:] {
		if r, err := m.step(t, operation); err != nil || !r.Success && operation != "L09" {
			t.Fatalf("%s: %q, %v", operation, r.Message, err)
		}
	}
	m.ranClean(t)
	r, err := m.step(t, "L10")
	if err != nil || !r.Success {
		t.Fatalf("%q, %v", r.Message, err)
	}
	for _, operation := range probeOperations[1:] {
		if !strings.Contains(string(r.Evidence["clients-stopped"]), operation+"-0.probe") {
			t.Errorf("L10 does not know of %s: %s", operation, r.Evidence["clients-stopped"])
		}
	}
	records, err := filepath.Glob(m.req.Plan.StateDir + "/smoke-operation.*")
	if err != nil || len(records) != 6 {
		t.Errorf("%q, %v", records, err)
	}
}

// The probe's lists here are the driver's and the probe's own.
func TestProbeChecksAreTheDrivers(t *testing.T) {
	for operation, checks := range probeChecks {
		all := labrunner.SmokeChecks(labrunner.SmokeRequest{Operation: operation})
		if !slices.Contains(probeOperations[1:], operation) || !slices.Equal(all[:len(checks)], checks) || operation != "L09" && len(all) != len(checks) {
			t.Errorf("%s: %q, the driver wants %q", operation, checks, all)
		}
	}
	if len(probeChecks) != len(probeOperations)-1 {
		t.Error("an operation is missing")
	}
	if _, err := exec.LookPath("python3"); err != nil {
		t.Fatal(err)
	}
}
