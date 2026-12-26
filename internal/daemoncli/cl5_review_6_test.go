package daemoncli

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// Sixth review of cl5 (REVIEW-cl5-6.md), with the real daemons and commands. In each history B
// had synced frame 6 of A's journal and lost it; A's disk has half of it. The names with Q are
// findings and red, the others are guards.

func (s *catchUpCluster) rcl6Trace(m int) bool {
	_, err := os.Stat(filepath.Join(s.configs[m].ControlDir, "normal-journal", "replica-lost-v3"))
	return err == nil
}

// rcl6Cut runs the repair to its end and reports whether the half of frame 6 went.
func (s *catchUpCluster) rcl6Cut(ofA record.OriginStream) (cut bool, said string) {
	s.t.Helper()
	planned, said := s.cl5Repair(0, ofA, 6, true)
	_, err := os.Stat(s.framePath(0, "origin-v3", ofA, 6))
	if planned != errors.Is(err, os.ErrNotExist) {
		s.t.Fatalf("planned %v, the half frame: %v", planned, err)
	}
	return planned, said
}

// Q1. A doubt that B's daemon sees and says, and of which it makes no trace. An earlier journal
// of B is damaged within (a frame is gone), so B does not know what it confirmed there
// (normalnode's errOwnUnknown), and the copies take frames all the same. While that journal
// lies there the scan cannot read the disk. A second loss takes the journal whole; no other
// node had it, since C was away. Then B's disk looks as if nothing ever was.
func TestRcl6Q1_ADoubtAboutAnOwnJournal(t *testing.T) {
	s := newCatchUpCluster(t)
	ofA := s.writeEarlier(0, uuidN(207), 5)
	own := s.writeEarlier(1, uuidN(203), 5)
	s.tear(0, ofA, 6, nextFrame(t, ofA, 6), 150)
	// The first loss: B's copy of A's journal with frame 6 (it is not there), and frame 3 of B's own journal.
	if err := os.Remove(s.framePath(1, "origin-v3", own, 3)); err != nil {
		t.Fatal(err)
	}
	s.run(retentionServeOptions)
	s.await("A's journal on B", func() bool { return s.hasFrame(1, ofA, 5) })
	s.stop()
	if !strings.Contains(s.logs[1].String(), "earlier journal "+own.Journal.String()) {
		t.Fatal("B's daemon did not see the damage")
	}
	noted := s.rcl6Trace(1)
	// The second loss.
	if err := os.RemoveAll(filepath.Dir(s.framePath(1, "origin-v3", own, 1))); err != nil {
		t.Fatal(err)
	}
	// Cured on cl5-traces (SharedJournals.Damaged: a doubt before a copy takes a frame). The reviewer's form
	// again, and the trace is asked for itself.
	if !noted {
		t.Error("B's daemon saw the damage of its own journal and made no trace")
	}
	if cut, said := s.rcl6Cut(ofA); cut {
		t.Errorf("B's daemon said that it does not know what it confirmed, its copies took frames, trace: %v; frame 6 is set aside:\n%.300s", noted, said)
	}
}

// Guard for Q3: the dataset of B's normal-journal is not mounted when the operator asks, and its empty
// mount point is there. As long as another node has a journal of B, that is seen.
func TestRcl6AnEmptyJournalDirectoryIsContradicted(t *testing.T) {
	s := newCatchUpCluster(t)
	ofA := s.writeEarlier(0, uuidN(207), 5)
	s.run(retentionServeOptions)
	s.converged(0, ofA, 5)
	s.stop()
	six := nextFrame(t, ofA, 6)
	s.tear(0, ofA, 6, six, 150)
	if err := os.WriteFile(s.framePath(1, "replica-v3", ofA, 6), six, 0o600); err != nil {
		t.Fatal(err)
	}
	planned, said := s.cl5Repair(0, ofA, 6, false)
	cl5Refused(t, planned, said, "the file of frame 6 itself")
	root := filepath.Join(s.configs[1].ControlDir, "normal-journal")
	if err := errors.Join(os.Rename(root, filepath.Join(t.TempDir(), "dataset")), os.Mkdir(root, 0o700)); err != nil {
		t.Fatal(err)
	}
	_, w := s.witness(1, ofA, 6)
	t.Logf("B's witness of an empty directory: starts %s, %d files, own journals %v", w.Starts, w.Disk.Files, w.Disk.Journals)
	if cut, said := s.rcl6Cut(ofA); cut {
		t.Errorf("B has frame 6 on its disk, which is not mounted; it is set aside:\n%.300s", said)
	} else {
		t.Logf("refused, by: %s", said)
	}
}

// Q3. The same where no other disk has a journal of B: nothing contradicts. Nothing was lost at all. B has starts, an
// installed authority and no journal of its own, says that it has nothing, and that counts.
func TestRcl6Q3_AnEmptyJournalDirectory(t *testing.T) {
	s := newCatchUpCluster(t)
	s.run(retentionServeOptions)
	s.stop()
	ofA := s.writeEarlier(0, uuidN(207), 5)
	six := nextFrame(t, ofA, 6)
	s.tear(0, ofA, 6, six, 150)
	s.rcl5Copy(0, 1, ofA, 5)
	if err := os.WriteFile(s.framePath(1, "replica-v3", ofA, 6), six, 0o600); err != nil {
		t.Fatal(err)
	}
	// What A and C have of B's journals: nothing, as when B's bulk connections were not up yet.
	for _, m := range []int{0, 2} {
		copies := filepath.Dir(filepath.Dir(s.framePath(m, "replica-v3", s.stream(1, uuidN(1)), 1)))
		if err := os.RemoveAll(copies); err != nil {
			t.Fatal(err)
		}
	}
	root := filepath.Join(s.configs[1].ControlDir, "normal-journal")
	if err := errors.Join(os.Rename(root, filepath.Join(t.TempDir(), "dataset")), os.Mkdir(root, 0o700)); err != nil {
		t.Fatal(err)
	}
	_, w := s.witness(1, ofA, 6)
	// Cured on cl5-traces by the birth record: the empty directory has none. The reviewer's form again.
	cut, said := s.rcl6Cut(ofA)
	if cut {
		t.Errorf("B has starts %q and %d files, no journal of its own; frame 6 is on its disk, which is not mounted, and is set aside:\n%.300s", w.Starts, w.Disk.Files, said)
	}
	if !strings.Contains(said, "has no birth record") || !strings.Contains(said, "its dataset not mounted") || !strings.Contains(said, "What to do") {
		t.Errorf("the refusal does not say why, or what to do:\n%s", said)
	}
}

// Place 6. What the mark says when it was made must be what the rule does: it opens nothing.
func TestRcl6Q5_TheTextAfterTheMark(t *testing.T) {
	s, old, _ := cl5Short(t)
	out, err := s.cl5Mark(old, "4")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(strings.Join(strings.Fields(out), " "), "Journals that this node begins from now on can be repaired") {
		t.Errorf("the mark opens no repair, and says:\n%s", out)
	}
}

// Q4. Row 7 of the table: replica-lost-v3 is a file. "The disk cannot be read" and "refuses, by the file's name". B's daemon is in a
// doubt (its closure store cannot be read), cannot note it because of the file, and says so. The store is readable at the next start,
// so the copies take frames. The scan takes the file for one of an unknown form without the journal's ID, and the disk counts.
func TestRcl6Q4_AFileInThePlaceOfTheTrace(t *testing.T) {
	s := newCatchUpCluster(t)
	ofA := s.writeEarlier(0, uuidN(207), 5)
	s.tear(0, ofA, 6, nextFrame(t, ofA, 6), 150)
	root := filepath.Join(s.configs[1].ControlDir, "normal-journal")
	store := filepath.Join(root, "closure-v3")
	dir := filepath.Join(store, uuidN(1).String(), uuidN(12).String()) // without CURRENT, as in TestRway1bCostOfOneFailedRead
	if err := errors.Join(os.MkdirAll(dir, 0o700), os.WriteFile(filepath.Join(dir, "manifest-x"), []byte("x"), 0o600), os.WriteFile(filepath.Join(root, "replica-lost-v3"), nil, 0o600)); err != nil {
		t.Fatal(err)
	}
	s.run(retentionServeOptions)
	s.await("the doubt that cannot be noted", func() bool { return strings.Contains(s.logs[1].String(), "the noting of a loss could not be written") })
	s.stop()
	if s.hasFrame(1, ofA, 1) {
		t.Fatal("B took a frame in the doubt")
	}
	if err := os.Rename(store, filepath.Join(t.TempDir(), "store")); err != nil {
		t.Fatal(err)
	}
	s.restart(retentionServeOptions)
	s.await("A's journal on B", func() bool { return s.hasFrame(1, ofA, 5) })
	s.stop()
	if _, err := s.command(1, "journal-witness", s.ask(ofA, 6)...); err != nil {
		if !strings.Contains(err.Error(), "replica-lost-v3") {
			t.Fatal(err)
		}
		return // as the table says: B gives no witness
	}
	if cut, said := s.rcl6Cut(ofA); cut {
		t.Errorf("B could not note its doubt, and the file is still in the way; frame 6 is set aside:\n%.300s", said)
	}
}

// Q7, place 3. The origin has the trace, and C has frame 6 whole: a write that this disk lost. The first run of the command, without
// witnesses, printed the journal-witness line for the others until now. It alone gives the values of --end and --origin-starts. With the
// trace it refuses before that, so nobody is told to look at the other disks, and nobody learns that the frame is there.
func TestRcl6Q7_NobodyIsAskedForTheOriginsFrame(t *testing.T) {
	s, stream := rcl5Torn(t) // B's journal
	if err := os.WriteFile(s.framePath(2, "replica-v3", stream, 6), nextFrame(t, stream, 6), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := s.command(1, "journal-repair-tail")
	if !errors.Is(err, ErrJournalRefused) || !strings.Contains(out, "journal-witness") {
		t.Fatalf("without a trace: %v\n%s", err, out)
	}
	if err := os.Mkdir(filepath.Join(s.configs[1].ControlDir, "normal-journal", "replica-lost-v3"), 0o700); err != nil {
		t.Fatal(err)
	}
	out, err = s.command(1, "journal-repair-tail")
	if !errors.Is(err, ErrJournalRefused) {
		t.Fatal(err, out)
	}
	// Cured on cl5-traces (askRefused); the reviewer's form again, with the values that the line needs.
	if !strings.Contains(out+err.Error(), "journal-witness") || !strings.Contains(out, "--end ") || !strings.Contains(out, "--origin-starts ") || !strings.Contains(out, "missing: node ") {
		t.Errorf("the refusal does not say how to ask the others, of which one has the frame:\n%s%v", out, err)
	}
	if !strings.Contains(out, "is not repaired, whatever the other nodes say") || strings.Contains(out, "Nothing on this node's disk names it") {
		t.Errorf("the text promises a repair, or does not say that there is none:\n%s", out)
	}
	planned, said := s.cl5Repair(1, stream, 6, false)
	cl5Refused(t, planned, said, "the file of frame 6 itself", "once noted a loss, a doubt or a mark") // asked with the test's own values both are said
}
