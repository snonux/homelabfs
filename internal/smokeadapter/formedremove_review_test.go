package smokeadapter

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/labrunner"
)

// The independent review of the removal of a volume on three nodes. R1 to R4 were its findings.

// ownPrograms gives the node at its own programs, so that one of them can be another there.
func (m *machines) ownPrograms(t *testing.T, at string) {
	t.Helper()
	must(t, os.Remove(m.path(at, "bin")))
	must(t, exec.Command("cp", "-a", m.path("bin"), m.path(at, "bin")).Run())
}

// afterA does something when A's volume is gone and before B's removal is sent.
func (m *machines) afterA(t *testing.T, do string) {
	t.Helper()
	m.ownPrograms(t, "nodes/f1")
	must(t, writeProgram(m.path("nodes/f1/bin/rmdir"), "#!/bin/sh\nPATH=/usr/bin:/bin rmdir \"$@\"; s=$?\n"+do+"\nexit $s\n"))
}

func (m *machines) trees(t *testing.T) map[string]string {
	t.Helper()
	all := map[string]string{}
	for name := range nodeAt {
		all[name] = m.nodeTree(t, name)
	}
	return all
}

// R1: A is gone and B is suddenly in doubt. B and C stay. The preservation that follows must
// say that a removal was sent, as for one node ("A volume whose removal began" is refused), and
// send nothing more.
func TestReviewPreservationAfterPartOfTheRemoval(t *testing.T) {
	m := threeNodes(t)
	m.around(t)
	m.mustCreate(t)
	m.afterA(t, "echo x >'"+m.path("nodes/f2", volumeAt, "evidence")+"'")
	r, err := m.step(t, "L10")
	if err != nil || r.Success || r.VolumeDeleted || !strings.Contains(r.Message, "f2: remove-b on the replica f2") {
		t.Fatalf("%+v, %v", r, err)
	}
	for name, want := range map[string]bool{"f0": true, "f1": false, "f2": true} {
		if host, control := m.hasVolume(name); host != want || control != want {
			t.Errorf("%s: %v, %v", name, host, control)
		}
	}
	before, sent := m.trees(t), len(m.sent(t))
	m.req.PreserveFailedData = true
	r, err = m.step(t, "L10")
	if err != nil || r.Success || r.PreservedFailedData {
		t.Errorf("%+v, %v", r, err)
	}
	if after := m.trees(t); after["f0"] != before["f0"] || after["f2"] != before["f2"] {
		t.Errorf("the preservation changed %v to %v", before, after)
	}
	if got := m.since(t, sent); !strings.Contains(r.Message, "a removal of this volume was sent already") || len(got) != 0 {
		t.Errorf("sent %q, and says %q", got, r.Message)
	}
}

// R2: the ends of the logs are in the evidence of one check twice for each node. The receipt
// must not turn a removal that is complete into a failure.
func TestReviewEvidenceOfARemovalFits(t *testing.T) {
	m := threeNodes(t)
	m.mustCreate(t)
	line := `{"level":"WARN","msg":"dial","peer":"b","error":"read \"x\"->\"y\": <nil>","try":"1"}` + "\n"
	for _, at := range nodeAt {
		m.append(t, at+volumeAt+"/daemon.log", strings.Repeat(line, 40))
	}
	r, err := m.step(t, "L10")
	if err != nil || !r.Success || r.Evidence["volume-deleted"] == nil {
		t.Errorf("deleted %v, success %v: %q, %v", r.VolumeDeleted, r.Success, r.Message, err)
	}
}

// R3: B's daemon crashes when it is told to stop. It ends, and daemon(8) takes its PID file, but
// that is no normal end: it left no note of the ends of its journals. The data that would show
// why must stay.
func TestReviewACrashAtTheStopKeepsAll(t *testing.T) {
	m := threeNodes(t)
	m.mustCreate(t)
	m.file(t, "nodes/f2/is-a", "") // this fake daemon then leaves no journal-ends-v1
	m.append(t, "nodes/f2/"+volumeAt+"/daemon.log", "panic: runtime error: index out of range\n")
	r, err := m.step(t, "L10")
	if err != nil || r.VolumeDeleted {
		t.Errorf("deleted %v: %q, %v", r.VolumeDeleted, r.Message, err)
	}
}

// R4: a node that has the newest slot of L09 with another tree is no replica that caught up,
// and no later step looks at the content again before L10 removes all.
func TestReviewAnotherTreeInL09(t *testing.T) {
	m := formedWriting(t, "")
	m.req.Plan.Steps = labrunner.SmokeSteps(m.req.Plan, 60)
	for _, operation := range treeSteps {
		if r, err := m.step(t, operation); err != nil || !r.Success {
			t.Fatalf("%s: %q, %v", operation, r.Message, err)
		}
	}
	m.nodesHave(t, `[ $1 = f2 ] && digest=`+strings.Repeat("d", 64))
	r, err := m.step(t, "L09")
	if err != nil || slices.Contains(r.Checks, "bounded-lag") {
		t.Errorf("%q, %q, %v, %s", r.Checks, r.Message, err, r.Evidence["bounded-lag"])
	}
}

// R5: a second removal that starts at any change of the first, and one that is killed there.
// The neighbours stay, and in the end nothing of the volume is left.
func TestReviewSecondFormedRemoval(t *testing.T) {
	n := threeNodes(t)
	n.around(t)
	clean := n.nodeTree(t, "f0")
	n.mustCreate(t)
	v := n.req.Plan.Live.Volumes[0]
	record0, err := readMade(n.req)
	must(t, err)
	n.adapter.health = nil // keeps it
	if r, err := n.step(t, "L10"); err != nil || r.Success {
		t.Fatalf("%+v, %v", r, err)
	}
	n.req.PreserveFailedData = true
	if r, err := n.step(t, "L10"); err != nil || !r.PreservedFailedData {
		t.Fatalf("%+v, %v", r, err)
	}
	raw, err := os.ReadFile(n.path(volumeAt, "daemon.log"))
	must(t, err)
	c, err := script{name: "remove", body: ofThreeNodes("c").removeBody("remove"), args: []string{"run", v.ID, record0.MarkSHA256, record0.ConfigSHA256, filepath.Base(n.formedAt()), record0.VolumeID, sum(raw)}}.command()
	must(t, err)
	for _, name := range []string{"mv", "rmdir", "find"} {
		must(t, writeProgram(n.path("bin", name), countingStep))
	}
	for _, d := range []string{"db", "formed"} {
		must(t, exec.Command("cp", "-a", n.path(d), n.path(d+".whole")).Run())
	}
	send := func() string {
		out, _ := exec.Command(n.adapter.ssh, "HostKeyAlias=f0", "timeout -k 5 20 "+c.line).CombinedOutput()
		return string(out)
	}
	second := "'" + n.adapter.ssh + "' HostKeyAlias=f0 \"$(cat '" + n.path("line2") + "')\" >'" + n.path("second") + "' 2>&1"
	n.file(t, "line2", "timeout -k 5 20 "+c.line)
	for what, do := range map[string]string{"second": second, "killed": killScript} {
		unlocked := 0
		for turn := 0; ; turn++ {
			for _, d := range []string{"db", "formed"} {
				must(t, os.RemoveAll(n.path(d)))
				must(t, exec.Command("cp", "-a", n.path(d+".whole"), n.path(d)).Run())
			}
			n.file(t, "do", do)
			n.file(t, "at", strconv.Itoa(turn))
			first := send()
			if n.exists("at") {
				must(t, os.Remove(n.path("at")))
				if turn < 20 {
					t.Errorf("%s: only %d turns: %q", what, turn, first)
				}
				break
			}
			if what == "second" {
				if said, _ := os.ReadFile(n.path("second")); !strings.Contains(string(said), "its lock is taken") {
					unlocked++
				}
			}
			if said := send(); !strings.HasSuffix(said, " remove done\n") {
				t.Errorf("%s at %d: %q, then %q", what, turn, first, said)
			}
			if host, control := n.hasVolume("f0"); host || control {
				t.Errorf("%s at %d: left: %v, %v", what, turn, host, control)
			}
			if got := n.nodeTree(t, "f0"); got != clean {
				t.Errorf("%s at %d:\n%s\nwant\n%s", what, turn, got, clean)
			}
		}
		t.Logf("%s: %d times without the lock of the first", what, unlocked)
	}
}

// R6: B's removal is cut off. No later L10, clean or not, sends anything, and both say why.
func TestReviewNothingIsSentAfterACut(t *testing.T) {
	m := threeNodes(t)
	m.mustCreate(t)
	m.ownPrograms(t, "nodes/f2")
	must(t, writeProgram(m.path("nodes/f2/bin/find"), removingFind))
	m.file(t, "nodes/f2/cut", "3")
	if _, err := m.step(t, "L10"); !isUncertain(err) {
		t.Fatal(err)
	}
	if a, _ := m.hasVolume("f1"); a || !m.exists("nodes/f2/"+volumeAt+"/run.json.removing") || !m.exists(volumeAt+"/run.json") {
		t.Error("A must be gone, B marked and C whole")
	}
	before, sent := m.trees(t), len(m.calls(t))
	for _, preserve := range []bool{false, true} {
		m.req.PreserveFailedData = preserve
		r, err := m.step(t, "L10")
		if !isUncertain(err) || !strings.Contains(err.Error(), "remove-b") {
			t.Errorf("preserve %v: %+v, %v", preserve, r, err)
		}
	}
	if after := m.trees(t); len(m.calls(t)) != sent || after["f0"] != before["f0"] || after["f2"] != before["f2"] {
		t.Errorf("sent %q", m.calls(t)[sent:])
	}
}
