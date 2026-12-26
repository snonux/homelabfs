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

// noteOf is A's note of a loss for stream.
func (s *catchUpCluster) noteOf(stream record.OriginStream) string {
	return filepath.Join(filepath.Dir(s.framePath(0, "replica-lost-v3", stream, 1)), "lost")
}

// Finding 1, cured. A's disk lost the end of two copies at once: frame 6 of B's journal, which
// no checkpoint named yet, and frame 5 of C's, which one did. The repair of B's journal refuses
// before a daemon has seen the loss, after a start that died between any two notes, and for
// good once frame 5 is back. Frame 6 stays in its place. (The test stated the fault before.)
func TestRway1LossInAnotherJournal(t *testing.T) {
	s, b, c := rway1(t)
	s.drop(0, b, 6)
	s.drop(0, c, 5)
	refused := func(when, reason string) {
		t.Helper()
		if planned, said := s.repair(b); planned || !strings.Contains(said, reason) {
			t.Fatalf("%s: planned %v, %s", when, planned, said)
		}
		if _, err := os.Stat(s.framePath(1, "origin-v3", b, 6)); err != nil {
			t.Fatalf("%s: frame 6: %v", when, err)
		}
	}
	const short = "up to frame 4, and confirmed it up to frame 5"
	refused("no daemon has seen it", short)
	for _, only := range []record.OriginStream{b, c} { // the start died after this note
		if err := os.MkdirAll(filepath.Dir(s.noteOf(only)), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(s.noteOf(only), nil, 0o600); err != nil {
			t.Fatal(err)
		}
		refused("one note", short)
		if err := os.RemoveAll(filepath.Join(s.configs[0].ControlDir, "normal-journal", "replica-lost-v3")); err != nil {
			t.Fatal(err)
		}
	}
	s.restart(retentionServeOptions)
	s.await("frame 5 of C's journal again", func() bool { return s.hasFrame(0, c, 5) })
	s.stop()
	for _, stream := range []record.OriginStream{b, c} {
		if _, err := os.Stat(s.noteOf(stream)); err != nil {
			t.Fatal("A did not note its loss: ", err)
		}
	}
	refused("frame 5 is back", "once lost frames")
}

// The disk of the origin itself lost data, in its copy of another journal: then the cut end can
// be a frame that was whole, and the repair refuses too.
func TestRway1LossOnTheOriginsDisk(t *testing.T) {
	s, b, c := rway1(t)
	s.drop(0, b, 6)
	if planned, said := s.repair(b); !planned {
		t.Fatal(said)
	}
	s.drop(1, c, 5)
	if planned, said := s.repair(b); planned || !strings.Contains(said, "up to frame 4, and confirmed it up to frame 5") {
		t.Fatalf("planned %v, %s", planned, said)
	}
}

// The limit that the spec names: frame 5 is put back by hand before a daemon saw the loss. Then
// nothing on any disk shows it, and frame 6 is set aside. Since the note of the ends (task cl5-traces, S1)
// that is so only if the node was killed: behind a clean stop the tool that looks while the frame is away makes
// the trace, and putting the frame back does not take it away.
func TestRway1PutBackByHand(t *testing.T) {
	t.Run("after a kill", func(t *testing.T) { rway1PutBack(t, false) })
	t.Run("after a clean stop", func(t *testing.T) { rway1PutBack(t, true) })
}

func rway1PutBack(t *testing.T, clean bool) {
	s, b, _ := rway1(t)
	if clean {
		cl5Must(t, noteEnds(s.configs[0].ControlDir)) // rway1 wrote frame 6 by hand; the daemon that took it was stopped
	} else {
		s.killed(0)
	}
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
	if planned, said := s.repair(b); planned == clean {
		t.Fatalf("after a clean stop %v, planned %v; correct the spec: %s", clean, planned, said)
	}
	if s.rcl6Trace(0) != clean {
		t.Fatalf("after a clean stop %v, trace %v", clean, s.rcl6Trace(0))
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

// A witness of format 2 or 3, from a node with an older program, whose check is right. It is refused
// as a file; the disk that made it needs no change, and the new program reads the same disk.
func TestRway1WitnessOfTheOlderFormat(t *testing.T) {
	s, b, _ := rway1(t)
	s.drop(0, b, 6)
	_, w := s.witness(0, b, 6)
	for format, taken := range map[string]bool{"homelabfs.journal-witness/10": true, "homelabfs.journal-witness/9": false, "homelabfs.journal-witness/8": false, "homelabfs.journal-witness/7": false, "homelabfs.journal-witness/6": false, "homelabfs.journal-witness/5": false, "homelabfs.journal-witness/4": false, "homelabfs.journal-witness/3": false, "homelabfs.journal-witness/2": false} {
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

// Healthy disks do not look as if they lost data: A has published closure checkpoints over its
// own journal and its copies, and each node has confirmed frames of the two others.
func TestRway1NothingIsShortBesideCheckpoints(t *testing.T) {
	s := newCheckpointCluster(t)
	s.run(everyFourSlots())
	for n := range 10 {
		s.must(1+n%2, createCommand(s.root(1+n%2), fmt.Sprint("file ", n)))
	}
	s.writesUntil(2, 10)
	b := s.own(1)
	s.stop()
	last := s.lastFrame(1, b)
	s.tear(1, b, last+1, nextFrame(t, b, last+1), 150)
	for _, m := range []int{0, 2} {
		if _, w := s.witness(m, b, last+1); w.Disk.Lost != "" || len(w.Disk.Short) != 0 {
			t.Errorf("daemon %d: %+v", m, w.Disk)
		}
	}
	if len(s.stored(0)) == 0 {
		t.Fatal("A has no checkpoint")
	}
}
