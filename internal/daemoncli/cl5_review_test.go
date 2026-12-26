package daemoncli

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/recovery/tornwitness"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Review of cl5, journal-repair-rest c7116983 (REVIEW-cl5.md on cl5-review-1). TestRcl5K<N>_* are
// findings and red until settled; the others are guards. A is daemon 0, B 1 and C 2.

// rcl5Way runs the command that a refusal prints for the journal, letter for letter, on daemon m. Since the
// cure of L2 that command asks first: it must refuse and name the flag that says so, and then it is run with it.
func (s *catchUpCluster) rcl5Way(m int, journal, said string) (string, error) {
	s.t.Helper()
	for line := range strings.Lines(said) {
		if at := strings.Index(line, "--mark-lost "+journal+" "); at >= 0 {
			args := strings.Fields(line[at:])
			out, err := s.command(m, "journal-repair-tail", args...)
			if err == nil {
				s.t.Fatalf("the printed mark did not ask first:\n%s", out)
			}
			if !strings.Contains(err.Error(), "--no-longer-a-witness") {
				return out, err // refused for another reason
			}
			return s.command(m, "journal-repair-tail", append(args, "--no-longer-a-witness")...)
		}
	}
	s.t.Fatalf("the refusal prints no way out for %s:\n%s", journal, said)
	return "", nil
}

func (s *catchUpCluster) rcl5Mark(m int, stream record.OriginStream, n int) {
	s.t.Helper()
	if out, err := s.command(m, "journal-repair-tail", "--mark-lost", stream.Journal.String(), "--ends-at", fmt.Sprint(n), "--no-longer-a-witness"); err != nil {
		s.t.Fatalf("%v\n%s", err, out)
	}
}

// Finding K1. B had A's journal up to frame 6: synced, and with A's memory that acknowledges the
// write. A power cut hits both. A keeps half of 6. B's disk loses its last moment: frame 5 of an own
// journal, and the copy of A's with its directory, which nothing confirmed yet. Without the
// mark B is refused for good. The operator does what each refusal says: the mark on B, then
// replication once more. That gives B frames 1 to 5 and no note, and the repair sets frame 6 aside.
func TestRcl5K1_ACopyThatWentWithItsDirectory(t *testing.T) {
	s, old, _ := cl5Short(t)
	young := s.writeEarlier(0, uuidN(207), 5)
	s.tear(0, young, 6, nextFrame(t, young, 6), 150)

	planned, said := s.cl5Repair(0, young, 6, false)
	cl5Refused(t, planned, said, "has its own journal "+old.Journal.String()+" up to frame 4")
	if out, err := s.rcl5Way(1, old.Journal.String(), said); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	planned, said = s.cl5Repair(0, young, 6, false)
	cl5Refused(t, planned, said, "There is no way out") // was "Replication has to run again first", which the cure of K1 no longer says
	s.restart(retentionServeOptions)
	s.await("A's journal on B", func() bool { return s.hasFrame(1, young, 5) })
	s.stop()
	if planned, said := s.cl5Repair(0, young, 6, true); planned {
		_, err := os.Stat(s.framePath(0, "origin-v3", young, 6))
		t.Errorf("frame 6, which B had synced, was set aside (%v):\n%s", err, said)
	}
}

// Finding K2. What B lost of frame 5 is only its second half. The refusal names the mark, the mark
// refuses and names the repair, and the repair refuses since A has the frame: no journal of B is
// ever repaired, and B is no witness.
func TestRcl5K2_AShortJournalThatIsAlsoTorn(t *testing.T) {
	s, old, _ := cl5Short(t)
	later, n := s.cl5Next(1, 0)
	five, err := os.ReadFile(s.framePath(0, "replica-v3", old, 5))
	if err != nil {
		t.Fatal(err)
	}
	s.tear(1, old, 5, five, 150)
	planned, said := s.cl5Repair(1, later, n, false)
	cl5Refused(t, planned, said, "up to frame 4, and another disk has it up to frame 5")
	out, err := s.rcl5Way(1, old.Journal.String(), said)
	planned, repair := s.cl5Repair(1, old, 5, false)
	if err != nil && !planned {
		t.Errorf("the printed way: %v\n%s\nthe repair, which that names:\n%s", err, out, repair)
	}
}

// Finding K3. B's disk was set back to before the journal began: the journal is gone whole. The
// refusal prints a command that is no valid one.
func TestRcl5K3_AJournalThatIsGoneWhole(t *testing.T) {
	s, old, _ := cl5Short(t)
	later, n := s.cl5Next(1, 0)
	if err := os.RemoveAll(filepath.Dir(s.framePath(1, "origin-v3", old, 1))); err != nil {
		t.Fatal(err)
	}
	planned, said := s.cl5Repair(1, later, n, false)
	cl5Refused(t, planned, said, "up to frame 0, and another disk has it up to frame 5")
	if out, err := s.rcl5Way(1, old.Journal.String(), said); err != nil {
		t.Errorf("the printed way: %v\n%s", err, out)
	}
}

// Finding K4. The reply of a node in trouble fills the frame to its last bytes. The count of the marks that
// do not fit makes it too long, and then the whole reply is refused.
func TestRcl5K4_AFullReplyWithMarks(t *testing.T) {
	control := t.TempDir()
	stream := record.OriginStream{Cluster: uuidN(1), Volume: uuidN(2), Generation: uuidN(3), Configuration: uuidN(4), Epoch: 7, Origin: uuidN(5), Journal: uuidN(6)}
	dir := filepath.Join(control, "normal-journal", "replica-lost-v3"+strings.TrimPrefix(segment.OriginDirectory(stream), "origin-v3"))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "lost"), []byte("why"), 0o600); err != nil {
		t.Fatal(err)
	}
	full := admin.ReplicationLag{Enabled: true, Disconnected: []string{}, Entries: []admin.LagEntry{}}
	for n := 1; full.Fits(); n++ {
		full.Stopped = strings.Repeat("x", n)
	}
	full.Stopped = full.Stopped[1:]
	got, err := markedLag(control, func(context.Context) (admin.ReplicationLag, error) { return full, nil })(t.Context())
	if err != nil || !got.Fits() {
		t.Errorf("the hook's reply fits and this one does not: %v, %d marks, %d omitted", err, len(got.Marked), got.MarkedOmitted)
	}
}

// Finding K5. Somebody puts B's frame 5 back after the mark, against step 1 of the text. The mark
// still says that this disk lost data, but B without a copy of A's journal counts as a clean witness.
func TestRcl5K5_TheFrameIsPutBackBehindTheMark(t *testing.T) {
	s, old, _ := cl5Short(t)
	s.rcl5Mark(1, old, 4)
	young := s.writeEarlier(0, uuidN(207), 5)
	s.tear(0, young, 6, nextFrame(t, young, 6), 150)
	planned, said := s.cl5Repair(0, young, 6, false)
	cl5Refused(t, planned, said, "once noted a loss, a doubt or a mark" /* turned round on 2026-12-25: it said "has no copy of this journal" */)
	five, err := os.ReadFile(s.framePath(0, "replica-v3", old, 5))
	if err != nil {
		t.Fatal(err)
	}
	s.tear(1, old, 5, five, len(five))
	if planned, said := s.cl5Repair(0, young, 6, false); planned {
		t.Errorf("a marked witness without a copy counts:\n%s", said)
	}
}

// Finding K6. A binary before cl5 looks for nothing that the emergency tools leave, and its
// witness has the same format, so its silence reads as "found nothing". HFS_CL5_OLD is a homelabfs
// of ba69f72f; without it the field is taken out of this build's witness.
func TestRcl5K6_AWitnessOfAnOlderBinary(t *testing.T) {
	s, stream := rcl5Torn(t)
	rcl5Resync(t, s, 2, stream)
	planned, said := s.cl5Repair(1, stream, 6, false)
	cl5Refused(t, planned, said, "a copy that was resynced")

	clean, _ := s.witness(0, stream, 6)
	var raw []byte
	if old, _, _ := strings.Cut(os.Getenv("HFS_CL5_OLD"), ":"); old != "" { // the first, where other tests take a list
		// The disk as that binary's version leaves it: without the birth record (task cl5-traces), which it cannot read.
		if err := os.RemoveAll(filepath.Join(s.configs[2].ControlDir, "normal-journal", tornwitness.BirthTree)); err != nil {
			t.Fatal(err)
		}
		s.killed(2) // and without the note of the ends (S1), a name that it does not know
		out, err := exec.Command(old, append([]string{"journal-witness", "--config", configName(s.configs[2]), "--disposable-validation"}, s.ask(stream, 6)...)...).Output()
		if err != nil {
			t.Fatalf("%v %s", err, out)
		}
		raw = out
	} else {
		_, w := s.witness(2, stream, 6)
		w.Format, w.Disk.Emergency, w.Check = "homelabfs.journal-witness/4", nil, "" // what ba69f72f writes for this disk (the cure of K6 is format 5)
		plain, err := json.Marshal(w)
		if err != nil {
			t.Fatal(err)
		}
		w.Check = fmt.Sprintf("%x", sha256.Sum256(plain))
		if raw, err = json.Marshal(w); err != nil {
			t.Fatal(err)
		}
	}
	out, err := s.command(1, "journal-repair-tail", "--journal", stream.Journal.String(), "--witness", clean, "--witness", s.file(string(raw)))
	if err == nil {
		t.Errorf("the witness of the older binary counts:\n%s", out)
	}
}

// rcl5Torn: an earlier journal of B with five frames that all have, and half of frame 6.
func rcl5Torn(t *testing.T) (*catchUpCluster, record.OriginStream) {
	s := newCatchUpCluster(t)
	stream := s.writeEarlier(1, uuidN(201), 5)
	s.run(retentionServeOptions)
	s.converged(1, stream, 5)
	s.stop()
	s.tear(1, stream, 6, nextFrame(t, stream, 6), 150)
	return s, stream
}

// rcl5Resync lets the real tool resync daemon m's copy of stream, behind frame 3 of it. The tool
// knows the origin's tree alone, so the copy is moved there and back, as receiver's backend maps it.
func rcl5Resync(t *testing.T, s *catchUpCluster, m int, stream record.OriginStream) {
	t.Helper()
	for n := uint64(4); n <= 5; n++ { // the copy was behind the checkpoint
		if err := os.Remove(s.framePath(m, "replica-v3", stream, n)); err != nil {
			t.Fatal(err)
		}
	}
	there, here := filepath.Dir(s.framePath(m, "replica-v3", stream, 1)), filepath.Dir(s.framePath(m, "origin-v3", stream, 1))
	if err := os.MkdirAll(filepath.Dir(here), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(there, here); err != nil {
		t.Fatal(err)
	}
	disk := s.disk(m)
	src, err := segment.OpenRollingOriginSource(t.Context(), disk, stream, segment.OriginLimits{})
	if err != nil {
		t.Fatal(err)
	}
	done, err := src.InstallResync(t.Context(), segment.ResyncInstall{Through: 5, LastHash: record.Hash{4}, Checkpoint: record.Hash{5}, TempName: func() string { return "rcl5" },
		Policy: record.NormalRef{Stream: stream, Sequence: 2, Creator: record.Launch{Node: stream.Origin, Incarnation: uuidN(99)}, Kind: record.NormalReplicaPolicyKind, SHA256: record.Hash{6}}})
	if err != nil || !done {
		t.Fatal(done, err)
	}
	if err := errors.Join(disk.Close(), os.Rename(here, there), rcl5Prune(filepath.Dir(here))); err != nil {
		t.Fatal(err)
	}
}

// rcl5Prune removes dir and its parents while they are empty.
func rcl5Prune(dir string) error {
	for {
		entries, err := os.ReadDir(dir)
		if err != nil || len(entries) > 0 {
			return err
		}
		if err := os.Remove(dir); err != nil {
			return err
		}
		dir = filepath.Dir(dir)
	}
}

// The real tools: a copy that InstallResync changed, and whole and half frames that
// QuarantineOriginSuffix moved, also cut off between two frames. Each disk is refused with
// its reason, as the origin's and as a witness's.
func TestRcl5TheRealTools(t *testing.T) {
	t.Run("resync", func(t *testing.T) {
		s, stream := rcl5Torn(t)
		rcl5Resync(t, s, 0, stream)
		planned, said := s.cl5Repair(1, stream, 6, false)
		cl5Refused(t, planned, said, "a copy that was resynced", s.configs[0].NodeID)
	})
	for _, dies := range []bool{false, true} {
		for _, own := range []bool{true, false} {
			t.Run(fmt.Sprintf("set aside own %v dies %v", own, dies), func(t *testing.T) {
				s, stream := rcl5Torn(t)
				m, target := 0, s.writeEarlier(0, uuidN(205), 5)
				if own {
					m, target = 1, s.writeEarlier(1, uuidN(206), 5)
				}
				if planned, said := s.cl5Repair(1, stream, 6, false); !planned {
					t.Fatal(said)
				}
				disk := s.disk(m)
				local, err := segment.ReadOriginLocal(t.Context(), disk, target, segment.OriginLimits{})
				if err != nil {
					t.Fatal(err)
				}
				q := segment.SuffixQuarantine{From: 4, Authorize: func(context.Context, []record.NormalRef, *record.TornTail) error { return nil }}
				for _, raw := range local.Frames[3:] {
					ref, err := record.NormalReference(raw)
					if err != nil {
						t.Fatal(err)
					}
					q.Frames = append(q.Frames, ref)
				}
				var backend segment.Backend = disk
				if dies {
					backend = &rcl5Dies{Backend: disk, renames: 1}
				}
				if _, err := segment.QuarantineOriginSuffix(t.Context(), backend, target, q); (err != nil) != dies {
					t.Fatal(err)
				}
				if err := disk.Close(); err != nil {
					t.Fatal(err)
				}
				planned, said := s.cl5Repair(1, stream, 6, false)
				cl5Refused(t, planned, said, "journal "+tornwitness.StreamText(target)+": frames of this journal that an emergency tool set aside", "node "+s.configs[m].NodeID)
			})
		}
	}
}

type rcl5Dies struct {
	segment.Backend
	renames int
}

func (d *rcl5Dies) Rename(ctx context.Context, from, to string) error {
	if d.renames--; d.renames < 0 {
		return errors.New("the power is gone")
	}
	return d.Backend.Rename(ctx, from, to)
}

// Links in the places that cl5 reads and writes. Nothing outside is read as an answer or
// written, and the status says what it did not read.
func TestRcl5LinksOutOfTheDirectory(t *testing.T) {
	s, old, ofA := cl5Short(t)
	root := filepath.Join(s.configs[1].ControlDir, "normal-journal")
	outside := t.TempDir()
	lost := filepath.Join(root, "replica-lost-v3")
	if err := os.Symlink(outside, lost); err != nil {
		t.Fatal(err)
	}
	if out, err := s.cl5Mark(old, "4"); err == nil {
		t.Errorf("a mark through a link: %s", out)
	}
	if entries, err := os.ReadDir(outside); err != nil || len(entries) != 0 {
		t.Errorf("written outside: %v %v", entries, err)
	}
	if marks, err := journalMarks(root); err == nil || len(marks) != 0 {
		t.Errorf("the status: %v, %v", marks, err)
	}
	if err := os.Remove(lost); err != nil {
		t.Fatal(err)
	}

	s.rcl5Mark(1, old, 4)
	mark := filepath.Join(filepath.Dir(s.framePath(1, "replica-lost-v3", old, 1)), "short")
	if err := os.Rename(mark, filepath.Join(outside, "short")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, "short"), mark); err != nil {
		t.Fatal(err)
	}
	if marks, err := journalMarks(root); err == nil || slices.ContainsFunc(marks, func(m admin.MarkedJournal) bool { return m.Mark == "short" }) {
		t.Errorf("the status follows a link: %v, %v", marks, err)
	}
	s.tear(0, ofA, 6, nextFrame(t, ofA, 6), 150)
	if out, err := s.command(1, "journal-witness", s.ask(ofA, 6)...); err == nil {
		t.Errorf("a witness of a disk whose mark is a link: %s", out)
	}
	if err := os.Remove(mark); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "origin-v3", "divergent-evidence")); err != nil {
		t.Fatal(err)
	}
	if out, err := s.command(1, "journal-witness", s.ask(ofA, 6)...); err == nil {
		t.Errorf("a witness of a disk whose evidence is a link: %s", out)
	}
}

// A and B both lost the end of an own journal and are each other's witness, and C is whole. Each
// refusal names its node. With both marks neither is a witness for the other's journals (the cure of K1; before
// it, journals that began later were repaired in both directions): no journal of theirs is repaired, and C's
// neither.
func TestRcl5TwoShortNodes(t *testing.T) {
	s, old, ofA := cl5Short(t)
	if err := os.Remove(s.framePath(0, "origin-v3", ofA, 5)); err != nil {
		t.Fatal(err)
	}
	s.rcl5Mark(1, old, 4)
	later, n := s.cl5Next(1, 0)
	planned, said := s.cl5Repair(1, later, n, false)
	cl5Refused(t, planned, said, "node "+s.configs[0].NodeID+" has its own journal "+ofA.Journal.String())
	if out, err := s.rcl5Way(0, ofA.Journal.String(), said); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	planned, said = s.cl5Repair(1, later, n, false) // A's copy of it has a note now
	cl5Refused(t, planned, said, "once lost frames")
	for _, m := range []int{1, 0, 2} {
		stream, n := s.cl5Next(m, (m+1)%3)
		planned, said := s.cl5Repair(m, stream, n, false)
		cl5Refused(t, planned, said, "once noted a loss, a doubt or a mark", "There is no way out" /* turned round on 2026-12-25: it said "A marked disk is no witness for a journal of another node" */)
	}
}

// Marks that are wrong or come at a wrong time: another whole journal of B, a second mark behind a second
// loss, one with the daemon running. None of them opens the journal that is short.
func TestRcl5WrongMarks(t *testing.T) {
	s, old, _ := cl5Short(t)
	whole := s.writeEarlier(1, uuidN(204), 3)
	s.rcl5Mark(1, whole, 3)
	later, n := s.cl5Next(1, 0)
	planned, said := s.cl5Repair(1, later, n, false)
	cl5Refused(t, planned, said, "has its own journal "+old.Journal.String()+" up to frame 4")

	s.rcl5Mark(1, old, 4)
	for _, frame := range []uint64{4, 3} {
		if err := os.Remove(s.framePath(1, "origin-v3", old, frame)); err != nil {
			t.Fatal(err)
		}
	}
	later, n = s.cl5Next(1, 0)
	planned, said = s.cl5Repair(1, later, n, false)
	cl5Refused(t, planned, said, "it lost more since")
	if out, err := s.rcl5Way(1, old.Journal.String(), said); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	planned, said = s.cl5Repair(1, later, n, false) // it was there at the second mark
	cl5Refused(t, planned, said, "once lost frames")

	s.restart(retentionServeOptions)
	if out, err := s.cl5Mark(old, "2"); err == nil || !strings.Contains(err.Error(), "replication runs on this node") {
		t.Fatalf("a mark on a running node: %v\n%s", err, out)
	}
	s.stop()
}

// Finding K7. The status is read while a daemon writes the notes with the real writer, a temporary
// file and a rename. What a cut write left counts as one more journal.
func TestRcl5K7_TheStatusWhileNotesAreWritten(t *testing.T) {
	root := t.TempDir()
	disk, err := vfs.NewOS(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = disk.Close() }()
	stream := record.OriginStream{Cluster: uuidN(1), Volume: uuidN(2), Generation: uuidN(3), Configuration: uuidN(4), Epoch: 7, Origin: uuidN(5), Journal: uuidN(6)}
	dir := "replica-lost-v3" + strings.TrimPrefix(segment.OriginDirectory(stream), "origin-v3")
	if err := os.MkdirAll(filepath.Join(root, dir), 0o700); err != nil {
		t.Fatal(err)
	}
	var stop atomic.Bool
	done := make(chan error, 1)
	go func() {
		var err error
		for n := 0; !stop.Load() && err == nil; n++ {
			err = vfs.PublishFile(context.Background(), disk, fmt.Sprintf("%s/tmp-%d", dir, n), dir+"/lost", []byte("why"), nil)
		}
		done <- err
	}()
	twice, unread := 0, 0
	var said error
	for range 3000 {
		marks, err := journalMarks(root)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			t.Error(err)
		} else if err != nil {
			unread, said = unread+1, err
		}
		if len(marks) > 1 {
			twice++
		}
	}
	stop.Store(true)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	t.Logf("of 3000 replies %d count the one journal twice and %d say that something was not read (%v)", twice, unread, said)
	if err := os.WriteFile(filepath.Join(root, dir, "tmp-of-a-cut-write"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if marks, err := journalMarks(root); len(marks) != 1 {
		t.Errorf("one journal is listed %d times: %+v %v", len(marks), marks, err)
	}
}

// Finding K7 too. A directory that cannot be read, or that goes away, ends the whole list: the marks behind it are
// not shown and not counted. Only a user that is not root sees it.
func TestRcl5K7_OneUnreadableDirectory(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads every directory")
	}
	s, old, _ := cl5Short(t)
	s.rcl5Mark(1, old, 4)
	root := filepath.Join(s.configs[1].ControlDir, "normal-journal")
	all, err := journalMarks(root)
	if err != nil || len(all) < 3 {
		t.Fatal(all, err)
	}
	closed := filepath.Join(root, "replica-lost-v3", "00000000-0000-4000-8000-000000000000")
	if err := os.Mkdir(closed, 0); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chmod(closed, 0o700) }()
	left, err := journalMarks(root)
	t.Logf("%d of %d marks beside the closed directory: %v", len(left), len(all), err)
	if err == nil || len(left) != len(all) {
		t.Errorf("%d of %d marks", len(left), len(all))
	}
}

// A mark file that names another journal than its directory does: the command refuses the disk, and the
// status shows it as this journal's mark.
func TestRcl5K7_AMarkOfAnotherJournal(t *testing.T) {
	s, old, ofA := cl5Short(t)
	s.rcl5Mark(1, old, 4)
	name := filepath.Join(filepath.Dir(s.framePath(1, "replica-lost-v3", old, 1)), "short")
	raw, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	var m tornwitness.ShortMark
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	m.Journal = tornwitness.StreamText(ofA)
	if raw, err = m.Encode(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(name, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	s.tear(0, ofA, 6, nextFrame(t, ofA, 6), 150)
	if out, err := s.command(1, "journal-witness", s.ask(ofA, 6)...); err == nil {
		t.Fatalf("a witness: %s", out)
	}
	marks, err := journalMarks(filepath.Join(s.configs[1].ControlDir, "normal-journal"))
	if err == nil && slices.ContainsFunc(marks, func(m admin.MarkedJournal) bool { return m.Mark == "short" }) {
		t.Error("the status shows a mark that the command does not take")
	}
}
