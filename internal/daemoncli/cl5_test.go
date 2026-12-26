package daemoncli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"git.buetow.org/homelabfs/internal/admin"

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
	return s.command(1, "journal-repair-tail", "--mark-lost", old.Journal.String(), "--ends-at", n, "--no-longer-a-witness")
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
	s.killed(1) // the frame went while the node ran: behind a clean stop the note of the ends tells it, and the tool makes the trace itself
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
// the refusal prints the mark. With the mark that journal stays refused, since it was on the
// disk then. Turned round on 2026-12-25 (docs/spec/Checkpoints-W3-noted-disks.md): the next one
// was repaired; now a marked disk is in no repair, and its cut end stays. If the old journal
// loses another frame, that is said too.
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
	planned, said = s.cl5Repair(1, later, n, true)
	cl5Refused(t, planned, said, "once noted a loss, a doubt or a mark", "There is no way out", "What to do")
	if _, err := os.Stat(s.framePath(1, "origin-v3", later, n)); err != nil {
		t.Fatalf("the cut frame of the journal that began after the mark is gone: %v", err)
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
// A's journal that B had then stays refused, and so does one that A begins later, with a copy
// on B or without (REVIEW-cl5.md, K1): B's disk cannot prove that it began later. C's journals too.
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
	planned, said = s.cl5Repair(0, later, n, false)
	cl5Refused(t, planned, said, "once noted a loss, a doubt or a mark", "There is no way out")
	if err := os.RemoveAll(filepath.Dir(s.framePath(1, "replica-v3", later, 1))); err != nil {
		t.Fatal(err)
	}
	planned, said = s.cl5Repair(0, later, n, false)
	cl5Refused(t, planned, said, "once noted a loss, a doubt or a mark", "There is no way out")
	ofC, n := s.cl5Next(2, 1)
	planned, said = s.cl5Repair(2, ofC, n, false)
	cl5Refused(t, planned, said, "once noted a loss, a doubt or a mark", "There is no way out")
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
	if err := os.Truncate(s.framePath(1, "origin-v3", old, 2), 100); err != nil { // damage within, not a cut end
		t.Fatal(err)
	}
	if out, err := s.cl5Mark(old, "4"); !errors.Is(err, ErrJournalRefused) || !strings.Contains(err.Error(), "damaged in another way than by a cut end") {
		t.Fatalf("a damaged journal: %v\n%s", err, out)
	}
	if _, err := os.Stat(notes); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("a refused mark wrote notes:", err)
	}
	two, err := os.ReadFile(s.framePath(0, "replica-v3", old, 2))
	if err != nil {
		t.Fatal(err)
	}
	s.tear(1, old, 2, two, len(two))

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

// A journal that ends in zeros of a frame's full length is not a cut end. The command refuses it,
// says that it stays so, and moves nothing.
func TestCl5ZerosStayRefused(t *testing.T) {
	s := newCatchUpCluster(t)
	earlier := s.writeEarlier(1, uuidN(201), 5)
	s.run(retentionServeOptions)
	s.converged(1, earlier, 5)
	s.stop()
	size := len(nextFrame(t, earlier, 6))
	s.tear(1, earlier, 6, make([]byte, size), size)
	for _, args := range [][]string{nil, {"--journal", earlier.Journal.String()}} {
		out, err := s.command(1, "journal-repair-tail", args...)
		if !errors.Is(err, ErrJournalRefused) || !strings.Contains(err.Error(), "ends in zeros after a power cut is among these and stays refused") {
			t.Fatalf("%v: %v\n%s", args, err, out)
		}
	}
	if raw, err := os.ReadFile(s.framePath(1, "origin-v3", earlier, 6)); err != nil || len(raw) != size {
		t.Fatalf("the zeros were moved: %d bytes, %v", len(raw), err)
	}
}

// Task cl5, status: replication-lag of a running daemon says which journals are marked, when
// and why: the mark of the short journal first, then the notes. A node without a note says
// nothing of it.
func TestCl5TheStatusSaysWhatIsMarked(t *testing.T) {
	s, old, ofA := cl5Short(t)
	before := time.Now().Add(-2 * time.Second)
	if out, err := s.cl5Mark(old, "4"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	s.restart(retentionServeOptions)
	s.retention(1)
	r, err := s.lagOf(1)
	if err != nil || r.ReplicationLag == nil || r.ReplicationLag.MarkedUnread != "" {
		t.Fatalf("%+v %v", r, err)
	}
	marked := r.ReplicationLag.Marked
	if len(marked)+r.ReplicationLag.MarkedOmitted < 3 || len(marked) < 2 { // the mark, and a note for the old journal and for the copy of A's
		t.Fatalf("%+v", r.ReplicationLag)
	}
	first := marked[0]
	if first.Mark != "short" || first.StreamJournal != old.Journal.String() || first.StreamOrigin != s.configs[1].NodeID || first.EndsAt != 4 || !strings.Contains(first.Why, "journal-repair-tail --mark-lost") {
		t.Fatalf("%+v", first)
	}
	journals := map[string]bool{}
	for _, m := range marked[1:] {
		when, err := time.Parse(time.RFC3339, m.When)
		if m.Mark != "loss" || err != nil || when.Before(before) || !strings.Contains(m.Why, "ends at frame 4") {
			t.Fatalf("%+v %v", m, err)
		}
		journals[m.StreamJournal] = true
	}
	if !journals[old.Journal.String()] || !journals[ofA.Journal.String()] {
		t.Fatalf("%+v", marked)
	}
	s.retention(0)
	if r, err := s.lagOf(0); err != nil || r.ReplicationLag == nil || r.ReplicationLag.Marked != nil || r.ReplicationLag.MarkedOmitted != 0 {
		t.Fatalf("a node without a note: %+v %v", r, err)
	}
	s.stop()
}

// The list is bounded and fits the reply, a file that is no note of a journal is said, and
// without the tree the reply is the hook's.
func TestCl5MarkedLag(t *testing.T) {
	control := t.TempDir()
	plain := admin.ReplicationLag{Enabled: true, Disconnected: []string{}, Entries: []admin.LagEntry{}}
	hook := func(context.Context) (admin.ReplicationLag, error) { return plain, nil }
	got, err := markedLag(control, hook)(t.Context())
	if want, _ := json.Marshal(plain); err != nil || !bytes.Equal(must(json.Marshal(got)), want) {
		t.Fatalf("without a note: %+v %v", got, err)
	}
	if _, err := markedLag(control, func(context.Context) (admin.ReplicationLag, error) { return plain, errors.New("no") })(t.Context()); err == nil {
		t.Fatal("the hook's error is gone")
	}
	stream := record.OriginStream{Cluster: uuidN(1), Volume: uuidN(2), Generation: uuidN(3), Configuration: uuidN(4), Epoch: 7, Origin: uuidN(5)}
	root := filepath.Join(control, "normal-journal")
	for n := range 40 {
		stream.Journal = uuidN(byte(100 + n))
		dir := filepath.Join(root, "replica-lost-v3"+strings.TrimPrefix(segment.OriginDirectory(stream), "origin-v3"))
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "lost"), []byte(strings.Repeat("ä\n", 300+n*100)), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "replica-lost-v3", "stray"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "replica-lost-v3"+strings.TrimPrefix(segment.OriginDirectory(stream), "origin-v3"), "short"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err = markedLag(control, hook)(t.Context())
	if err != nil || len(got.Marked) != maxMarksShown || got.MarkedOmitted != 40-maxMarksShown || !got.Fits() {
		t.Fatalf("%d shown, %d omitted, fits %v, %v", len(got.Marked), got.MarkedOmitted, got.Fits(), err)
	}
	all, err := journalMarks(root)
	if err == nil || !strings.HasPrefix(got.MarkedUnread, "2 files or directories are no note or mark of a journal, or were not read: ") || !strings.Contains(err.Error(), "stray is in no journal's directory") || !strings.Contains(err.Error(), "not a mark of format") {
		t.Fatalf("%q\n%v", got.MarkedUnread, err)
	}
	if len(all) != 40 || !strings.Contains(all[39].Why+all[0].Why, "the note's text was not read") {
		t.Fatalf("%d notes: a note that is too long to read is not listed", len(all))
	}
	for _, m := range got.Marked {
		if len(m.Why) > maxWhyBytes+3 || !utf8.ValidString(m.Why) || strings.Contains(m.Why, "\n") {
			t.Fatalf("%q", m.Why)
		}
	}
}

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

// REVIEW-cl5.md, L2: the mark asks first. Without --no-longer-a-witness it checks, writes
// nothing and says what it ends; with it the mark is made.
func TestCl5L2TheMarkAsksFirst(t *testing.T) {
	s, old, _ := cl5Short(t)
	notes := filepath.Join(s.configs[1].ControlDir, "normal-journal", "replica-lost-v3")
	out, err := s.command(1, "journal-repair-tail", "--mark-lost", old.Journal.String(), "--ends-at", "4")
	if !errors.Is(err, ErrJournalRefused) {
		t.Fatalf("%v\n%s", err, out)
	}
	for _, want := range []string{"nothing was written", "ends at frame 4", "takes this node out of every repair", "What it opens: nothing", "for good", "--mark-lost " + old.Journal.String() + " --ends-at 4 --no-longer-a-witness"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the question does not say %q:\n%v", want, err)
		}
	}
	if _, err := os.Stat(notes); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("the question wrote a note:", err)
	}
	if out, err := s.command(1, "journal-repair-tail", "--mark-lost", old.Journal.String(), "--ends-at", "5"); !errors.Is(err, ErrJournalRefused) || strings.Contains(err.Error(), "--no-longer-a-witness") {
		t.Fatalf("a wrong end is asked about: %v\n%s", err, out)
	}
	if out, err := s.command(1, "journal-repair-tail", "--no-longer-a-witness"); err == nil || !strings.Contains(err.Error(), "go together") {
		t.Fatalf("the flag alone: %v\n%s", err, out)
	}
	if out, err := s.cl5Mark(old, "4"); err != nil || !strings.Contains(out, "marked: journal") {
		t.Fatalf("%v\n%s", err, out)
	}
}

// REVIEW-cl5.md, L3: a mark that cannot be read makes the disk unreadable, for a witness and
// for the mark itself. The refusal says what to do, and doing it leads out.
func TestCl5L3ADamagedMark(t *testing.T) {
	s, old, ofA := cl5Short(t)
	if out, err := s.cl5Mark(old, "4"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	mark := filepath.Join(filepath.Dir(s.framePath(1, "replica-lost-v3", old, 1)), "short")
	if err := os.Truncate(mark, 20); err != nil {
		t.Fatal(err)
	}
	s.tear(0, ofA, 6, nextFrame(t, ofA, 6), 150)
	_, witness := s.command(1, "journal-witness", s.ask(ofA, 6)...)
	_, again := s.cl5Mark(old, "4")
	for _, err := range []error{witness, again} {
		if err == nil {
			t.Fatal("a disk with half a mark is read")
		}
		for _, want := range []string{"no whole mark of this journal", "move that file out of the journal root", "keep it", "--mark-lost " + old.Journal.String()} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("the refusal does not say %q:\n%v", want, err)
			}
		}
	}
	if err := os.Rename(mark, filepath.Join(t.TempDir(), "short")); err != nil {
		t.Fatal(err)
	}
	if out, err := s.cl5Mark(old, "4"); err != nil {
		t.Fatalf("the mark after the damaged one was moved: %v\n%s", err, out)
	}
	if _, err := s.command(1, "journal-witness", s.ask(ofA, 6)...); err != nil {
		t.Fatal(err)
	}
}

// REVIEW-cl5.md, M1: a data directory whose notes a build of today wrote, and wrote only in
// part: B's own old journal, which A's frame 2 names, has none, and nothing lists the noted
// journals. The repair refuses B's word by name and says what to do. No flag takes that. The
// next start of B's daemon finishes the noting; after it B's old journal has its note, the
// list names it, and B proves nothing about A's journal.
func TestCl5M1NotesOfABuildOfToday(t *testing.T) {
	s, ofB, ofA := rcl5OldName(t)
	root := filepath.Join(s.configs[1].ControlDir, "normal-journal")
	copies, err := filepath.Glob(filepath.Join(root, "replica-v3", "*", "*", "*", "*", "*", "*", "*"))
	if err != nil || len(copies) == 0 {
		t.Fatal(copies, err)
	}
	for _, dir := range copies {
		rel, err := filepath.Rel(filepath.Join(root, "replica-v3"), dir)
		if err != nil {
			t.Fatal(err)
		}
		note := filepath.Join(root, "replica-lost-v3", rel)
		if err := errors.Join(os.MkdirAll(note, 0o700), os.WriteFile(filepath.Join(note, "lost"), []byte("This disk lost confirmed frames.\n"), 0o600)); err != nil {
			t.Fatal(err)
		}
	}
	s.rcl5Copy(0, 1, ofA, 5)
	planned, said := s.cl5Repair(0, ofA, 6, false)
	// Turned round on 2026-12-25: the refusal said to start the daemon once, which finished the noting and wrote
	// the list. Now the notes are the trace, the refusal is for good, and a start writes nothing.
	cl5Refused(t, planned, said, "noted a loss", "There is no way out", "What to do")
	if _, w := s.witness(1, ofA, 6); w.Disk.Trace == "" || w.Disk.Unproved() == "" {
		t.Fatalf("B's witness: %+v", w.Disk)
	}
	s.restart(retentionServeOptions)
	s.stop()
	if _, err := os.Stat(filepath.Join(root, "replica-lost-v3", "noted-own")); err == nil {
		t.Fatal("the start wrote a list")
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(s.framePath(1, "replica-lost-v3", ofB, 1)), "lost")); err == nil {
		t.Fatal("the start noted B's old journal")
	}
	planned, said = s.cl5Repair(0, ofA, 6, true)
	cl5Refused(t, planned, said, "noted a loss", "There is no way out")
}

// REVIEW-cl5.md, M3: the mark takes --stream NAME with any end, so that the one command which
// the refusal of a damaged mark prints holds for every journal. The name must be the journal's.
func TestCl5M3TheMarkTakesTheNameWithAnyEnd(t *testing.T) {
	s, old, ofA := cl5Short(t)
	name := tornwitness.StreamText(old)
	mark := []string{"--mark-lost", old.Journal.String(), "--ends-at", "4", "--stream"}
	for why, c := range map[string]struct {
		args []string
		want string
	}{
		"the name of another journal":  {append(slices.Clone(mark), tornwitness.StreamText(ofA)), "--stream names no journal"},
		"no name of a journal":         {append(slices.Clone(mark), "x"), "names no journal"},
		"the name without the mark":    {[]string{"--stream", name}, "--stream NAME goes with --mark-lost"},
		"the end 0 without the name":   {[]string{"--mark-lost", old.Journal.String(), "--ends-at", "0"}, "--ends-at 0 needs it"},
		"the name and the end, asking": {append(slices.Clone(mark), name), "--ends-at 4 --stream " + name + " --no-longer-a-witness"},
	} {
		if out, err := s.command(1, "journal-repair-tail", c.args...); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v\n%s", why, err, out)
		}
	}
	if out, err := s.command(1, "journal-repair-tail", append(mark, name, "--no-longer-a-witness")...); err != nil || !strings.Contains(out, "marked: journal") {
		t.Fatalf("%v\n%s", err, out)
	}
}

// The witness of format 8 (docs/spec/Checkpoints-W3-noted-disks.md) and the builds before it,
// on a cluster that never noted anything, where this build makes a plan: an older build
// refuses this build's witnesses, and its own witness is refused here. HFS_CL5_OLD names the
// older homelabfs binaries, with a colon between.
func TestCl5Format8AndOlderBuilds(t *testing.T) {
	if os.Getenv("HFS_CL5_OLD") == "" {
		t.Skip("HFS_CL5_OLD names no binary")
	}
	s, stream := rcl5Torn(t)
	if planned, said := s.cl5Repair(1, stream, 6, false); !planned {
		t.Fatalf("this build makes no plan:\n%s", said)
	}
	of0, w := s.witness(0, stream, 6)
	of2, _ := s.witness(2, stream, 6)
	if w.Format != "homelabfs.journal-witness/10" {
		t.Fatalf("this build's witness is of %s", w.Format)
	}
	olds := strings.Split(os.Getenv("HFS_CL5_OLD"), ":")
	// The note of the ends of a clean stop (task cl5-traces, S1) is a name that an older build does not know either.
	for _, old := range olds {
		args := append([]string{"journal-witness", "--config", configName(s.configs[2]), "--disposable-validation"}, s.ask(stream, 6)...)
		if out, err := exec.Command(old, args...).CombinedOutput(); err == nil || !strings.Contains(string(out), endsFile+": this version does not know the name") {
			t.Errorf("%s reads node 2's disk with a note of the ends: %v\n%s", filepath.Base(old), err, out)
		}
	}
	s.killed()
	// On disks with a birth record (task cl5-traces) an older build reads nothing: no plan and no witness, by the record's name.
	const unknown = "birth-v1: a directory that this version does not know"
	for _, old := range olds {
		for _, m := range []int{1, 2} {
			args := append([]string{"journal-witness", "--config", configName(s.configs[m]), "--disposable-validation"}, s.ask(stream, 6)...)
			if m == 1 {
				args = []string{"journal-repair-tail", "--config", configName(s.configs[m]), "--disposable-validation", "--journal", stream.Journal.String(), "--witness", of0, "--witness", of2}
			}
			if out, err := exec.Command(old, args...).CombinedOutput(); err == nil || !strings.Contains(string(out), unknown) {
				t.Errorf("%s reads node %d's disk with a birth record: %v\n%s", filepath.Base(old), m, err, out)
			}
		}
	}
	// On disks as an older version leaves them, without the record, the formats decide as before.
	for _, m := range []int{1, 2} {
		cl5Must(t, os.RemoveAll(filepath.Join(cl5Root(s, m), tornwitness.BirthTree)))
	}
	for _, old := range olds {
		base := []string{"--config", configName(s.configs[1]), "--disposable-validation"}
		out, err := exec.Command(old, append(append([]string{"journal-repair-tail"}, base...), "--journal", stream.Journal.String(), "--witness", of0, "--witness", of2)...).CombinedOutput()
		// The file is refused, for its format or, by a build that reads the fields first, for the field "birth".
		if err == nil || !strings.Contains(string(out), "format") && !strings.Contains(string(out), "no whole witness") {
			t.Errorf("%s takes witnesses of format 10: %v\n%s", filepath.Base(old), err, out)
		}
		base[1] = configName(s.configs[2])
		raw, err := exec.Command(old, append(append([]string{"journal-witness"}, base...), s.ask(stream, 6)...)...).Output()
		if err != nil {
			t.Fatalf("%s: %v %s", filepath.Base(old), err, raw)
		}
		if out, err := s.command(1, "journal-repair-tail", "--journal", stream.Journal.String(), "--witness", of0, "--witness", s.file(string(raw))); err == nil || !strings.Contains(err.Error(), "another format") {
			t.Errorf("the witness of %s counts, or is refused for something else: %v\n%s", filepath.Base(old), err, out)
		}
	}
	if _, err := os.Stat(s.framePath(1, "origin-v3", stream, 6)); err != nil {
		t.Fatal("the cut frame is gone:", err)
	}
}
