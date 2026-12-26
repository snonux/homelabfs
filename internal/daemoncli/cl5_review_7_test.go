package daemoncli

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/tornwitness"
)

// Seventh review of cl5 (REVIEW-cl5-7.md), with the real daemons and commands. The names with S are findings and
// red, the others are guards. A's journal ends in half of frame 6, which B had synced.

// rcl7Born is a cluster whose three roots got their birth records by a real first start, with a journal of A of five
// frames that all have. It is stopped. begin, if set, runs before the first start.
func rcl7Born(t *testing.T, begin func(s *catchUpCluster)) (*catchUpCluster, record.OriginStream) {
	t.Helper()
	s := newCatchUpCluster(t)
	for m := range s.configs {
		cl5Must(t, os.RemoveAll(cl5Root(s, m)))
	}
	if begin != nil {
		begin(s)
	}
	s.run(retentionServeOptions)
	s.stop()
	ofA := s.writeEarlier(0, uuidN(207), 5)
	s.restart(retentionServeOptions)
	s.converged(0, ofA, 5)
	s.stop()
	for m := range s.configs {
		if got := cl5Launches(t, s, m); len(got) != 3 {
			t.Fatalf("node %d: %q", m, got)
		}
	}
	return s, ofA
}

// rcl7Six gives B frame 6 whole, and A the half of it. The repair must refuse now.
func (s *catchUpCluster) rcl7Six(ofA record.OriginStream) {
	s.t.Helper()
	six := nextFrame(s.t, ofA, 6)
	s.tear(0, ofA, 6, six, 150)
	cl5Must(s.t, os.WriteFile(s.framePath(1, "replica-v3", ofA, 6), six, 0o600))
	planned, said := s.cl5Repair(0, ofA, 6, false)
	cl5Refused(s.t, planned, said, "the file of frame 6 itself")
}

// S1. B's journal dataset alone is set back to a snapshot that was made after B's last start; its control directory is
// not touched. The record names every start, so it fits. The spec says that the launches tell "the journal set back to
// a snapshot alone", and case 3 names only a snapshot of both together. A start behind it changes nothing.
func TestRcl7S1_TheJournalAloneSetBackWithinTheLastStart(t *testing.T) {
	for name, again := range map[string]bool{"asked at once": false, "started again first": true} {
		t.Run(name, func(t *testing.T) {
			s, ofA := rcl7Born(t, nil)
			root, snapshot := cl5Root(s, 1), filepath.Join(t.TempDir(), "snapshot")
			cl5Must(t, cl5CopyFiles(root, snapshot))
			s.rcl7Six(ofA)
			// The rollback. The files that stay keep their numbers, as zfs rollback leaves them: only what is new goes.
			cl5Must(t, filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
				if err != nil || d.IsDir() {
					return err
				}
				if _, err := os.Lstat(snapshot + strings.TrimPrefix(p, root)); errors.Is(err, os.ErrNotExist) {
					return os.Remove(p)
				}
				return nil
			}))
			if again {
				cl5Must(t, os.Rename(s.framePath(0, "origin-v3", ofA, 6), filepath.Join(t.TempDir(), "half")))
				s.restart(retentionServeOptions)
				s.stop()
				s.tear(0, ofA, 6, nextFrame(t, ofA, 6), 150)
			}
			if cut, said := s.rcl6Cut(ofA); cut {
				t.Errorf("B's journal alone was set back, behind frame 6; its birth record fits, and frame 6 is set aside:\n%.300s", said)
			}
		})
	}
}

// S2, to its end, as Q1 was with an own journal. B lost frame 6 of A's journal, and a byte of its copy of C's journal
// changed. B's daemon closes that copy and says so; its other copies take frames, and there is no trace. A second loss
// takes the damaged copy whole. Every disk has a full birth record.
func TestRcl7S2_AChangedByteAndASecondLoss(t *testing.T) {
	s := newCatchUpCluster(t)
	ofA, ofC := s.writeEarlier(0, uuidN(207), 5), s.writeEarlier(2, uuidN(208), 3)
	s.rcl5Copy(2, 1, ofC, 3)
	s.tear(0, ofA, 6, nextFrame(t, ofA, 6), 150)
	name := s.framePath(1, "replica-v3", ofC, 2)
	raw, err := os.ReadFile(name)
	cl5Must(t, err)
	raw[len(raw)/2] ^= 1
	cl5Must(t, os.WriteFile(name, raw, 0o600))
	s.run(retentionServeOptions)
	s.await("A's journal on B", func() bool { return s.hasFrame(1, ofA, 5) })
	s.stop()
	if noted := s.rcl6Trace(1); noted {
		return
	}
	cl5Must(t, os.RemoveAll(filepath.Dir(name)))
	if cut, said := s.rcl6Cut(ofA); cut {
		t.Errorf("B's daemon closed its copy of C's journal for damage, took frames, made no trace, and frame 6 is set aside:\n%.300s", said)
	}
}

// S3. B's journal root is a file system of its own, as in the lab. It is copied file by file (cp -a) onto a new and
// empty one, which takes its place. The new file system gives the same numbers in the same order, so born has its
// number again.
func TestRcl7S3_ACopyOnANewFileSystemHasTheSameNumber(t *testing.T) {
	mount := func(dir string) {
		if err := syscall.Mount("none", dir, "tmpfs", 0, ""); err != nil {
			t.Skipf("no mount here: %v", err)
		}
		t.Cleanup(func() { _ = syscall.Unmount(dir, syscall.MNT_DETACH) })
	}
	s, ofA := rcl7Born(t, func(s *catchUpCluster) {
		cl5Must(t, os.Mkdir(cl5Root(s, 1), 0o700))
		mount(cl5Root(s, 1))
		cl5Must(t, os.Chmod(cl5Root(s, 1), 0o700)) //nolint:gosec // a directory
	})
	root, backup := cl5Root(s, 1), t.TempDir()
	mount(backup)
	if out, err := exec.Command("cp", "-a", root+"/.", backup).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	s.rcl7Six(ofA)
	cl5Must(t, syscall.Unmount(root, syscall.MNT_DETACH), syscall.Mount(backup, root, "", syscall.MS_BIND, ""))
	t.Cleanup(func() { _ = syscall.Unmount(root, syscall.MNT_DETACH) })
	_, w := s.witness(1, ofA, 6)
	if cut, said := s.rcl6Cut(ofA); cut {
		t.Errorf("B's journal is a copy made with cp -a before frame 6 (record: %q), and frame 6 is set aside:\n%.300s", w.Disk.NotBorn(), said)
	}
}

// rcl7Cut is B after a power cut in the middle of frame 6 of its own journal, with everything else whole. Every
// earlier start of B wrote a frame, but for one more if empty. Before B starts again its journal can be repaired.
func rcl7Cut(t *testing.T, empty bool) (s *catchUpCluster, ofA, ofB record.OriginStream) {
	t.Helper()
	s = newCatchUpCluster(t)
	ofA, ofB = s.writeEarlier(0, uuidN(207), 5), s.writeEarlier(1, uuidN(208), 5)
	if empty {
		s.writeEarlier(1, uuidN(209), 0)
	}
	s.run(retentionServeOptions)
	s.converged(0, ofA, 5)
	s.converged(1, ofB, 5)
	s.append(1, 1)
	s.stop()
	s.tear(1, ofB, 6, nextFrame(t, ofB, 6), 150)
	if planned, said := s.cl5Repair(1, ofB, 6, false); !planned {
		t.Fatalf("no plan before B starts again:\n%s", said)
	}
	return s, ofA, ofB
}

// rcl7Again starts the daemons, waits until B has opened its copies, stops them, and asks for the repair of B's journal.
func (s *catchUpCluster) rcl7Again(ofB record.OriginStream) (planned bool, said string) {
	s.t.Helper()
	s.restart(retentionServeOptions)
	s.await("B's round", func() bool { _, ok := s.serves[1].catchUp.DeliveryObservation(); return ok })
	s.stop()
	return s.cl5Repair(1, ofB, 6, false)
}

// S4. B has an earlier start that wrote no frame. SharedJournals.Earlier closes such a journal again (forget), so
// Damaged finds it not open and without a cut end, and calls it damaged. It is asked only if another journal is cut,
// so one ordinary power cut and the next start give B a trace for good, and the repair that the tool is for refuses.
func TestRcl7S4_AStartThatWroteNothingIsCalledDamage(t *testing.T) {
	for name, empty := range map[string]bool{"every start wrote a frame": false, "one start wrote nothing": true} {
		t.Run(name, func(t *testing.T) {
			s, _, ofB := rcl7Cut(t, empty)
			if planned, said := s.rcl7Again(ofB); !planned || s.rcl6Trace(1) {
				t.Errorf("nothing was lost; trace %v, planned %v:\n%.420s", s.rcl6Trace(1), planned, said)
			}
		})
	}
}

// S5. The same power cut leaves half a frame at the end of B's copy of A's journal too: B was writing both. With an own
// journal that does not open, the copy is not cut to its last whole frame and does not open either (EarlierUnknown),
// and noteDamaged calls that damage.
func TestRcl7S5_OnePowerCutOfTwoJournalsIsCalledDamage(t *testing.T) {
	s, ofA, ofB := rcl7Cut(t, false)
	cl5Must(t, os.WriteFile(s.framePath(1, "replica-v3", ofA, 6), nextFrame(t, ofA, 6)[:150], 0o600))
	if planned, said := s.rcl7Again(ofB); !planned || s.rcl6Trace(1) {
		t.Errorf("nothing was lost; trace %v, planned %v:\n%.420s", s.rcl6Trace(1), planned, said)
	}
}

// Guard: a first start that died before the birth record, or within, never leads to a disk that counts, whatever the
// later starts do.
func TestRcl7AFirstStartThatDied(t *testing.T) {
	for name, left := range map[string]func(t *testing.T, root string){
		"before the record":     func(t *testing.T, root string) { cl5Must(t, os.RemoveAll(filepath.Join(root, tornwitness.BirthTree))) },
		"with the directory":    func(t *testing.T, root string) { rcl7Only(t, root) },
		"with the other name":   func(t *testing.T, root string) { rcl7Only(t, root, tornwitness.BirthFile+".tmp") },
		"without its launch":    func(t *testing.T, root string) { rcl7Only(t, root, tornwitness.BirthFile) },
		"the root is not there": func(t *testing.T, root string) { cl5Must(t, os.RemoveAll(root)) },
	} {
		t.Run(name, func(t *testing.T) {
			s := newCatchUpCluster(t)
			for m := range s.configs {
				cl5Must(t, os.RemoveAll(cl5Root(s, m)))
			}
			s.run(retentionServeOptions)
			s.stop()
			trees, err := os.ReadDir(cl5Root(s, 1))
			cl5Must(t, err)
			for _, d := range trees { // no frame yet
				if d.Name() != tornwitness.BirthTree {
					cl5Must(t, os.RemoveAll(filepath.Join(cl5Root(s, 1), d.Name())))
				}
			}
			born := filepath.Join(cl5Root(s, 1), tornwitness.BirthTree, tornwitness.BirthFile)
			if name == "with the other name" {
				cl5Must(t, os.Rename(born, born+".tmp"))
			}
			left(t, cl5Root(s, 1))
			ofA := s.writeEarlier(0, uuidN(207), 5)
			for range 2 {
				s.restart(retentionServeOptions)
				s.converged(0, ofA, 5)
				s.stop()
			}
			s.tear(0, ofA, 6, nextFrame(t, ofA, 6), 150)
			if cut, said := s.rcl6Cut(ofA); cut {
				t.Errorf("it counts: %s", said)
			}
		})
	}
}

// rcl7Only leaves the names given in the birth record of root and nothing else.
func rcl7Only(t *testing.T, root string, names ...string) {
	t.Helper()
	dir := filepath.Join(root, tornwitness.BirthTree)
	entries, err := os.ReadDir(dir)
	cl5Must(t, err)
	for _, e := range entries {
		if !strings.Contains(" "+strings.Join(names, " ")+" ", " "+e.Name()+" ") {
			cl5Must(t, os.Remove(filepath.Join(dir, e.Name())))
		}
	}
}
