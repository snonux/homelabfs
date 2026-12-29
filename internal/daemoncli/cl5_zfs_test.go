package daemoncli

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// The birth record and the note of the ends on real ZFS, where B's journal is a dataset of its own as in the lab
// (task cl5; S1 and S3 of REVIEW-cl5-7.md, V1 and V3 of REVIEW-cl5-8.md). It runs only with HFS_CL5_ZFS, the name of
// a dataset below which it may make and mount others:
//
//	zfs create hfsdata0/cl5
//	HFS_CL5_ZFS=hfsdata0/cl5 ./daemoncli.test -test.run '^TestCl5OnRealZFS$' -test.v
//
// A's journal ends in half of frame 6, which B had synced (the test puts the frame there, and a kill is a stop whose
// note is taken away). Then something happens to B's dataset. Where a sign is left the
// repair must refuse. Where none is left, the plan is made, and that is the loss that case 3 of the list names
// (docs/spec/Checkpoints-W3-noted-disks.md): such a row is no wish, it says that the list must keep it.
func TestCl5OnRealZFS(t *testing.T) {
	parent := os.Getenv("HFS_CL5_ZFS")
	if parent == "" {
		t.Skip("HFS_CL5_ZFS names no dataset")
	}
	for _, c := range []struct {
		name   string
		killed bool // B's last end was a kill: no note of the ends
		do     func(d cl5Dataset)
		says   string // of the refusal; "" if nothing tells it
	}{
		{"rolled back, after a clean stop", false, cl5Dataset.rollback, "the note"},
		{"rolled back, after a kill", true, cl5Dataset.rollback, ""},
		{"rolled back to before the last start", true, cl5Dataset.rollbackFar, "is not in the record"},
		{"a clone, after a clean stop", false, cl5Dataset.clone, "the note"},
		{"a clone, after a kill", true, cl5Dataset.clone, ""},
		{"sent and received, after a clean stop", false, cl5Dataset.send, "the note"},
		{"sent and received, after a kill", true, cl5Dataset.send, ""},
		{"copied with cp -a", true, func(d cl5Dataset) { d.copied("cp -a \"$1\"/. \"$2\"") }, "this is a copy of a journal"},
		{"copied with tar", true, func(d cl5Dataset) { d.copied("tar -C \"$1\" -cf - . | tar -C \"$2\" -xpf -") }, "this is a copy of a journal"},
		// born is the first file of a new dataset again and gets its old number: only its change time tells it (S3).
		{"copied, the birth record first", true, func(d cl5Dataset) { d.copied(cl5BornFirst) }, "the file was made or changed since"},
		{"not mounted", true, func(d cl5Dataset) { zfs(d.t, "unmount", d.name) }, "has no birth record"},
	} {
		t.Run(c.name, func(t *testing.T) {
			d, s, ofA := cl5OnDataset(t, parent)
			s.rcl7Six(ofA)
			if c.killed {
				s.killed(1)
			} else {
				cl5Must(t, noteEnds(s.configs[1].ControlDir)) // the daemon that took frame 6 was stopped
			}
			c.do(d)
			cut, said := s.rcl6Cut(ofA)
			t.Logf("set aside %v: %.700s", cut, said)
			switch {
			case c.says == "" && !cut:
				t.Error("this is refused now: ask again for the refusal and take it out of case 3 of the list")
			case c.says == "":
				// The loss that the list names.
			case cut:
				t.Error("frame 6 was synced on B, and it is set aside")
			case c.says == "the note" && !s.rcl6Trace(1):
				t.Error("B's disk is shorter than its note and has no trace")
			case c.says != "the note" && !strings.Contains(said, c.says):
				t.Errorf("the refusal does not say %q", c.says)
			}
		})
	}
	// Guard: a dataset that nothing happened to counts, also when it was mounted anew and has snapshots.
	t.Run("nothing happened", func(t *testing.T) {
		d, s, ofA := cl5OnDataset(t, parent)
		s.tear(0, ofA, 6, nextFrame(t, ofA, 6), 150)
		zfs(t, "unmount", d.name)
		zfs(t, "mount", d.name)
		if cut, said := s.rcl6Cut(ofA); !cut {
			t.Errorf("a healthy disk is refused:\n%.700s", said)
		}
	})
}

// cl5BornFirst copies so that born gets its old number. ZFS gives each CPU a range of numbers of its own, so all of
// it is done on one.
const cl5BornFirst = `one=$(command -v cpuset >/dev/null && echo cpuset -l 0 || echo taskset -c 0)
	$one mkdir -m 700 "$2"/birth-v1
	$one cp -p "$1"/birth-v1/born "$2"/birth-v1/
	cp -p "$1"/birth-v1/since-* "$1"/birth-v1/launch-* "$2"/birth-v1/
	cp -a "$1"/*-v3 "$2"/`

// cl5Dataset is B's journal root.
type cl5Dataset struct {
	t          *testing.T
	name, root string
}

// cl5OnDataset is rcl7Born with B's journal on a dataset, with a snapshot from before the last start and one from after it.
func cl5OnDataset(t *testing.T, parent string) (d cl5Dataset, s *catchUpCluster, ofA record.OriginStream) {
	t.Helper()
	d = cl5Dataset{t: t, name: parent + "/" + filepath.Base(t.TempDir()) + strings.ReplaceAll(filepath.Base(t.Name()), ",", "")}
	s, ofA = rcl7Born(t, func(s *catchUpCluster) {
		d.root = cl5Root(s, 1)
		zfs(t, "create", "-o", "mountpoint="+d.root, d.name)
		t.Cleanup(func() { // without the test's context, which has ended
			if out, err := exec.Command("zfs", "destroy", "-R", d.name).CombinedOutput(); err != nil { //nolint:gosec // a dataset of the test
				t.Errorf("%v: %s", err, out)
			}
		})
		cl5Must(t, os.Chmod(d.root, 0o700)) //nolint:gosec // a directory
	})
	zfs(t, "snapshot", d.name+"@far")
	s.restart(retentionServeOptions)
	s.converged(0, ofA, 5)
	s.stop()
	zfs(t, "snapshot", d.name+"@near")
	return d, s, ofA
}

func (d cl5Dataset) rollback()    { zfs(d.t, "rollback", d.name+"@near") }
func (d cl5Dataset) rollbackFar() { zfs(d.t, "rollback", "-r", d.name+"@far") }

// inPlace mounts the dataset name where d was.
func (d cl5Dataset) inPlace(name string) {
	d.t.Helper()
	zfs(d.t, "set", "mountpoint=none", d.name)
	zfs(d.t, "set", "mountpoint="+d.root, name)
}

func (d cl5Dataset) clone() {
	d.t.Helper()
	name := d.name + "/clone"
	zfs(d.t, "clone", "-o", "mountpoint=none", d.name+"@near", name)
	d.inPlace(name)
}

func (d cl5Dataset) send() {
	d.t.Helper()
	name := d.name + "/received"
	d.shell("zfs send \"$1\" | zfs receive -u -o mountpoint=none \"$2\"", d.name+"@near", name)
	d.inPlace(name)
}

// copied puts a new dataset in the place, with the files that B had before it took frame 6.
func (d cl5Dataset) copied(command string) {
	d.t.Helper()
	name, dir := d.name+"/copied", d.t.TempDir()
	zfs(d.t, "create", "-o", "mountpoint="+dir, name)
	d.rollback()
	d.shell(command, d.root, dir)
	d.inPlace(name)
}

func (d cl5Dataset) shell(command string, args ...string) {
	d.t.Helper()
	if out, err := exec.CommandContext(d.t.Context(), "sh", append([]string{"-ec", command, "sh"}, args...)...).CombinedOutput(); err != nil { //nolint:gosec // the test's own commands
		d.t.Fatalf("%s: %v: %s", command, err, out)
	}
}
