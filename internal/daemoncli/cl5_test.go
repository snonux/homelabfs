package daemoncli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/recovery/tornwitness"
)

// Task cl5, C7 (docs/spec/Checkpoints-W3-daemon-retention.md, "An own journal that is short"):
// a node that lost a frame of an old journal of its own is refused by every later repair, as an
// origin and as a witness, until an operator marks the loss. These tests use the commands alone.

// cl5Repair runs journal-repair-tail on daemon origin for frame n of its journal stream, with a
// witness of each other node.
func (s *catchUpCluster) cl5Repair(origin int, stream record.OriginStream, n uint64, confirm bool) (planned bool, said string) {
	s.t.Helper()
	args := []string{"--journal", stream.Journal.String()}
	for m := range s.configs {
		if m != origin {
			file, _ := s.witness(m, stream, n)
			args = append(args, "--witness", file)
		}
	}
	out, err := s.command(origin, "journal-repair-tail", args...)
	if err != nil && !errors.Is(err, ErrJournalRefused) {
		s.t.Fatal(err)
	}
	if err != nil {
		return false, err.Error()
	}
	if confirm {
		if out, err := s.command(origin, "journal-repair-tail", append(args, "--confirm", confirmPattern.FindStringSubmatch(out)[1])...); err != nil {
			s.t.Fatalf("%v\n%s", err, out)
		}
	}
	return true, out
}

// cl5Mark marks B's old journal as ending at frame n.
func (s *catchUpCluster) cl5Mark(old record.OriginStream, n string) (string, error) {
	return s.command(1, "journal-repair-tail", "--mark-lost", old.Journal.String(), "--ends-at", n)
}

// cl5Next starts all daemons again, lets daemon m write a frame into its new journal, waits
// until daemon to has it, stops all, and tears the journal behind its last frame.
func (s *catchUpCluster) cl5Next(m, to int) (record.OriginStream, uint64) {
	s.t.Helper()
	s.restart(retentionServeOptions)
	stream := s.own(m)
	s.append(m, 1)
	s.await("the new journal's copy", func() bool { return s.hasFrame(to, stream, 1) })
	s.stop()
	last := s.lastFrame(m, stream)
	s.tear(m, stream, last+1, nextFrame(s.t, stream, last+1), 150)
	return stream, last + 1
}

// cl5Short: B, daemon 1, has an old journal of five frames, and A, daemon 0, has one too. All
// nodes have all of both. Then B's disk loses frame 5 of its own while B is stopped.
func cl5Short(t *testing.T) (s *catchUpCluster, old, ofA record.OriginStream) {
	s = newCatchUpCluster(t)
	old, ofA = s.writeEarlier(1, uuidN(203), 5), s.writeEarlier(0, uuidN(205), 5)
	s.run(retentionServeOptions)
	s.converged(1, old, 5)
	s.converged(0, ofA, 5)
	s.stop()
	if err := os.Remove(s.framePath(1, "origin-v3", old, 5)); err != nil {
		t.Fatal(err)
	}
	return s, old, ofA
}

func cl5Refused(t *testing.T, planned bool, said string, wants ...string) {
	t.Helper()
	if planned {
		t.Fatalf("a plan was made:\n%s", said)
	}
	for _, want := range wants {
		if !strings.Contains(said, want) {
			t.Fatalf("the refusal does not say %q:\n%s", want, said)
		}
	}
}

// The origin's side. Without a mark the journal that B begins after the loss is refused, and
// the refusal prints the way out. With the mark that journal stays refused, since it was on the
// disk then; the next one is repaired. If the old journal loses another frame, all is refused again.
func TestCl5TheMarkOpensLaterJournals(t *testing.T) {
	s, old, _ := cl5Short(t)
	first, n := s.cl5Next(1, 0)
	way := "--mark-lost " + old.Journal.String() + " --ends-at 4"
	planned, said := s.cl5Repair(1, first, n, false)
	cl5Refused(t, planned, said, "up to frame 4, and another disk has it up to frame 5", way)

	if out, err := s.cl5Mark(old, "4"); err != nil || !strings.Contains(out, "marked: journal "+old.Journal.String()) {
		t.Fatalf("%v\n%s", err, out)
	}
	planned, said = s.cl5Repair(1, first, n, false)
	cl5Refused(t, planned, said, "once lost frames")
	if strings.Contains(said, way) {
		t.Fatalf("the marked journal is still held against the node:\n%s", said)
	}

	later, n := s.cl5Next(1, 0)
	if planned, said := s.cl5Repair(1, later, n, true); !planned {
		t.Fatalf("a journal that began after the mark is refused:\n%s", said)
	}
	if _, err := os.Stat(s.framePath(1, "origin-v3", later, n)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the cut frame is still there: %v", err)
	}
	if _, err := os.Stat(s.framePath(1, "origin-v3", first, s.lastFrame(1, first))); err != nil {
		t.Fatal("the journal with a note lost its end:", err)
	}

	third, n := s.cl5Next(1, 0)
	if err := os.Remove(s.framePath(1, "origin-v3", old, 4)); err != nil {
		t.Fatal(err)
	}
	planned, said = s.cl5Repair(1, third, n, false)
	cl5Refused(t, planned, said, "up to frame 3, and it ended at frame 4 when it was marked", "--ends-at 3")
}

// The witness's side. B is short, and A's torn journal is refused because of it. With the mark
// A's journal that B had then stays refused. One that A begins later is repaired if B has a
// copy of it, and refused if B has none.
func TestCl5AShortWitness(t *testing.T) {
	s, old, ofA := cl5Short(t)
	s.tear(0, ofA, 6, nextFrame(t, ofA, 6), 150)
	planned, said := s.cl5Repair(0, ofA, 6, false)
	cl5Refused(t, planned, said, "has its own journal "+old.Journal.String()+" up to frame 4, and another disk has it up to frame 5", "--mark-lost "+old.Journal.String()+" --ends-at 4")

	if out, err := s.cl5Mark(old, "4"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	planned, said = s.cl5Repair(0, ofA, 6, false)
	cl5Refused(t, planned, said, "once lost frames")

	later, n := s.cl5Next(0, 1)
	if planned, said := s.cl5Repair(0, later, n, false); !planned {
		t.Fatalf("a journal that began after the mark is refused:\n%s", said)
	}
	if err := os.RemoveAll(filepath.Dir(s.framePath(1, "replica-v3", later, 1))); err != nil {
		t.Fatal(err)
	}
	planned, said = s.cl5Repair(0, later, n, false)
	cl5Refused(t, planned, said, "has no copy of this journal")
}

// What the mark refuses, and that a mark without its last file counts for nothing.
func TestCl5WhatTheMarkRefuses(t *testing.T) {
	s, old, ofA := cl5Short(t)
	notes := filepath.Join(s.configs[1].ControlDir, "normal-journal", "replica-lost-v3")
	for _, c := range []struct{ journal, n, want string }{
		{ofA.Journal.String(), "5", "this node has no journal"},
		{old.Journal.String(), "5", "ends at frame 4 on this disk, not at frame 5"},
		{old.Journal.String(), "3", "ends at frame 4 on this disk, not at frame 3"},
	} {
		out, err := s.command(1, "journal-repair-tail", "--mark-lost", c.journal, "--ends-at", c.n)
		if !errors.Is(err, ErrJournalRefused) || !strings.Contains(err.Error(), c.want) {
			t.Fatalf("%s at %s: %v\n%s", c.journal, c.n, err, out)
		}
	}
	for _, args := range [][]string{{"--mark-lost", old.Journal.String()}, {"--ends-at", "4"}, {"--mark-lost", old.Journal.String(), "--ends-at", "4", "--journal", old.Journal.String()}} {
		if out, err := s.command(1, "journal-repair-tail", args...); err == nil || !strings.Contains(err.Error(), "go together") {
			t.Fatalf("%v: %v\n%s", args, err, out)
		}
	}
	if _, err := os.Stat(notes); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("a refused mark wrote notes:", err)
	}
	s.tear(1, old, 5, nextFrame(t, old, 5), 150)
	if out, err := s.cl5Mark(old, "4"); !errors.Is(err, ErrJournalRefused) || !strings.Contains(err.Error(), "half a frame") {
		t.Fatalf("a torn journal: %v\n%s", err, out)
	}
	if err := os.Remove(s.framePath(1, "origin-v3", old, 5)); err != nil {
		t.Fatal(err)
	}

	if out, err := s.cl5Mark(old, "4"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	mark := filepath.Join(notes, strings.TrimPrefix(filepath.Dir(s.framePath(1, "origin-v3", old, 1)), filepath.Join(s.configs[1].ControlDir, "normal-journal", "origin-v3")), "short")
	if err := os.Remove(mark); err != nil { // as if the power had gone before the last file
		t.Fatal(err)
	}
	s.tear(0, ofA, 6, nextFrame(t, ofA, 6), 150)
	planned, said := s.cl5Repair(0, ofA, 6, false)
	cl5Refused(t, planned, said, "up to frame 4, and another disk has it up to frame 5")
	if out, err := s.cl5Mark(old, "4"); err != nil { // and again, which is always safe
		t.Fatalf("%v\n%s", err, out)
	}
	if _, err := os.Stat(mark); err != nil {
		t.Fatal(err)
	}
}

// Task cl5, C8 ("What the emergency tools leave"): a disk with a resynced copy, or with whole
// frames that were set aside, is refused with that reason, as the origin's disk and as a
// witness's, and for any journal. Without them the same repair is planned.
func TestCl5WhatTheEmergencyToolsLeft(t *testing.T) {
	s := newCatchUpCluster(t)
	earlier, ofA := s.writeEarlier(1, uuidN(201), 5), s.writeEarlier(0, uuidN(205), 5)
	s.run(retentionServeOptions)
	s.converged(1, earlier, 5)
	s.converged(0, ofA, 5)
	s.stop()
	s.tear(1, earlier, 6, nextFrame(t, earlier, 6), 150)
	anchor, err := segment.EncodeOriginAnchor(segment.OriginAnchor{Index: 1, First: 3, Basis: segment.AnchorResync, LastHash: record.Hash{4}, Checkpoint: record.Hash{5},
		Ref: record.NormalRef{Stream: earlier, Sequence: 2, Creator: record.Launch{Node: earlier.Origin, Incarnation: uuidN(99)}, Kind: record.NormalReplicaPolicyKind, SHA256: record.Hash{6}}})
	if err != nil {
		t.Fatal(err)
	}
	aside := fmt.Sprintf("s%020d.%064x.frame", 3, 7)
	for name, c := range map[string]struct {
		file string
		raw  []byte
		want string
	}{
		"a witness's copy was resynced":          {filepath.Join(filepath.Dir(s.framePath(2, "replica-v3", earlier, 1)), segment.OriginAnchorName(1)), anchor, "a copy that was resynced"},
		"a witness set frames of its own aside":  {filepath.Join(filepath.Dir(s.framePath(0, "origin-v3/divergent-evidence", ofA, 1)), aside), nextFrame(t, ofA, 3), "node " + s.configs[0].NodeID + ", journal " + tornwitness.StreamText(ofA) + ": frames of this journal that an emergency tool set aside"},
		"the origin set frames of its own aside": {filepath.Join(filepath.Dir(s.framePath(1, "origin-v3/divergent-evidence", earlier, 1)), aside), nextFrame(t, earlier, 3), "node " + s.configs[1].NodeID + ", journal " + tornwitness.StreamText(earlier) + ": frames of this journal that an emergency tool set aside"},
	} {
		if planned, said := s.cl5Repair(1, earlier, 6, false); !planned {
			t.Fatalf("%s: refused before: %s", name, said)
		}
		if err := os.MkdirAll(filepath.Dir(c.file), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(c.file, c.raw, 0o600); err != nil {
			t.Fatal(err)
		}
		planned, said := s.cl5Repair(1, earlier, 6, false)
		cl5Refused(t, planned, said, "this command cannot judge", c.want)
		if err := os.Remove(c.file); err != nil {
			t.Fatal(err)
		}
	}
}
