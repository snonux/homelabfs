package daemoncli

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Eighth review of cl5 (REVIEW-cl5-8.md), question 3: is it true that nothing tells a journal that was set back to a
// snapshot made since the last start?

// rcl8Back removes what root has and the snapshot does not, as zfs rollback does; what stays keeps its number and time.
func rcl8Back(t *testing.T, root, snapshot string) {
	t.Helper()
	cl5Must(t, filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		if _, err := os.Lstat(snapshot + strings.TrimPrefix(p, root)); errors.Is(err, fs.ErrNotExist) {
			return os.Remove(p)
		}
		return nil
	}))
}

// Guard, and the answer: another node tells it as soon as it has one frame that B wrote behind the snapshot. That is a
// frame of any kind, so also the receiver checkpoint in which B confirms what it took. The plan compares the end of each
// journal on its own node with the copies of it (shorter). B is started again behind the rollback, or not.
//
// Since the note of the ends (task cl5-traces, S1 cured for a clean stop) B's own disk tells it too, as B is stopped
// here. So the guard runs both ways: with the note B's disk has the trace, and without it (B was killed) the disk
// tells nothing and the other node does, as the reviewer wrote it.
func TestRcl8S1_AnotherNodeHasWhatBWroteSince(t *testing.T) {
	for _, killed := range []bool{true, false} {
		for name, again := range map[string]bool{"asked at once": false, "started again first": true} {
			t.Run(fmt.Sprintf("%s, killed %v", name, killed), func(t *testing.T) { rcl8S1(t, again, killed) })
		}
	}
}

func rcl8S1(t *testing.T, again, killed bool) {
	{
		{
			s, ofA := rcl7Born(t, nil)
			root, snapshot := cl5Root(s, 1), filepath.Join(t.TempDir(), "snapshot")
			s.restart(retentionServeOptions)
			s.await("B's round", func() bool { _, ok := s.serves[1].catchUp.DeliveryObservation(); return ok })
			own := s.own(1)
			s.append(1, 1)
			s.await("B's frame on C", func() bool { return s.hasFrame(2, own, 1) })
			cl5Must(t, cl5CopyFiles(root, snapshot)) // B runs, and has started for the last time
			last := s.lastFrame(1, own)
			s.append(1, 1)
			s.await("B's next frame on C", func() bool { return s.hasFrame(2, own, last+1) })
			s.stop()
			if killed {
				s.killed(1)
			}
			s.rcl7Six(ofA)
			rcl8Back(t, root, snapshot)
			if again {
				cl5Must(t, os.Rename(s.framePath(0, "origin-v3", ofA, 6), filepath.Join(t.TempDir(), "half")))
				s.restart(retentionServeOptions)
				s.stop()
				s.tear(0, ofA, 6, nextFrame(t, ofA, 6), 150)
			}
			if _, w := s.witness(1, ofA, 6); w.Disk.NotBorn() != "" || (w.Disk.Unproved() != "") == killed {
				t.Fatalf("B was killed: %v, and B's own disk says: %q %q", killed, w.Disk.NotBorn(), w.Disk.Unproved())
			}
			planned, said := s.cl5Repair(0, ofA, 6, false)
			cl5Refused(t, planned, said, own.Journal.String())
			t.Logf("%.600s", said)
		}
	}
}
