package daemoncli

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// Review of 9d5-lost-way1 (REVIEW-9d5-way1.md on 9d5-review-way1). In each test A may have had
// frame 6 of B's torn journal, whose write may be acknowledged, and lost it. The question is
// whether the repair of B's journal then sets frame 6 aside.

// rway1 runs the three daemons over earlier journals of B and of C with 5 frames each. Then it
// stops them, and A's copy of B's journal gets frame 6, whole, which no checkpoint names: that is
// how a frame lies on A right after its write was acknowledged.
func rway1(t *testing.T) (s *catchUpCluster, b, c record.OriginStream) {
	t.Helper()
	s = newCatchUpCluster(t)
	b, c = s.writeEarlier(1, uuidN(201), 5), s.writeEarlier(2, uuidN(202), 5)
	s.run(retentionServeOptions)
	s.converged(1, b, 5)
	s.converged(2, c, 5)
	s.stop()
	six := nextFrame(t, b, 6)
	if err := os.WriteFile(s.framePath(0, "replica-v3", b, 6), six, 0o600); err != nil {
		t.Fatal(err)
	}
	s.tear(1, b, 6, six, 150)
	if _, w := s.witness(0, b, 6); w.Disk.Clear() {
		t.Fatal("A has frame 6 and its witness does not say so")
	}
	return s, b, c
}

// repair returns what the repair says about frame 6 of stream. planned: it would set it aside.
func (s *catchUpCluster) repair(stream record.OriginStream) (planned bool, said string) {
	s.t.Helper()
	out, err := s.command(1, "journal-repair-tail", s.witnesses(stream, 6)...)
	if err != nil && !errors.Is(err, ErrJournalRefused) {
		s.t.Fatal(err)
	}
	if err != nil {
		return false, err.Error()
	}
	return true, out
}

// Finding 1. A's disk lost the end of two copies at once: frame 6 of B's journal, which no
// checkpoint named yet, and frame 5 of C's, which one did. A notes the loss, but for C's journal
// alone. So A's word about B's journal counts as clean, and frame 6 is set aside, although A's
// own disk says that it lost data. This states what the code does today; with the cure the
// repair refuses, and the last check turns round.
func TestRway1LossInAnotherJournal(t *testing.T) {
	s, b, c := rway1(t)
	s.drop(0, b, 6)
	s.drop(0, c, 5)
	if planned, said := s.repair(b); !planned { // no daemon has seen the loss yet
		t.Fatalf("the first half of finding 1 is cured; turn this check round: %s", said)
	}
	s.restart(retentionServeOptions)
	s.await("frame 5 of C's journal again", func() bool { return s.hasFrame(0, c, 5) })
	s.stop()
	if _, err := os.Stat(filepath.Join(filepath.Dir(s.framePath(0, "replica-lost-v3", c, 1)), "lost")); err != nil {
		t.Fatal("A did not note its loss: ", err)
	}
	planned, said := s.repair(b)
	if !planned {
		t.Fatalf("finding 1 is cured; turn this test round: %s", said)
	}
	digest := confirmPattern.FindStringSubmatch(said)
	if out, err := s.command(1, "journal-repair-tail", append(s.witnesses(b, 6), "--confirm", digest[1])...); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if _, err := os.Stat(s.framePath(1, "origin-v3", b, 6)); !os.IsNotExist(err) {
		t.Fatalf("frame 6 is still in B's journal: %v", err)
	}
}

// The limit that the spec names: frame 5 is put back by hand before a daemon saw the loss. Then
// nothing on any disk shows it, and frame 6 is set aside.
func TestRway1PutBackByHand(t *testing.T) {
	s, b, _ := rway1(t)
	name := s.framePath(0, "replica-v3", b, 5)
	raw, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	s.drop(0, b, 6, 5)
	if planned, said := s.repair(b); planned {
		t.Fatalf("A has less than it confirmed: %s", said)
	}
	if err := os.WriteFile(name, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if planned, said := s.repair(b); !planned {
		t.Fatalf("the limit is gone; correct the spec: %s", said)
	}
}

// The note goes with the disk: A's whole journal root is set back to a snapshot from before
// frame 6 and before the loss, or A comes back with an empty one, and way 1 fills it again.
// A's own journals are then shorter than the copies of them, and the repair refuses for that.
func TestRway1NoteGoesWithTheDisk(t *testing.T) {
	for _, empty := range []bool{false, true} {
		s, b, _ := rway1(t)
		root := filepath.Join(s.configs[0].ControlDir, "normal-journal")
		s.drop(0, b, 6)
		snapshot := filepath.Join(t.TempDir(), "snapshot")
		copyPrivate(t, root, snapshot)
		s.drop(0, b, 5)
		s.restart(retentionServeOptions)
		s.await("frame 5 again", func() bool { return s.hasFrame(0, b, 5) })
		own := s.own(0)
		s.append(0, 1)
		s.converged(0, own, 1)
		s.stop()
		if planned, said := s.repair(b); planned || !strings.Contains(said, "once lost frames") {
			t.Fatalf("with the note: %v, %s", planned, said)
		}
		if err := os.Rename(root, root+"-old"); err != nil {
			t.Fatal(err)
		}
		if empty {
			if err := os.Mkdir(root, 0o700); err != nil {
				t.Fatal(err)
			}
		} else {
			copyPrivate(t, snapshot, root)
		}
		if err := os.Rename(root+"-old", filepath.Join(t.TempDir(), "old")); err != nil {
			t.Fatal(err)
		}
		s.restart(retentionServeOptions)
		s.await("frame 5 on the new disk", func() bool { return s.hasFrame(0, b, 5) })
		s.stop()
		planned, said := s.repair(b)
		if planned || !strings.Contains(said, "has its own journal") {
			t.Fatalf("empty %v: planned %v, %s", empty, planned, said)
		}
		t.Logf("empty %v, the note is still said: %v", empty, strings.Contains(said, "once lost frames"))
	}
}

// B sends from its torn journal while an operator runs the commands: all of them refuse, and
// afterwards the cut end is as it was.
func TestRway1RepairWhileTheOriginSends(t *testing.T) {
	s, b, _ := rway1(t)
	s.drop(0, b, 6, 5, 4, 3, 2)
	args := s.witnesses(b, 6) // made while all stood still
	before := s.ownFiles(1, b)
	s.restart(retentionServeOptions)
	for !s.hasFrame(0, b, 5) {
		for _, more := range [][]string{nil, args} {
			if out, err := s.command(1, "journal-repair-tail", more...); err == nil || !strings.Contains(err.Error(), "replication runs on this node") {
				t.Fatalf("%v\n%s", err, out)
			}
		}
		if out, err := s.command(0, "journal-witness", s.ask(b, 6)...); err == nil || !strings.Contains(err.Error(), "replication runs on this node") {
			t.Fatalf("%v\n%s", err, out)
		}
	}
	s.stop()
	for name, data := range s.ownFiles(1, b) {
		if before[name] != data {
			t.Errorf("%s was changed", name)
		}
	}
	if out, err := s.command(1, "journal-repair-tail", args...); !errors.Is(err, ErrJournalRefused) {
		t.Errorf("the witnesses of before the start count: %v\n%s", err, out)
	}
	if planned, said := s.repair(b); planned || !strings.Contains(said, "once lost frames") {
		t.Errorf("planned %v, %s", planned, said)
	}
}

// A witness of format 2, from a node with the older program, whose check is right. It is refused
// as a file; the disk that made it needs no change, and the new program reads the same disk.
func TestRway1WitnessOfTheOlderFormat(t *testing.T) {
	s, b, _ := rway1(t)
	s.drop(0, b, 6)
	_, w := s.witness(0, b, 6)
	for format, taken := range map[string]bool{"homelabfs.journal-witness/3": true, "homelabfs.journal-witness/2": false} {
		w.Format, w.Check = format, ""
		raw, err := json.Marshal(w)
		if err != nil {
			t.Fatal(err)
		}
		w.Check = fmt.Sprintf("%x", sha256.Sum256(raw))
		if raw, err = json.Marshal(w); err != nil {
			t.Fatal(err)
		}
		args := s.witnesses(b, 6)
		args[1] = s.file(string(raw))
		if out, err := s.command(1, "journal-repair-tail", args...); (err == nil) != taken || err != nil && !strings.Contains(err.Error(), "another format") {
			t.Fatalf("%s: %v\n%s", format, err, out)
		}
	}
	if planned, said := s.repair(b); !planned {
		t.Fatal(said)
	}
}
