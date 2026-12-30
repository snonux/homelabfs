package smokeadapter

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/labrunner"
)

// The removal of a volume on three nodes. Each fake node has its own directory, and all scripts
// run there for real. What the script does that both kinds of volume share is attacked in
// removal_attack_test.go and look_attack_test.go; here are the names that are others, and that
// a doubt about one node keeps all three.

// nodeTree lists all that is below the two roots of a node, with links and modes.
func (m *machines) nodeTree(t *testing.T, name string) string {
	t.Helper()
	c := exec.Command("sh", "-c", "find db formed ca cert key -printf '%p %M %l\n' | grep -v '\\.pid ' | sort")
	c.Dir = m.path(nodeAt[name])
	out, err := c.Output()
	must(t, err)
	return string(out)
}

// around makes neighbours of the volume on every node: another volume of the run, another run,
// and their control directories.
func (m *machines) around(t *testing.T) {
	t.Helper()
	for _, at := range nodeAt {
		for _, d := range []string{"db/run/hfs-smoke-run-f1", "db/run2/hfs-smoke-run-f0", "formed/0123456789ab/normal-journal"} {
			must(t, os.MkdirAll(m.path(at+d), 0o700))
			m.file(t, at+d+"/node.json", "a neighbour's")
		}
	}
}

func (m *machines) hasVolume(name string) (host, control bool) {
	return m.exists(nodeAt[name] + volumeAt), m.exists(nodeAt[name] + m.formedAt())
}

// A clean L10 takes the volume from all three nodes, with nothing else, and has the logs.
func TestCleanL10RemovesAFormedVolume(t *testing.T) {
	m := threeNodes(t)
	before := map[string]string{}
	m.around(t)
	for name := range nodeAt {
		before[name] = m.nodeTree(t, name)
	}
	m.mustCreate(t)
	first := len(m.sent(t))
	r, err := m.step(t, "L10")
	if err != nil || !r.Success || !r.VolumeDeleted || !r.NoResidue || !r.ClientsStopped || r.PreservedFailedData || !slices.Equal(r.Checks, labrunner.SmokeChecks(m.req)) {
		t.Fatalf("%+v, %v", r, err)
	}
	want := []string{"views-before", "unmount", "views-after", "stop", "stop-b", "stop-a", "log", "removable", "log", "removable", "log", "removable", "remove-a", "remove-b", "remove", "mount-point", "residue", "residue", "residue", "residue"}
	if got := m.since(t, first); !slices.Equal(got, want) {
		t.Errorf("sent %q", got)
	}
	for name, at := range nodeAt {
		if after := m.nodeTree(t, name); after != before[name] || m.exists(at+"serving") {
			t.Errorf("%s has\n%s\nbefore create\n%s", name, after, before[name])
		}
	}
	for _, role := range []string{"", ".a", ".b"} {
		raw, err := os.ReadFile(filepath.Join(m.req.Plan.EvidenceDir, "smoke-daemon."+m.req.Volume+role+".log"))
		if err != nil || !strings.Contains(string(raw), "closed") {
			t.Errorf("log%s: %q, %v", role, raw, err)
		}
	}
}

// Whatever is odd at one node, nothing goes at any of them.
func TestFormedVolumeStays(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		before func(*testing.T, *machines)
		want   string
	}{
		"evidence at B":           {func(t *testing.T, m *machines) { m.file(t, "nodes/f2/"+volumeAt+"/evidence", "x") }, "f2 look: removable on the replica f2: removable failed: exact contents of the host directory"},
		"evidence in C's control": {func(t *testing.T, m *machines) { m.file(t, m.formedAt()+"/x", "x") }, "exact contents of the control directory"},
		"A's own files at B":      {func(t *testing.T, m *machines) { m.file(t, "nodes/f2/"+volumeAt+"/a.json", "x") }, "exact contents of the host directory"},
		"a volume directory at C": {func(t *testing.T, m *machines) { must(t, os.Mkdir(m.path(volumeAt, "volume"), 0o700)) }, "exact contents of the host directory"},
		"no journal at A": {func(t *testing.T, m *machines) {
			must(t, os.RemoveAll(m.path("nodes/f1", m.formedAt(), "normal-journal")))
		}, "own directory"},
		"another configuration at B": {func(t *testing.T, m *machines) { m.append(t, "nodes/f2/"+volumeAt+"/config.json", "\n") }, "failed: recorded configuration"},
		"another mark at A":          {func(t *testing.T, m *machines) { m.append(t, "nodes/f1/"+volumeAt+"/run.json", "\n") }, "failed: recorded mark"},
		"a removal began at B": {func(t *testing.T, m *machines) {
			must(t, os.Rename(m.path("nodes/f2", volumeAt, "run.json"), m.path("nodes/f2", volumeAt, "run.json.removing")))
		}, "failed: volume that is whole"},
		"nothing at B": {func(t *testing.T, m *machines) { m.gone(t, "nodes/f2/") }, "f2 look"},
		"a hard link in C's journal": {func(t *testing.T, m *machines) {
			must(t, os.Link(m.path(m.formedAt(), "normal-journal/born"), m.path("other")))
		}, "plain files of its own alone"},
		"a link in B's journal": {func(t *testing.T, m *machines) {
			must(t, os.Symlink("/", m.path("nodes/f2", m.formedAt(), "normal-journal/l")))
		}, "plain files of its own alone"},
		"a flag in A's journal": {func(t *testing.T, m *machines) {
			must(t, os.Chmod(m.path("nodes/f1", m.formedAt(), "normal-journal/born"), os.ModeSticky|0o600))
		}, "plain files of its own alone"},
		"the journal of A is a link": {func(t *testing.T, m *machines) { m.elsewhere(t, "nodes/f1/"+m.formedAt()+"/normal-journal") }, "directory but a link"},
		"the control of B is a link": {func(t *testing.T, m *machines) { m.elsewhere(t, "nodes/f2/"+m.formedAt()) }, "directory but a link"},
		"the control root is a link": {func(t *testing.T, m *machines) { m.elsewhere(t, "nodes/f2/formed") }, "directory but a link"},
		"a mount in B's journal": {func(t *testing.T, m *machines) {
			m.file(t, "nodes/f2/hostmounts", "x "+m.path("nodes/f2", m.formedAt(), "normal-journal")+" tmpfs rw 0 0\n")
		}, "place without mounts"},
		"B's journal is locked": {lockedJournal, "free volume"},
		"a process with A's config": {func(t *testing.T, m *machines) {
			bystander(t, exec.Command("tail", "-f", m.path("nodes/f1", volumeAt, "config.json")))
		}, "end of all processes"},
		"the daemon of B is another": {func(t *testing.T, m *machines) { m.file(t, "nodes/f2/"+m.formedAt()+".pid", strconv.Itoa(os.Getpid())) }, "f2 stop: "},
		"no log at A":                {func(t *testing.T, m *machines) { must(t, os.Remove(m.path("nodes/f1", volumeAt, "daemon.log"))) }, "log failed: log"},
	} {
		t.Run(name, func(t *testing.T) {
			m := threeNodes(t)
			m.mustCreate(t)
			m.around(t)
			tc.before(t, m)
			before := map[string]string{}
			for name := range nodeAt {
				before[name] = m.nodeTree(t, name)
			}
			r, err := m.step(t, "L10")
			if err != nil || r.Success || r.VolumeDeleted || !strings.Contains(r.Message, tc.want) {
				t.Errorf("%q, %v; want %q", r.Message, err, tc.want)
			}
			for name := range nodeAt {
				after := m.nodeTree(t, name)
				for _, line := range strings.Split(before[name], "\n") {
					if !strings.Contains(line, serveSocket) && !strings.Contains(after, line) { // the daemon's end takes its socket
						t.Errorf("%s: %q is gone", name, line)
					}
				}
			}
			if sent := m.sent(t); slices.ContainsFunc(sent, func(s string) bool { return s == "remove" || strings.HasPrefix(s, "remove-") }) {
				t.Errorf("sent %q", sent)
			}
		})
	}
}

func (m *machines) append(t *testing.T, name, text string) {
	t.Helper()
	raw, err := os.ReadFile(m.path(name))
	must(t, err)
	m.file(t, name, string(raw)+text)
}

// gone takes the volume from the node at.
func (m *machines) gone(t *testing.T, at string) {
	t.Helper()
	must(t, os.Rename(m.path(at, volumeAt), m.path(at, "moved")))
	must(t, os.Rename(m.path(at, m.formedAt()), m.path(at, "moved.control")))
}

// elsewhere puts a link in the place of a directory.
func (m *machines) elsewhere(t *testing.T, name string) {
	t.Helper()
	must(t, os.Rename(m.path(name), m.path("elsewhere")))
	must(t, os.Symlink(m.path("elsewhere"), m.path(name)))
}

func lockedJournal(t *testing.T, m *machines) {
	d, err := os.Open(m.path("nodes/f2", m.formedAt(), "normal-journal"))
	must(t, err)
	t.Cleanup(func() { _ = d.Close() })
	must(t, syscall.Flock(int(d.Fd()), syscall.LOCK_SH))
}

// Without time for a look at every node, or for the removal at all of them, none begins.
func TestFormedRemovalNeedsTime(t *testing.T) {
	m := threeNodes(t)
	m.mustCreate(t)
	m.req.Operation, m.req.Step.ID = "L10", "L10-0"
	r, err := m.adapter.handle(within(t, (3*removeSeconds-10)*time.Second), m.req)
	if err != nil || r.VolumeDeleted || !strings.Contains(r.Message, "nothing was sent: ") || slices.Contains(m.sent(t), "remove-a") || !slices.Contains(m.sent(t), "removable") {
		t.Fatalf("%q, %v, sent %q", r.Message, err, m.sent(t))
	}
	for name := range nodeAt {
		if host, control := m.hasVolume(name); !host || !control {
			t.Errorf("%s: %v, %v", name, host, control)
		}
	}
}

// A removal that is cut off at any name says so by its mark, and the same script ends it when
// it is sent once more. The two nodes after it still have everything.
func TestFormedRemovalCanBeRepeated(t *testing.T) {
	m := threeNodes(t)
	m.around(t)
	m.mustCreate(t)
	at := "nodes/f1/"
	must(t, os.Remove(m.path(at, "bin")))
	must(t, exec.Command("cp", "-a", m.path("bin"), m.path(at, "bin")).Run())
	must(t, writeProgram(m.path(at, "bin/find"), removingFind))
	m.file(t, at+"cut", "0")
	if _, err := m.step(t, "L10"); !isUncertain(err) || m.exists(at+"cut") {
		t.Fatalf("the first removal was not cut off before its first name: %v", err)
	}
	for _, name := range []string{"f0", "f2"} {
		if host, control := m.hasVolume(name); !host || !control {
			t.Errorf("%s: %v, %v", name, host, control)
		}
	}
	var line string // as it was sent
	for _, c := range m.calls(t) {
		if strings.Contains(c, `echo "$0 remove-a done"`) {
			_, line, _ = strings.Cut(c, " ")
		}
	}
	send := func() string {
		out, _ := exec.Command(m.adapter.ssh, "-o", "HostKeyAlias=f1", "x", line).CombinedOutput()
		return string(out)
	}
	copies := []string{"db", "formed"}
	for _, d := range copies {
		must(t, exec.Command("cp", "-a", m.path(at, d), m.path(at, d+".whole")).Run())
	}
	for cut := 0; ; cut++ {
		for _, d := range copies {
			must(t, os.RemoveAll(m.path(at, d)))
			must(t, exec.Command("cp", "-a", m.path(at, d+".whole"), m.path(at, d)).Run())
		}
		m.file(t, at+"cut", strconv.Itoa(cut))
		said := send()
		if m.exists(at + "cut") {
			must(t, os.Remove(m.path(at, "cut")))
			if !strings.HasSuffix(said, " remove-a done\n") || cut < 15 {
				t.Fatalf("not cut off at %d: %q", cut, said)
			}
			break
		}
		if host, _ := m.hasVolume("f1"); host && !m.exists(at+volumeAt+"/run.json.removing") {
			if left, _ := os.ReadDir(m.path(at, volumeAt)); len(left) != 0 {
				t.Errorf("cut %d: no mark beside %v", cut, left)
			}
		}
		said = send()
		if host, control := m.hasVolume("f1"); host || control || !strings.HasSuffix(said, " remove-a done\n") {
			t.Errorf("cut %d: %q", cut, said)
		}
	}
	if !m.exists(at+"formed/0123456789ab/normal-journal/node.json") || !m.exists(at+"db/run/hfs-smoke-run-f1/node.json") {
		t.Error("a neighbour is gone")
	}
}
