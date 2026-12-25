package daemoncli

import (
	"errors"
	"os"
	"strings"
	"testing"
)

// Second look at 6c5b, conditions 4 and 5: the proposal "How a loss ends" beside the repair of
// a torn journal. Way 1 is built, with the note of a loss (P3). For the rest these tests state
// what the repair of today would do after its steps. They need main and 9d5-6c5b-45 together.

// First row of its table: A lost frame 5, gets it back, and then the repair decides about
// frame 6. A's disk had lost its end, so frame 6 can have been on it too. Before frame 5 is
// back the repair refuses for that reason. After it A's note of the loss says so (P3).
func TestReview2R45RepairForgetsTheLoss(t *testing.T) {
	s := newCatchUpCluster(t)
	earlier := s.writeEarlier(1, uuidN(201), 5)
	s.run(retentionServeOptions)
	s.converged(1, earlier, 5)
	s.stop()
	if err := os.Remove(s.framePath(0, "replica-v3", earlier, 5)); err != nil {
		t.Fatal(err)
	}
	s.tear(1, earlier, 6, nextFrame(t, earlier, 6), 150)
	if out, err := s.command(1, "journal-repair-tail", s.witnesses(earlier, 6)...); err == nil {
		t.Fatalf("A has less than it confirmed, and the plan is made:\n%s", out)
	}
	s.restart(retentionServeOptions)
	s.await("frame 5 again", func() bool { return s.hasFrame(0, earlier, 5) }) // way 1
	s.restart(retentionServeOptions)                                           // it stays so in the next lifetime
	s.stop()
	out, err := s.command(1, "journal-repair-tail", s.witnesses(earlier, 6)...)
	if !errors.Is(err, ErrJournalRefused) || !strings.Contains(err.Error(), "node "+s.configs[0].NodeID+" once lost frames") {
		t.Fatalf("A lost frame 5 once, and frame 6 is set aside: %v\n%s", err, out)
	}
}

// Third row: both others confirmed frame 5, no disk has it, and it is the origin's cut frame.
// Their own confirmations name it, so the repair refuses whatever way 4 has recorded.
func TestReview2R45ConfirmationNamesTheCutFrame(t *testing.T) {
	s := newCatchUpCluster(t)
	earlier := s.writeEarlier(1, uuidN(201), 5)
	s.run(retentionServeOptions)
	s.converged(1, earlier, 5)
	s.stop()
	raw, err := os.ReadFile(s.framePath(1, "origin-v3", earlier, 5))
	if err != nil {
		t.Fatal(err)
	}
	s.tear(1, earlier, 5, raw, len(raw)-20)
	for _, m := range []int{0, 2} {
		if err := os.Remove(s.framePath(m, "replica-v3", earlier, 5)); err != nil {
			t.Fatal(err)
		}
	}
	for _, m := range []int{0, 2} {
		_, w := s.witness(m, earlier, 5)
		if w.Disk.Clear() {
			t.Fatalf("node %d names it no more; correct the review", m)
		}
		for _, f := range w.Disk.Found {
			t.Logf("node %d: %s", m, f.What)
		}
	}
}
