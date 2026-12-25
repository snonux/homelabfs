package daemoncli

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Finding N1 of the fourth review (REVIEW-cl5.md, part 4), with the real tools: what it costs. B noted a loss, whole:
// journal 202 of B is listed. B's next journal has no note, and A's frame 2 names it. B's disk then loses the note of
// 202 and its copy of A's journal, whose frame 6 B had synced. The noting that finishes the notes, which a start runs
// first, is cut off. In the places where it has written the note of 202 again and not yet the one of
// the other, B's word was taken, and frame 6 was set aside. Cured: the noting writes the note of the other journal first.
func TestRcl5dN1_ASecuredFrameIsSetAside(t *testing.T) {
	s := newCatchUpCluster(t)
	listed := s.writeEarlier(1, uuidN(202), 5)
	s.run(retentionServeOptions)
	s.converged(1, listed, 5)
	s.stop()
	s.rcl5Note(1, listed, -1)
	later := s.rcl5Naming(1, uuidN(203))
	s.rcl5Copy(1, 0, later, 1) // what A's frames say of it is so
	ofA := s.rcl5Naming(0, uuidN(207), later, later, later, later)
	s.tear(0, ofA, 6, nextFrame(t, ofA, 6), 150)
	if err := os.RemoveAll(filepath.Dir(s.framePath(1, "replica-lost-v3", listed, 1))); err != nil {
		t.Fatal(err)
	}
	if planned, said := s.cl5Repair(0, ofA, 6, false); planned {
		t.Fatalf("before the noting is finished:\n%s", said)
	}
	root, kept := filepath.Join(s.configs[1].ControlDir, "normal-journal"), t.TempDir()
	if err := cl5CopyTree(root, kept); err != nil {
		t.Fatal(err)
	}
	wrong, first := []int(nil), ""
	left := 0
	for ; ; left++ {
		if err := errors.Join(os.RemoveAll(root), cl5CopyTree(kept, root)); err != nil {
			t.Fatal(err)
		}
		whole := s.rcl5Note(1, later, left)
		s.rcl5Copy(0, 1, ofA, 5) // the next start, which sees nothing to finish: A's journal comes again
		if planned, said := s.cl5Repair(0, ofA, 6, false); planned {
			if wrong = append(wrong, left); first == "" {
				first = said
			}
		} else if whole {
			cl5Refused(t, planned, said, "noted a loss")
		}
		if whole {
			break
		}
	}
	if len(wrong) == 0 {
		return
	}
	if err := errors.Join(os.RemoveAll(root), cl5CopyTree(kept, root)); err != nil {
		t.Fatal(err)
	}
	s.rcl5Note(1, later, wrong[0])
	s.rcl5Copy(0, 1, ofA, 5)
	s.cl5Repair(0, ofA, 6, true)
	_, err := os.Stat(s.framePath(0, "origin-v3", ofA, 6))
	t.Errorf("%d of %d places of the cut give a wrong proof: %v. Confirmed at the first, A's end of frame 6 is gone from its journal: %v. The plan:\n%s", len(wrong), left, wrong, errors.Is(err, os.ErrNotExist), strings.TrimSpace(first))
}
