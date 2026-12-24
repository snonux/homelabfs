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

// Second look at hb5-torn-earlier (REVIEW-hb5-torn.md on hb5-review-torn). A red test names
// its finding there.

// N1: the origin's disk has more of node 2's own journal than node 2 itself. A daemon sends
// only what is durable, so node 2's disk was set back or emptied, and frame 6 can have been on
// it. No word of node 2 on the torn journal is needed to see that.
func TestReview2Hb5WitnessOfADiskThatWasSetBack(t *testing.T) {
	t.Run("set back", func(t *testing.T) {
		s := newCatchUpCluster(t)
		earlier := s.writeEarlier(1, uuidN(201), 5)
		s.run(retentionServeOptions)
		s.converged(1, earlier, 5)
		s.append(2, 3)
		other := s.own(2)
		s.converged(2, other, 3)
		s.stop()
		last := s.lastFrame(2, other)
		if !s.hasFrame(1, other, last) {
			last--
		}
		for n := s.lastFrame(2, other); n >= last; n-- { // an older snapshot
			if err := os.Remove(s.framePath(2, "origin-v3", other, n)); err != nil {
				t.Fatal(err)
			}
		}
		s.tear(1, earlier, 6, nextFrame(t, earlier, 6), 150)
		out, err := s.command(1, "journal-repair-tail", s.witnesses(earlier, 6)...)
		if err == nil {
			t.Errorf("node 2 has its own journal up to %d and the origin has it up to %d; the plan is made:\n%s", last-1, last, out)
		}
	})
	t.Run("emptied", func(t *testing.T) {
		s, stream := tornAlone(t)
		other := s.stream(2, uuidN(212))
		name := s.framePath(1, "replica-v3", other, 1)
		raw, err := record.EncodeNormal(record.NormalRecord{Stream: other, Sequence: 1, Operation: uuidN(123), Creator: record.Launch{Node: other.Origin, Incarnation: uuidN(99)},
			Payload: record.OriginOpen{Segment: uuidN(70), MaximumBytes: 1024}})
		if err := errors.Join(err, os.MkdirAll(filepath.Dir(name), 0o700), os.WriteFile(name, raw, 0o600)); err != nil {
			t.Fatal(err)
		}
		if out, err := s.command(1, "journal-repair-tail", s.witnesses(stream, 6)...); err == nil {
			t.Errorf("node 2 has no journal at all and the origin has one of it; the plan is made:\n%s", out)
		}
	})
}

// N2: the note of an earlier repair names the nodes that were asked. One of them that is no
// more in the cluster file is known by that note, and must be asked again.
func TestReview2Hb5NoteKnowsANode(t *testing.T) {
	s, first := tornAlone(t)
	args := s.witnesses(first, 6)
	if out, err := s.command(1, "journal-repair-tail", append(args, "--confirm", s.dryRun(args))...); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	second := s.writeEarlier(1, uuidN(202), 5)
	s.tear(1, second, 6, nextFrame(t, second, 6), 150)
	old := s.configs[2].NodeID
	s.replaceC()
	if err := s.disk(2).Close(); err != nil {
		t.Fatal(err)
	}
	if out, _ := s.command(1, "journal-repair-tail", s.witnesses(second, 6)...); !strings.Contains(out, "missing: node "+old) {
		t.Errorf("node %s gave a witness for the repair before, and nobody asks for it now:\n%s", old, out)
	}
}

// Two journals of one node are torn by the same power cut. Each plan names the other one as
// cut, and the note of the first repair must not stop the second, in either order.
func TestReview2Hb5TwoTornJournalsOfOneNode(t *testing.T) {
	for _, order := range [][2]int{{0, 1}, {1, 0}} {
		s := newCatchUpCluster(t)
		torn := []record.OriginStream{s.writeEarlier(1, uuidN(201), 5), s.writeEarlier(1, uuidN(202), 5)}
		s.run(retentionServeOptions)
		s.converged(1, torn[0], 5)
		s.converged(1, torn[1], 5)
		s.stop()
		for _, stream := range torn {
			s.tear(1, stream, 6, nextFrame(t, stream, 6), 150)
		}
		for _, i := range order {
			args := append(s.witnesses(torn[i], 6), "--journal", torn[i].Journal.String())
			if out, err := s.command(1, "journal-repair-tail", append(args, "--confirm", s.dryRun(args))...); err != nil {
				t.Fatalf("order %v, journal %d: %v\n%s", order, i, err, out)
			}
		}
		s.restart(retentionServeOptions)
		s.append(1, 1)
		s.converged(1, s.own(1), 1)
		for _, stream := range torn {
			if strings.Contains(s.logs[1].String(), "earlier journal "+stream.Journal.String()) {
				t.Errorf("order %v: %s is still unknown", order, stream.Journal)
			}
		}
		s.stop()
	}
}

// What changes on the origin between the plan and the confirmed command refuses it, also
// outside of the journal root.
func TestReview2Hb5ConfirmSeesTheControlDirectory(t *testing.T) {
	s, stream := tornAlone(t)
	args := s.witnesses(stream, 6)
	confirm := append(args, "--confirm", s.dryRun(args))
	refused := func(why string) {
		t.Helper()
		if out, err := s.command(1, "journal-repair-tail", confirm...); err == nil {
			t.Fatalf("%s: done\n%s", why, out)
		}
		if n := s.lastFrame(1, stream); n != 6 {
			t.Fatalf("%s: the cut frame moved", why)
		}
	}
	for _, name := range []string{snapshotBookName, ".authority-install-00", "a-new-store"} {
		file := filepath.Join(s.configs[1].ControlDir, name)
		if err := os.WriteFile(file, []byte("something"), 0o600); err != nil {
			t.Fatal(err)
		}
		refused(name)
		if err := os.Remove(file); err != nil {
			t.Fatal(err)
		}
	}
	s.replaceC()
	refused("another node in the cluster file")
}

// N5, a limit that the spec names: A lost frame 5 of the torn journal, which it had
// confirmed. The repair refuses until A has it again. Only the origin can send it, and it
// does not open a torn journal. The way out belongs to that of a LOST copy; with it this
// test changes.
func TestReview2Hb5LostCopyOfATornJournal(t *testing.T) {
	for _, cut := range []bool{false, true} {
		s := newCatchUpCluster(t)
		earlier := s.writeEarlier(1, uuidN(201), 5)
		s.run(retentionServeOptions)
		s.converged(1, earlier, 5)
		s.stop()
		if err := os.Remove(s.framePath(0, "replica-v3", earlier, 5)); err != nil {
			t.Fatal(err)
		}
		if cut {
			s.tear(1, earlier, 6, nextFrame(t, earlier, 6), 150)
			if _, err := s.command(1, "journal-repair-tail", s.witnesses(earlier, 6)...); err == nil {
				t.Fatal("A confirmed frame 5 and has 4, and the plan is made")
			}
		}
		s.restart(retentionServeOptions)
		s.append(1, 2)
		s.converged(1, s.own(1), 2)
		back := false
		for end := time.Now().Add(5 * time.Second); !back && time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
			back = s.hasFrame(0, earlier, 5)
		}
		s.stop()
		t.Logf("torn %v: A has frame 5 again: %v", cut, back)
		if !cut {
			if !back {
				t.Fatal("the control: a whole journal does not heal the copy")
			}
			continue
		}
		if out, err := s.command(1, "journal-repair-tail", s.witnesses(earlier, 6)...); back || !errors.Is(err, ErrJournalRefused) || !strings.Contains(err.Error(), "confirmed it up to frame 5") {
			t.Errorf("the repair and A's copy no longer wait for each other: back %v, %v\n%s", back, err, out)
		}
	}
}
