package daemoncli

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// Last look at 9d5-lost-way1 (REVIEW-9d5-way1.md on 9d5-review-way1), 1f737d05.

// tornRepair makes the plan for frame n of B's journal stream, and carries it out if confirm is set.
func (s *catchUpCluster) tornRepair(stream record.OriginStream, n uint64, confirm bool) (planned bool, said string) {
	s.t.Helper()
	args := s.witnesses(stream, n)
	args = append(args, "--journal", stream.Journal.String())
	out, err := s.command(1, "journal-repair-tail", args...)
	if err != nil && !errors.Is(err, ErrJournalRefused) {
		s.t.Fatal(err)
	}
	if err != nil {
		return false, err.Error()
	}
	if confirm {
		if out, err := s.command(1, "journal-repair-tail", append(args, "--confirm", confirmPattern.FindStringSubmatch(out)[1])...); err != nil {
			s.t.Fatalf("%v\n%s", err, out)
		}
	}
	return true, out
}

// B's origin set frame 6 of one journal aside in an earlier repair. That leaves an honest origin,
// and its next torn journal can be repaired. If a copy then turns up that has frame 6 whole, it had been
// synced at B, and B's disk did lose it: the second repair refuses.
func TestRway1cAfterAnEarlierRepair(t *testing.T) {
	for _, turnsUp := range []bool{false, true} {
		s := newCatchUpCluster(t)
		b, second := s.writeEarlier(1, uuidN(201), 5), s.writeEarlier(1, uuidN(203), 5)
		s.run(retentionServeOptions)
		s.converged(1, b, 5)
		s.converged(1, second, 5)
		s.stop()
		six := nextFrame(t, b, 6)
		s.tear(1, b, 6, six, 150)
		if planned, said := s.tornRepair(b, 6, true); !planned {
			t.Fatal(said)
		}
		s.restart(retentionServeOptions)
		s.converged(1, b, 5)
		s.stop()
		if turnsUp {
			if err := os.WriteFile(s.framePath(0, "replica-v3", b, 6), six, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		s.tear(1, second, 6, nextFrame(t, second, 6), 150)
		planned, said := s.tornRepair(second, 6, false)
		if planned == turnsUp || turnsUp && !strings.Contains(said, "has its own journal "+b.Journal.String()+" up to frame 5, and another disk has it up to frame 6") {
			t.Fatalf("frame 6 turns up %v: planned %v, %s", turnsUp, planned, said)
		}
	}
}

// How long finding 5's rule lasts. B lost frame 5 of an old journal, and nobody gives an origin its own
// frame back. A journal that B begins afterwards cannot have lost anything then, and is refused
// all the same, unlike with a note. This states what the code does today (finding 9).
func TestRway1cShortForGood(t *testing.T) {
	s := newCatchUpCluster(t)
	old := s.writeEarlier(1, uuidN(203), 5)
	s.run(retentionServeOptions)
	s.converged(1, old, 5)
	s.stop()
	if err := os.Remove(s.framePath(1, "origin-v3", old, 5)); err != nil {
		t.Fatal(err)
	}
	s.restart(retentionServeOptions)
	after := s.own(1)
	s.append(1, 1)
	s.await("B's new journal at A", func() bool { return s.hasFrame(0, after, 1) })
	s.stop()
	last := s.lastFrame(1, after)
	s.tear(1, after, last+1, nextFrame(t, after, last+1), 150)
	if planned, said := s.tornRepair(after, last+1, false); planned || !strings.Contains(said, "up to frame 4, and another disk has it up to frame 5") {
		t.Fatalf("finding 9 is cured; turn this test round: planned %v, %s", planned, said)
	}
}

// unreadableStore puts a directory in the place of the pointer of A's closure store. It holds no
// file, so an authority is still installed over it.
func (s *catchUpCluster) unreadableStore() {
	s.t.Helper()
	dir := filepath.Join(s.configs[0].ControlDir, "normal-journal", "closure-v3", uuidN(1).String(), uuidN(12).String(), "CURRENT")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		s.t.Fatal(err)
	}
}

// A's closure store cannot be read, so the open of its copies takes four seconds longer. Meanwhile
// A's grants, the writes of B and C and the status go on; A takes no frame of a journal. Then all of
// it is caught up. A stop within the four seconds does not wait for them.
func TestRway1cWhatWaitsForTheStore(t *testing.T) {
	s := newClientCluster(t)
	s.unreadableStore()
	began := time.Now()
	s.run(retentionServeOptions)
	waits := func() bool { _, ok := s.serves[0].catchUp.DeliveryObservation(); return !ok }
	for m := 1; m <= 2; m++ {
		s.must(m, createCommand(s.root(m), "file of "+s.configs[m].NodeID))
	}
	s.retention(1)
	b := s.own(1)
	if !waits() || s.hasFrame(0, b, 1) {
		t.Fatalf("after %v the copies of A are open already; the test shows nothing", time.Since(began))
	}
	t.Logf("two writes were acknowledged %v after the start, before A's copies were open", time.Since(began))
	s.converged(1, b, s.lastResult(1))
	took := time.Since(began)
	t.Logf("A had B's frames after %v", took)
	if took < 4*time.Second || took > 12*time.Second {
		t.Errorf("A had B's frames after %v", took)
	}
	s.stop()
}

func TestRway1cStopWithinTheWait(t *testing.T) {
	s := newCatchUpCluster(t)
	s.unreadableStore()
	s.run(retentionServeOptions)
	time.Sleep(500 * time.Millisecond) // within the first or the second pause
	if _, ok := s.serves[0].catchUp.DeliveryObservation(); ok {
		t.Fatal("A's copies are open already; the test shows nothing")
	}
	began := time.Now()
	s.stopOne(0)
	if took := time.Since(began); took > 800*time.Millisecond {
		t.Errorf("the stop took %v", took)
	}
	if _, err := os.Stat(filepath.Join(s.configs[0].ControlDir, "normal-journal", "replica-lost-v3")); !os.IsNotExist(err) {
		t.Errorf("a stop left a note: %v", err)
	}
}
