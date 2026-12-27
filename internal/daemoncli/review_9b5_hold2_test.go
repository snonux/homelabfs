package daemoncli

import (
	"os"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

// Second round of the review of "snapshot hold" (9b5), 2026-12-27: it gave three
// acks at ed4204b27.

// S1: the directory that the path leads to is not the daemon's, and another
// program has it locked: journal-witness and journal-repair-tail do so for their
// whole run (openStoppedJournal takes LOCK_EX, and gets it there), a second hold
// tool for a moment. "It is locked" is then no proof that the daemon has it open.
func TestReviewHoldLockOfAnotherProgram(t *testing.T) {
	e := newEvidenceCluster(t, 0)
	e.write()
	s := e.set(0x54)
	modelStorage(t, e, s)
	e.hold(s.id, e.auth)
	f := s.holdFiles()

	path := roleDir(e.configs[2], "journal")
	if err := os.Rename(path, path+".below"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := os.Remove(path); err != nil {
			t.Error(err)
		}
		if err := os.Rename(path+".below", path); err != nil {
			t.Error(err)
		}
	}()
	lock, err := lockJournalDir(path, unix.LOCK_EX)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = lock.Close() }()
	if held, err := s.holdAt(2, f); err == nil || !strings.Contains(err.Error(), "another program has it locked") {
		t.Fatalf("%v, %d acks; the journal's is for an empty directory that the daemon does not have open", err, len(held))
	}
}
