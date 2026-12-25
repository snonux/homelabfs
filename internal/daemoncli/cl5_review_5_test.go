package daemoncli

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// Finding P1 of the fifth review (REVIEW-cl5.md, part 5) with the real tools. B noted a loss, whole. B's disk then loses
// all the notes and its copy of A's journal, whose frame 6 B had synced; the list of the noted journals is still there. B's
// witness says nothing of a loss, and frame 6 is set aside.
func TestRcl5eP1_ASecuredFrameIsSetAside(t *testing.T) {
	s, ofB, ofA := rcl5OldName(t)
	s.rcl5Note(1, ofB, -1)
	s.rcl5Copy(0, 1, ofA, 5) // made again after the loss; without this the witness has no copy
	planned, said := s.cl5Repair(0, ofA, 6, false)
	cl5Refused(t, planned, said, "noted a loss")
	lost := filepath.Join(s.configs[1].ControlDir, "normal-journal", "replica-lost-v3")
	entries, err := os.ReadDir(lost)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.IsDir() {
			if err := os.RemoveAll(filepath.Join(lost, e.Name())); err != nil {
				t.Fatal(err)
			}
		}
	}
	if _, err := os.Stat(lost); err != nil { // the list went out on 2026-12-25; what stays is the directory, the trace
		t.Fatal(err)
	}
	if planned, said = s.cl5Repair(0, ofA, 6, true); !planned {
		return
	}
	_, err = os.Stat(s.framePath(0, "origin-v3", ofA, 6))
	t.Errorf("B's list says that its notes are gone, and the plan is made and confirmed; A's end of frame 6 is gone from its journal: %v\n%.900s", errors.Is(err, os.ErrNotExist), said)
}
