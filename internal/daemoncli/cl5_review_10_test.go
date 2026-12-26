package daemoncli

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/normalnode"
)

// Tenth review of cl5 (REVIEW-cl5-10.md): the list of losses, word for word. Y1 and Y2 are findings and red: the plan is
// made, a confirmed frame would go, and the case that did it is not in the list.

// rcl10SetBack puts frame 6 on B, ends B's daemon by end, sets B's journal alone back and asks for A's plan.
func rcl10SetBack(t *testing.T, end func(s *catchUpCluster)) (cut bool, said string) {
	t.Helper()
	s, ofA := rcl7Born(t, nil)
	root, snapshot := cl5Root(s, 1), filepath.Join(t.TempDir(), "snapshot")
	cl5Must(t, cl5CopyFiles(root, snapshot))
	s.rcl7Six(ofA)
	end(s)
	rcl8Back(t, root, snapshot)
	return s.rcl6Cut(ofA)
}

func rcl10Flat(text string) string { return strings.Join(strings.Fields(text), " ") }

// Y1. The daemon ends by itself: a takeover step hangs at the disk, and it ends without closing anything. Nobody killed it,
// the power was there, and no stop tried to write a note. The list names a kill, a power loss and a note that could not
// be written, so its reader takes this node for one that would notice.
func TestRcl10Y1_AStopThatEndsWithAnError(t *testing.T) {
	hangs := errors.New("a step is at a disk that does not return")
	s := newServeCluster(t)
	withRetention(&s.configs[0])
	writeAllOrigin(t, configName(s.configs[0]), s.configs[0])
	opts := retentionServeOptions
	opts.endSteps = func(*normalnode.Node) error { return hangs }
	s.startOne(0, opts)
	s.cancels[0]()
	if err := <-s.done[0]; !errors.Is(err, hangs) {
		t.Fatalf("it ended with %v", err)
	}
	s.done[0] = nil
	defer func() { _ = s.serves[0].closeJournal(s.serves[0].node.Close()) }()
	if _, err := os.Stat(filepath.Join(s.configs[0].ControlDir, endsFile)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a note: %v", err)
	}
	if strings.Contains(s.logs[0].String(), "were not noted") {
		t.Fatal("the log says so now: change this test")
	}
	cut, said := rcl10SetBack(t, func(s *catchUpCluster) { s.killed(1) }) // without a note, as that end leaves it
	if cut && !strings.Contains(rcl10Flat(said), "ended with an error") {
		t.Error("the plan is made, and the list does not name a daemon that ended with an error")
	}
}

// Y2. A person removes the note, which lies in the control directory, and the journal is set back. Case 6 names files in
// the journal only, and case 3 says that after a clean stop the node notices.
func TestRcl10Y2_TheNoteRemovedByHand(t *testing.T) {
	cut, said := rcl10SetBack(t, func(s *catchUpCluster) {
		cl5Must(s.t, noteEnds(s.configs[1].ControlDir)) // a clean stop
		cl5Must(s.t, os.Remove(filepath.Join(s.configs[1].ControlDir, endsFile)))
	})
	if cut && !strings.Contains(rcl10Flat(said), "in the journal or in the control directory by hand") {
		t.Error("the plan is made, and the list names changes by hand in the journal only")
	}
}

// Y3. Above the list the same text still says when a write from memory can be this frame: if all nodes failed at the same
// moment. Case 5 says that a normal stop of one node is enough.
func TestRcl10Y3_TheChecksSayLessThanCaseFive(t *testing.T) {
	if strings.Contains(rcl10Flat(journalStake), "if all nodes failed at the same moment, a write that was acknowledged from memory alone can be this frame") {
		t.Error("the plan tells its reader to look at the clients only if all nodes failed at once, and case 5 below says otherwise")
	}
}
