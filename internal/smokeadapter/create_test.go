package smokeadapter

import (
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/labrunner"
)

func fakeMachines(t *testing.T) *machines {
	t.Helper()
	t.Parallel()
	return fakeMachinesWithAgent(t)
}

func fakeMachinesWithAgent(t *testing.T) *machines {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return newMachines(t, labWithAgent(t, "create"), self, "")
}

func (m *machines) mustCreate(t *testing.T) {
	t.Helper()
	r, err := m.step(t, "create")
	if err != nil || !r.Success || !slices.Equal(r.Checks, []string{"dedicated-volume", "quota", "local-primary", "run-ownership"}) {
		log, _ := os.ReadFile(m.path("db/run/hfs-smoke-run-f0/daemon.log"))
		t.Fatalf("create: %q, %q, %v; daemon: %s", r.Checks, r.Message, err, log)
	}
	if err := labrunner.CheckSmokeMount(m.req.Plan.Live.Volumes[0], r.NFS); err != nil || r.Epoch != 1 || r.HostFilesystem != "homelabfs-nfs" || r.Filesystem != "nfs" {
		t.Fatalf("%+v, %v", r, err)
	}
}

var (
	createScripts  = []string{"host-dir", "node-init", "config", "volume-init", "serve", "mount"}
	cleanupScripts = []string{"views-before", "unmount", "views-after", "stop", "log", "remove", "mount-point", "residue", "residue"}
)

func TestCreateAndCleanup(t *testing.T) { createAndCleanup(t, fakeMachines(t)) }

func createAndCleanup(t *testing.T, m *machines, created ...func()) {
	m.mustCreate(t)
	for _, look := range created {
		look()
	}
	mounted, err := os.ReadFile(m.path("mounted"))
	if want := "-t nfs -o " + mountOptions(32049) + " 172.31.254.1:/ " + m.path("mnt/hfs-smoke-run-f0\n"); err != nil || string(mounted) != want {
		t.Errorf("mounted %q, want %q", mounted, want)
	}
	for _, c := range m.calls(t) {
		if strings.Contains(c, "nfs-serve") != strings.HasPrefix(c, "host timeout --foreground -k 5 ") {
			t.Errorf("only the daemon outlives its command: %s", c)
		}
	}
	// Never twice: neither the same step again nor over what is there.
	if r, err := m.step(t, "create"); err != nil || r.Success || !slices.Equal(m.sent(t), createScripts) {
		t.Errorf("again: %q, %v, %q", r.Message, err, m.sent(t))
	}
	r, err := m.step(t, "L10")
	if err != nil || !r.Success || !slices.Equal(r.Checks, []string{"clients-stopped", "normal-unpublish", "volume-deleted", "no-residue", "health-unchanged"}) || r.Message != "" || !r.ClientsStopped || !r.VolumeDeleted || !r.NoResidue || r.PreservedFailedData {
		t.Fatalf("L10: %+v, %v", r, err)
	}
	if err := labrunner.CheckSmokeMount(m.req.Plan.Live.Volumes[0], r.NFS); err != nil {
		t.Error(err)
	}
	if got := m.sent(t)[len(createScripts):]; !slices.Equal(got, cleanupScripts) {
		t.Errorf("L10 sent %q", got)
	}
	for name, want := range map[string]int{"db": 0, "run": 0, "mnt": 0} {
		if left, err := os.ReadDir(m.path(name)); err != nil || len(left) != want {
			t.Errorf("%s: %v, %v", name, left, err)
		}
	}
	table, err := os.ReadFile(m.path("mountinfo"))
	if err != nil || string(table) != otherLine {
		t.Errorf("mounts: %q, %v", table, err)
	}
}

// What a failed create leaves stays, and nothing more is sent.
func TestCreateStops(t *testing.T) {
	t.Parallel()
	for name, tc := range sample(t, 3, map[string]struct {
		before    func(*testing.T, *machines)
		sent      int
		want      string
		uncertain bool
	}{
		"directory is there": {func(t *testing.T, m *machines) {
			if err := os.MkdirAll(m.path("db/run/hfs-smoke-run-f0"), 0o700); err != nil {
				t.Fatal(err)
			}
		}, 1, "host-dir failed: volume directory", false},
		"run is a link": {func(t *testing.T, m *machines) {
			if err := os.Symlink(m.dir, m.path("db/run")); err != nil {
				t.Fatal(err)
			}
		}, 1, "failed: link", false},
		"old PID file": {func(t *testing.T, m *machines) {
			if err := os.Mkdir(m.path("run"), 0o700); err != nil {
				t.Fatal(err)
			}
			m.file(t, strings.Replace(pidFile(labrunner.SmokeControlDir("run", "hfs-smoke-run-f0")), labrunner.SmokeControlRoot, "run", 1), "1")
		}, 2, "failed: free PID file", false},
		"mounted already": {func(t *testing.T, m *machines) {
			m.file(t, "mountinfo", otherLine+strings.Replace(nfsLine(t), labMount, m.path("mnt/hfs-smoke-run-f0"), 1))
		}, 0, "1 mounts", false},
		"another binary": {func(t *testing.T, m *machines) { m.pin(t, "candidate", "other"); m.authorize(t) }, 0, "versions (", false},
		"daemon dies":    {func(t *testing.T, m *machines) { m.file(t, "dies", "") }, 5, "failed: daemon", false},
		"mount fails":    {func(t *testing.T, m *machines) { m.file(t, "mount-fails", "") }, 6, "failed: mount", false},
		"mounted twice": {func(t *testing.T, m *machines) {
			l := strings.Replace(nfsLine(t), labMount, m.path("mnt/hfs-smoke-run-f0"), 1)
			m.file(t, "line", l+strings.Replace(l, "40 22", "41 40", 1))
		}, 6, "2 mounts", true},
	}) {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := fakeMachinesWithAgent(t)
			tc.before(t, m)
			r, err := m.step(t, "create")
			said := r.Message
			if err != nil {
				said = err.Error()
			}
			if r.Success || isUncertain(err) != tc.uncertain || !strings.Contains(said, tc.want) || !slices.Equal(m.sent(t), createScripts[:tc.sent]) {
				t.Errorf("%q, %v, sent %q", r.Message, err, m.sent(t))
			}
			if made, err := os.Stat(madePath(m.req)); err == nil {
				t.Errorf("a record of a mount that is not proven: %v", made.Name())
			}
			// Without create's record L10 contacts nobody.
			before := len(m.calls(t))
			if r, err := m.step(t, "L10"); err != nil || r.Success || !strings.Contains(r.Message, "no record of what create made") || len(m.calls(t)) != before {
				t.Errorf("L10: %q, %v", r.Message, err)
			}
		})
	}
}

// L10 takes away only what create recorded, and stops at the first thing that differs.
func TestCleanupStops(t *testing.T) {
	t.Parallel()
	const target = "mnt/hfs-smoke-run-f0"
	table := func(from, to string) func(*testing.T, *machines) {
		return func(t *testing.T, m *machines) {
			raw, err := os.ReadFile(m.path("mountinfo"))
			if err != nil || !strings.Contains(string(raw), from) {
				t.Fatalf("%q, %v", raw, err)
			}
			m.file(t, "mountinfo", strings.Replace(string(raw), from, to, 1))
		}
	}
	for name, tc := range sample(t, 3, map[string]struct {
		before func(*testing.T, *machines)
		sent   int
		want   string
	}{
		"another mount ID": {table("40 22 ", "50 22 "), 0, "not the one that create made"},
		"another device":   {table(" 0:52 ", " 0:53 "), 0, "not the one that create made"},
		"another source":   {table("- nfs 172.31.254.1:/", "- nfs 172.31.254.3:/"), 0, "not the one that create made"},
		"no mount":         {func(t *testing.T, m *machines) { m.file(t, "mountinfo", otherLine) }, 0, "0 mounts"},
		"a mount over it": {func(t *testing.T, m *machines) {
			table(otherLine, otherLine+"60 40 0:60 / "+m.path(target)+" rw - tmpfs t rw\n")(t, m)
		}, 0, "2 mounts"},
		"daemon is gone": {func(t *testing.T, m *machines) {
			if err := os.Remove(m.path("serving")); err != nil {
				t.Fatal(err)
			}
		}, 0, "nfs-status on the host: status 1"},
		"in use": {func(t *testing.T, m *machines) { m.file(t, "busy", "") }, 2, "in use"},
		"a view is left": {func(t *testing.T, m *machines) {
			m.file(t, "view", "70 22 0:52 / /elsewhere rw - nfs 172.31.254.1:/ rw\n")
		}, 3, "still has views"},
		"foreign mount afterwards": {func(t *testing.T, m *machines) {
			m.file(t, "view", "71 22 0:60 / "+m.path(target)+" rw - tmpfs t rw\n")
		}, 3, "that create did not make"},
		"another daemon": {func(t *testing.T, m *machines) {
			m.file(t, strings.Replace(pidFile(labrunner.SmokeControlDir("run", "hfs-smoke-run-f0")), labrunner.SmokeControlRoot, "run", 1), "1\n")
		}, 4, "failed: recorded PID"},
		"another mark": {func(t *testing.T, m *machines) { m.file(t, "db/run/hfs-smoke-run-f0/run.json", "{}") }, 6, "failed: recorded mark"},
		"another configuration": {func(t *testing.T, m *machines) {
			raw, err := os.ReadFile(m.path("db/run/hfs-smoke-run-f0/config.json"))
			if err != nil {
				t.Fatal(err)
			}
			m.file(t, "db/run/hfs-smoke-run-f0/config.json", string(raw)+"\n")
		}, 6, "failed: recorded configuration"},
	}) {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := fakeMachinesWithAgent(t)
			m.mustCreate(t)
			tc.before(t, m)
			r, err := m.step(t, "L10")
			if err != nil || r.Success || r.VolumeDeleted || r.NoResidue || !strings.Contains(r.Message, tc.want) || !slices.Equal(m.sent(t)[len(createScripts):], cleanupScripts[:tc.sent]) {
				t.Errorf("%q, %v, sent %q", r.Message, err, m.sent(t)[len(createScripts):])
			}
			if r.ClientsStopped != (tc.sent > 3) {
				t.Errorf("clients stopped: %v", r.ClientsStopped)
			}
			if !m.exists("db/run/hfs-smoke-run-f0/volume/source/data") || !m.exists(target) || name != "daemon is gone" && m.exists("serving") != (tc.sent < 5) {
				t.Error("something was taken away")
			}
		})
	}
}

// An unmount in use has a known end, and its record allows a new attempt.
func TestCleanupAfterBusy(t *testing.T) {
	m := fakeMachines(t)
	m.mustCreate(t)
	m.file(t, "busy", "")
	if r, err := m.step(t, "L10"); err != nil || !strings.Contains(r.Message, "in use") {
		t.Fatal(r.Message, err)
	}
	// The runner now asks for preservation, which is off.
	m.req.PreserveFailedData = true
	before := len(m.calls(t))
	if r, err := m.step(t, "L10"); err != nil || !strings.Contains(r.Message, "after a failed run is off") || len(m.calls(t)) != before {
		t.Fatal(r.Message, err)
	}
	m.req.PreserveFailedData = false
	if err := os.Remove(m.path("busy")); err != nil {
		t.Fatal(err)
	}
	if r, err := m.step(t, "L10"); err != nil || !r.VolumeDeleted || !r.NoResidue {
		t.Fatal(r.Message, err)
	}
	if _, err := os.Stat(m.req.Plan.StateDir + "/smoke-ended.hfs-smoke-run-f0.L10-0.unmount.2.json"); err != nil {
		t.Error(err)
	}
}

func TestCleanupWithAnOpenEnd(t *testing.T) {
	m := fakeMachines(t)
	m.mustCreate(t)
	before := len(m.calls(t))
	if err := os.WriteFile(m.req.Plan.StateDir+"/smoke-sent.hfs-smoke-run-f0.L02-0.probe.json", []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := m.step(t, "L10"); !isUncertain(err) || len(m.calls(t)) != before {
		t.Errorf("%v", err)
	}
}

// A script's status alone proves nothing, whatever it is.
func TestScriptProof(t *testing.T) {
	s := script{name: "x"}
	for _, tc := range []struct {
		out  string
		exit int
		ok   bool
	}{
		{"hfs-smoke x done\n", 0, true}, {"y\nhfs-smoke x done\n", 0, true}, {"hfs-smoke x failed: a\n", 10, true}, {"hfs-smoke x busy\n", 11, true},
		{"", 0, false}, {"hfs-smoke x done", 0, false}, {"hfs-smoke x done\ny\n", 0, false}, {"hfs-smoke y done\n", 0, false}, {"a hfs-smoke x done\n", 0, false},
		{"hfs-smoke x done\n", 10, false}, {"hfs-smoke x done\n", 11, false}, {"hfs-smoke x busy\n", 10, false}, {"hfs-smoke x failed: a\n", 0, false}, {"hfs-smoke x done\n", 1, false},
	} {
		if err := s.proof(Result{Stdout: []byte(tc.out), Exit: tc.exit}); (err == nil) != tc.ok {
			t.Errorf("%q, %d: %v", tc.out, tc.exit, err)
		}
	}
	for _, bad := range []string{"", "a b", "$x", "a;b", "a'b", "a\nb", "*"} {
		if _, err := (script{name: "x", args: []string{bad}}).command(); err == nil {
			t.Errorf("argument %q passes", bad)
		}
	}
}

// Every script is one that any login shell hands to sh unchanged, and that sh can read.
func TestScriptsArePlain(t *testing.T) {
	for name, body := range map[string]string{"host-dir": hostDirBody, "node-init": nodeInitBody, "config": configBody, "volume-init": volumeInitBody, "serve": serveBody,
		"mount": mountBody, "unmount": unmountBody, "views-before": viewsBody, "stop": stopBody, "log": logBody, "remove": removeBody, "mount-point": rmdirBody, "residue": residueBody, "journal": journalBody, "names": namesBody, "kept": keptBody,
		"formed-node-init": formedNodeInit, "formed-serve": formedServe, "new-file": newFileBody, "etcd-files": etcdFilesBody, "identity": identityBody, "authority": authorityBody, "install": installBody, "formed-stop": formedStop, "formed-kept": formedKept} {
		c, err := script{name: name, body: body}.command()
		if err != nil || strings.ContainsAny(body, "'\\!\n") || strings.ContainsAny(rootQuery, "\\!\n") {
			t.Errorf("%s: %v, %q", name, err, body)
		}
		if out, err := exec.Command("sh", "-n", "-c", c.line).CombinedOutput(); err != nil {
			t.Errorf("%s: %v, %s", name, err, out)
		}
		inner := strings.TrimSuffix(strings.TrimPrefix(c.line, "sh -c '"), "' hfs-smoke")
		if out, err := exec.Command("sh", "-n", "-c", inner).CombinedOutput(); err != nil {
			t.Errorf("%s: %v, %s", name, err, out)
		}
	}
}

// What create asks for is what the mount check accepts, in the kernel's words.
func TestMountOptionsPassTheCheck(t *testing.T) {
	v := labrunner.SmokeVolume{NFSServer: "172.31.254.1", NFSPort: 32049}
	if got, want := mountOptions(v.NFSPort), "rw,nosuid,nodev,port=32049,mountport=32049,vers=3,proto=tcp,mountproto=tcp,nolock,hard,timeo=600,retrans=2,actimeo=1,lookupcache=positive"; got != want {
		t.Errorf("%s, want %s", got, want)
	}
	asked := strings.NewReplacer("actimeo=1", "acregmin=1,acregmax=1,acdirmin=1,acdirmax=1", "lookupcache=positive", "lookupcache=pos").Replace(mountOptions(v.NFSPort))
	seen := labrunner.SmokeNFSMount{Type: "nfs", Source: "172.31.254.1:/", Root: "/", Options: []string{"rw", "nosuid", "nodev"},
		SuperOptions: append(strings.Split(asked, ","), "addr=172.31.254.1", "mountaddr=172.31.254.1")}
	if err := labrunner.CheckSmokeMountTable(v, seen); err != nil {
		t.Error(err)
	}
}
