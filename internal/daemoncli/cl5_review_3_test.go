package daemoncli

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/replication/receiver"
)

// Third look at cl5, the cure of L1 to L3 in 56af2482 (REVIEW-cl5.md on cl5-review-1, part 3).
// TestRcl5cM<N>_* are findings and red until settled; the others are guards. A is daemon 0, B 1 and C 2.

// rcl5NotesOnly is a disk on which receiver.MarkLost ends after the notes, as a daemon's noteAll does:
// the name of the mark is refused.
type rcl5NotesOnly struct{ segment.Backend }

var errRcl5NoMark = errors.New("a daemon makes no mark")

func (n rcl5NotesOnly) Rename(ctx context.Context, from, to string) error {
	if filepath.Base(to) == "short" {
		return errRcl5NoMark
	}
	return n.Backend.Rename(ctx, from, to)
}

// rcl5Note writes what the daemon of m writes when stream lost confirmed frames, with the daemon's own code. The
// power goes at the change number left+1, never if left < 0. whole: every journal has its note.
func (s *catchUpCluster) rcl5Note(m int, stream record.OriginStream, left int) (whole bool) {
	s.t.Helper()
	disk := s.disk(m)
	var backend segment.Backend = disk
	if left >= 0 {
		backend = &rcl5Cut{Backend: disk, left: left}
	}
	_, err := receiver.MarkLost(s.t.Context(), rcl5NotesOnly{backend}, stream, "This disk lost confirmed frames.\n", nil)
	if !errors.Is(err, errRcl5NoMark) && !errors.Is(err, errRcl5Power) {
		s.t.Fatal(err)
	}
	if err := disk.Close(); err != nil {
		s.t.Fatal(err)
	}
	// What the refused name left, and a real daemon does not: the temporary file of the mark.
	if errors.Is(err, errRcl5NoMark) {
		dir := filepath.Dir(s.framePath(m, "replica-lost-v3", stream, 1))
		entries, err := os.ReadDir(dir)
		if err != nil {
			s.t.Fatal(err)
		}
		for _, e := range entries {
			if e.Name() != "lost" {
				if err := os.Remove(filepath.Join(dir, e.Name())); err != nil {
					s.t.Fatal(err)
				}
			}
		}
		return true
	}
	return false
}

// rcl5Naming begins a journal of daemon m: one frame, and one more for each of names, which says that m
// has its first frame.
func (s *catchUpCluster) rcl5Naming(m int, journal record.UUID, names ...record.OriginStream) record.OriginStream {
	s.t.Helper()
	disk := s.disk(m)
	defer func() { _ = disk.Close() }()
	stream := s.stream(m, journal)
	j, err := normalnode.NewSharedJournals(disk, retentionServeOptions.journals).Journal(s.t.Context(), stream)
	if err != nil {
		s.t.Fatal(err)
	}
	if err := appendFrame(s.t.Context(), j, uuidN(99)); err != nil {
		s.t.Fatal(err)
	}
	for i, name := range names {
		raw, err := record.EncodeNormal(record.NormalRecord{Stream: stream, Sequence: uint64(i) + 2, Operation: uuidN(byte(110 + i)), Creator: record.Launch{Node: stream.Origin, Incarnation: uuidN(99)},
			Payload: record.NormalFrontier{Stream: name, Received: 1, Durable: 1}})
		if err != nil {
			s.t.Fatal(err)
		}
		if _, err := j.Append(s.t.Context(), raw); err != nil {
			s.t.Fatal(err)
		}
	}
	return stream
}

// rcl5Copy gives daemon to the frames 1 to n of stream, a journal of daemon from.
func (s *catchUpCluster) rcl5Copy(from, to int, stream record.OriginStream, n uint64) {
	s.t.Helper()
	for i := uint64(1); i <= n; i++ {
		raw, err := os.ReadFile(s.framePath(from, "origin-v3", stream, i))
		target := s.framePath(to, "replica-v3", stream, i)
		if err := errors.Join(err, os.MkdirAll(filepath.Dir(target), 0o700), os.WriteFile(target, raw, 0o600)); err != nil {
			s.t.Fatal(err)
		}
	}
}

// rcl5Noted is a history in which the daemons see losses and note them. Every loss leaves a trace: the last
// frame of a copy of an old journal, which all nodes confirmed. Notes stay.
type rcl5Noted struct {
	*rcl5World
	cutNotes, notes int
}

// start: each node, in some order, begins a journal: a frame, a frame each about a journal of the two others, and half
// of a fourth. A journal it names can be the newest of its node, also of this start, or the old one.
func (w *rcl5Noted) start() {
	reaches := w.r.IntN(8)
	order := w.r.Perm(3)
	if w.r.IntN(4) > 0 { // mostly B, which has most of the losses, begins first, so that the others can name its journal
		order = []int{1, 0, 2}
	}
	for _, m := range order {
		var names []record.OriginStream
		for x := range 3 {
			if x == m {
				continue
			}
			name := w.own[x][len(w.own[x])-1]
			if w.r.IntN(4) == 0 {
				name = w.own[x][0]
			}
			w.sendOne(x, m, name, 1)
			names = append(names, name)
		}
		w.next++
		stream := w.s.rcl5Naming(m, uuidN(w.next), names...)
		w.own[m] = append(w.own[m], stream)
		w.synced[m][stream.Journal], w.told[stream.Journal] = 3, 3
		w.s.tear(m, stream, 4, nextFrame(w.t, stream, 4), 150)
		if m == reaches { // its fourth frame reached another node, and a client was told
			to := (m + 1 + w.r.IntN(2)) % 3
			if w.trace(to) {
				continue
			}
			w.sendOne(m, to, stream, 3)
			if err := os.WriteFile(w.s.framePath(to, "replica-v3", stream, 4), nextFrame(w.t, stream, 4), 0o600); err != nil {
				w.t.Fatal(err)
			}
			w.synced[to][stream.Journal], w.told[stream.Journal] = 4, 4
		}
	}
}

func (w *rcl5Noted) sendOne(from, to int, stream record.OriginStream, n uint64) {
	for i := uint64(1); i <= n; i++ {
		if _, err := os.Stat(w.s.framePath(to, "replica-v3", stream, i)); err != nil {
			w.s.rcl5Copy(from, to, stream, n)
			break
		}
	}
	w.synced[to][stream.Journal] = max(w.synced[to][stream.Journal], n)
}

// trace reports whether m's disk shows a loss.
func (w *rcl5Noted) trace(m int) bool {
	for x := range 3 {
		if x != m && !w.s.hasFrame(m, w.own[x][0], 5) {
			return true
		}
	}
	return false
}

// lose: m loses frame 5 of its copy of an old journal, and most copies of younger ones with their directories.
func (w *rcl5Noted) lose(m int) {
	x := (m + 1 + w.r.IntN(2)) % 3
	w.remove(w.s.framePath(m, "replica-v3", w.own[x][0], 5))
	for x := range 3 {
		for _, stream := range w.own[x][1:] {
			if x != m && w.r.IntN(4) > 0 {
				w.remove(filepath.Dir(w.s.framePath(m, "replica-v3", stream, 1)))
			}
		}
	}
}

// catchUp: the daemons run for a while. A node with the trace of a loss notes it, and only then its short copy gets
// frames. It can die in the notes, before a copy gets any; and other copies can come back first, or while
// the notes fail.
func (w *rcl5Noted) catchUp() {
	for to := range 3 {
		short, dead := w.trace(to), false
		if short {
			lost := w.own[(to+1)%3][0]
			switch w.r.IntN(5) {
			case 0:
				w.cutNotes++
				dead = !w.s.rcl5Note(to, lost, w.r.IntN(24))
			case 1: // the notes failed: the short copy is closed, the others are not
				if w.s.rcl5Note(to, lost, w.r.IntN(24)) {
					short = false
				}
				w.cutNotes++
			case 2: // it dies before it opens the short copy
			default:
				short = !w.s.rcl5Note(to, lost, -1)
				w.notes++
			}
		}
		for from := range 3 {
			if from == to || dead || w.r.IntN(8) == 0 {
				continue
			}
			for i, stream := range w.own[from] {
				if i > 0 || !short {
					w.send(from, to, stream)
				}
			}
		}
	}
}

// rcl5Seeds is the number of histories in each of the four parts: few in the quick set, which gives all changed tests of this
// package 280 s, and 8, as in the reviews, with HFS_CL5_LONG=1.
func rcl5Seeds() uint64 {
	if os.Getenv("HFS_CL5_LONG") != "" {
		return 8
	}
	return 3
}

// Random histories of three nodes with losses that the daemons note: on one node or on two, once or twice, with
// notes, marks and repairs that are cut off, copies made again before and after the notes, and frames that name an
// old or a new journal of the others. No plan sets aside what another node had synced or a client was told.
func TestRcl5cNotedHistories(t *testing.T) {
	var proved atomic.Int64
	t.Run("parts", func(t *testing.T) {
		for part := range uint64(4) {
			t.Run(fmt.Sprint(part), func(t *testing.T) {
				t.Parallel()
				proved.Add(int64(rcl5NotedHistories(t, part, rcl5Seeds())))
			})
		}
	})
	// Turned round on 2026-12-25: such plans had to be among them, each with a proof. Now there is none.
	if proved.Load() != 0 {
		t.Errorf("%d plans were made with the word of a disk that noted a loss", proved.Load())
	}
}

func rcl5NotedHistories(t *testing.T, part, seeds uint64) (proved int) {
	s := newCatchUpCluster(t)
	var old [3]record.OriginStream
	for m := range 3 {
		old[m] = s.writeEarlier(m, uuidN(byte(210+m)), 5)
	}
	s.run(retentionServeOptions)
	for m := range 3 {
		s.converged(m, old[m], 5)
	}
	s.stop()
	kept := t.TempDir()
	root := func(m int) string { return filepath.Join(s.configs[m].ControlDir, "normal-journal") }
	for m := range 3 {
		if err := cl5CopyTree(root(m), filepath.Join(kept, fmt.Sprint(m))); err != nil {
			t.Fatal(err)
		}
	}
	steps, plans, notes, cutNotes, cutRepairs := 0, 0, 0, 0, 0
	for seed := range seeds {
		w := &rcl5Noted{rcl5World: &rcl5World{t: t, s: s, r: rand.New(rand.NewPCG(seed, 50+part)), told: map[record.UUID]uint64{}, next: 100}}
		for m := range 3 {
			w.own[m] = []record.OriginStream{old[m]}
			w.synced[m] = map[record.UUID]uint64{}
			for x := range 3 {
				w.synced[m][old[x].Journal], w.told[old[x].Journal] = 5, 5
			}
			entries, err := os.ReadDir(root(m))
			if err != nil {
				t.Fatal(err)
			}
			for _, e := range entries {
				w.remove(filepath.Join(root(m), e.Name()))
			}
			if err := cl5CopyTree(filepath.Join(kept, fmt.Sprint(m)), root(m)); err != nil {
				t.Fatal(err)
			}
		}
		history := []string{"start", "loss", "catch up", "catch up", "start", "catch up", "cut repair", "repair"}
		for range w.r.IntN(3) {
			at := w.r.IntN(len(history) - 1)
			history[at], history[at+1] = history[at+1], history[at]
		}
		for range w.r.IntN(3) {
			more := []string{"start", "loss", "loss", "catch up", "catch up", "mark"}
			history = slices.Insert(history, w.r.IntN(len(history)+1), more[w.r.IntN(len(more))])
		}
		for _, step := range history {
			m := 1
			if seed%3 == 0 { // two nodes with losses
				m = w.r.IntN(2)
			}
			w.log = append(w.log, step)
			switch step {
			case "start":
				w.start()
			case "loss":
				w.log[len(w.log)-1] = fmt.Sprintf("loss %c", 'A'+m)
				w.lose(m)
			case "mark":
				w.log[len(w.log)-1] = fmt.Sprintf("mark %c", 'A'+m)
				w.mark(m, w.r.IntN(2) == 0)
			case "catch up":
				w.catchUp()
			case "repair":
				w.ask(1)
			case "cut repair":
				w.ask(2)
			}
			w.ask(0)
			steps++
			if t.Failed() {
				return proved
			}
		}
		plans += w.planned[0] + w.planned[1] + w.planned[2]
		proved, notes, cutNotes, cutRepairs = proved+w.proved, notes+w.notes, cutNotes+w.cutNotes, cutRepairs+w.cutRepairs
	}
	t.Logf("%d steps; %d plans, %d of them with the word of a disk that noted a loss; %d times whole notes, %d times cut or failed; %d repairs cut off", steps, plans, proved, notes, cutNotes, cutRepairs)
	if notes == 0 || cutNotes == 0 && os.Getenv("HFS_CL5_LONG") != "" {
		t.Error("this shows little")
	}
	return proved
}

// rcl5OldName: B had synced frame 6 of A's journal, whose frame 2 names B's journal of that time, and A's disk has half of
// it. B's disk loses the copy with its directory.
func rcl5OldName(t *testing.T) (s *catchUpCluster, ofB, ofA record.OriginStream) {
	s = newCatchUpCluster(t)
	ofB = s.writeEarlier(1, uuidN(203), 5)
	s.run(retentionServeOptions)
	s.converged(1, ofB, 5)
	s.stop()
	ofA = s.rcl5Naming(0, uuidN(207), ofB, ofB, ofB, ofB)
	s.tear(0, ofA, 6, nextFrame(t, ofA, 6), 150)
	return s, ofB, ofA
}

// Finding M1. The proof takes a journal of B without a note for one that began after the loss. The notes are written
// one after the other, B's own journals last, and nothing says how many there should be. A daemon that
// cannot read its closure store notes all journals in doubt (NoteDoubt). It is killed between two notes; the
// next start reads the store, sees no loss and writes no more. B's old journal has no note then. A's frame 2 names
// it, the plan prints that it "began after that", and frame 6, which B had synced, is set aside.
func TestRcl5cM1_TheNotesWereCutOff(t *testing.T) {
	s, ofB, ofA := rcl5OldName(t)
	root := filepath.Join(s.configs[1].ControlDir, "normal-journal")
	kept := t.TempDir()
	if err := cl5CopyTree(root, kept); err != nil {
		t.Fatal(err)
	}
	wrong, cuts := []int(nil), 0
	for left := 0; ; left++ {
		if err := errors.Join(os.RemoveAll(root), cl5CopyTree(kept, root)); err != nil {
			t.Fatal(err)
		}
		whole := s.rcl5Note(1, s.own(2), left)
		s.rcl5Copy(0, 1, ofA, 5) // the next start: A's journal comes again
		planned, said := s.cl5Repair(0, ofA, 6, false)
		_, err := os.Stat(filepath.Join(filepath.Dir(s.framePath(1, "replica-lost-v3", ofB, 1)), "lost"))
		if _, w := s.witness(1, ofA, 6); planned && w.Disk.Trace != "" {
			if wrong = append(wrong, left); len(wrong) == 1 {
				t.Errorf("cut at change %d, and B's old journal has no note (%v): frame 6, which B had synced, is set aside:\n%s", left, err, said)
			}
		}
		if whole {
			cl5Refused(t, planned, said, "")
			break
		}
		cuts++
	}
	t.Logf("%d of %d places of the cut give a wrong proof: %v", len(wrong), cuts, wrong)
}

// Finding M1 too: one note is gone, of B's own journal. All the others are there and say that B lost data.
func TestRcl5cM1_OneNoteIsGone(t *testing.T) {
	s, ofB, ofA := rcl5OldName(t)
	s.rcl5Note(1, ofB, -1)
	s.rcl5Copy(0, 1, ofA, 5)
	planned, said := s.cl5Repair(0, ofA, 6, false)
	cl5Refused(t, planned, said, "noted a loss")
	if err := os.RemoveAll(filepath.Dir(s.framePath(1, "replica-lost-v3", ofB, 1))); err != nil {
		t.Fatal(err)
	}
	if planned, said := s.cl5Repair(0, ofA, 6, false); planned {
		t.Errorf("frame 6, which B had synced, is set aside:\n%s", said)
	}
}

// Finding M2. B lost nothing and has no note. A's frame 2 names a journal of B, as frames of a daemon do, and the plan says that B "noted a loss (0 journals)".
func TestRcl5cM2_AHealthyDiskIsSaidToHaveNotedALoss(t *testing.T) {
	s, _, ofA := rcl5OldName(t)
	s.rcl5Copy(0, 1, ofA, 5)
	planned, said := s.cl5Repair(0, ofA, 6, false)
	if _, w := s.witness(1, ofA, 6); !planned || w.Disk.Trace != "" {
		t.Fatalf("trace %q: %s", w.Disk.Trace, said)
	}
	if at := strings.Index(said, "it noted a loss"); at >= 0 {
		t.Errorf("%.200s", said[at:])
	}
}

// Notes that are torn: empty, half, bytes of anything, or only the temporary file. Each still counts, for the disk and for
// the journal that it stands for.
func TestRcl5cTornNotes(t *testing.T) {
	s, ofB, ofA := rcl5OldName(t)
	s.rcl5Note(1, ofB, -1)
	s.rcl5Copy(0, 1, ofA, 5)
	note := filepath.Join(filepath.Dir(s.framePath(1, "replica-lost-v3", ofB, 1)), "lost")
	for _, c := range []struct { // in this order: the last one takes the file away
		name string
		do   func() error
	}{
		{"empty", func() error { return os.Truncate(note, 0) }},
		{"zeros", func() error { return os.WriteFile(note, make([]byte, 40), 0o600) }},
		{"tmp only", func() error { return os.Rename(note, filepath.Join(filepath.Dir(note), "tmp-0123")) }},
	} {
		if err := c.do(); err != nil {
			t.Fatal(err)
		}
		if planned, said := s.cl5Repair(0, ofA, 6, false); planned {
			t.Errorf("%s:\n%s", c.name, said)
		}
	}
	dir := filepath.Join(s.configs[1].ControlDir, "normal-journal", "replica-lost-v3")
	if os.Geteuid() == 0 {
		return
	}
	if err := os.Chmod(dir, 0); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chmod(dir, 0o700) }()
	if out, err := s.command(1, "journal-witness", s.ask(ofA, 6)...); err == nil {
		t.Errorf("a witness of a disk whose notes cannot be read: %s", out)
	}
}

// The notes and the disks of builds before the cure: HFS_CL5_OLD names homelabfs binaries of them, with a colon between.
// On A, on B and on both sides but for both old, nobody takes B's word.
func TestRcl5cOlderBuilds(t *testing.T) {
	if os.Getenv("HFS_CL5_OLD") == "" {
		t.Skip("HFS_CL5_OLD names no binary")
	}
	s, ofB, ofA := rcl5OldName(t)
	s.killed() // as an older build leaves a disk: it writes no note of the ends, and refuses a control directory with one
	s.rcl5Note(1, ofB, -1)
	s.rcl5Copy(0, 1, ofA, 5)
	clean, _ := s.witness(2, ofA, 6)
	mine, _ := s.witness(1, ofA, 6)
	run := func(binary string, m int, name string, args ...string) (string, error) {
		out, err := exec.Command(binary, append([]string{name, "--config", configName(s.configs[m]), "--disposable-validation"}, args...)...).CombinedOutput()
		return string(out), err
	}
	for i, binary := range strings.Split(os.Getenv("HFS_CL5_OLD"), ":") {
		// Since the cure of M1 the notes end with the list noted-own, which a build before it does not know: it
		// gives no witness of such a disk, by that name. One that it does give is refused for its format, as before.
		old, err := run(binary, 1, "journal-witness", s.ask(ofA, 6)...)
		// Since cl5-traces the same goes for the birth record that every disk of these tests has.
		if err != nil && !strings.Contains(old, "replica-lost-v3/noted-own") && !strings.Contains(old, "birth-v1: a directory that this version does not know") {
			t.Fatalf("%v %s", err, old)
		}
		if err == nil {
			out, err := s.command(0, "journal-repair-tail", "--journal", ofA.Journal.String(), "--witness", s.file(old), "--witness", clean)
			if err == nil {
				t.Errorf("binary %d on B:\n%s", i, out)
			}
			old = fmt.Sprint(err)
		}
		t.Logf("binary %d on B: %.300s", i, old)
		said, err := run(binary, 0, "journal-repair-tail", "--journal", ofA.Journal.String(), "--witness", mine, "--witness", clean)
		if err == nil {
			t.Errorf("binary %d on A:\n%s", i, said)
		}
		t.Logf("binary %d on A: %.300s", i, said)
	}
}

// rcl5Names reports whether a frame in m's copy of stream says that its writer has frames of name.
func (s *catchUpCluster) rcl5Names(m int, stream, name record.OriginStream) bool {
	for n := uint64(1); s.hasFrame(m, stream, n); n++ {
		raw, err := os.ReadFile(s.framePath(m, "replica-v3", stream, n))
		if err != nil {
			continue
		}
		if r, err := record.DecodeNormal(raw); err == nil {
			if f, ok := r.Payload.(record.NormalFrontier); ok && f.Stream == name {
				return true
			}
		}
	}
	return false
}

// Right repairs. Nodes that lost nothing repair as before, also with a node that is new and has nothing. After a noted loss of
// B, the frames that the real daemons write are the proof for A's later journals.
func TestRcl5cRightRepairs(t *testing.T) {
	t.Run("nothing was lost", func(t *testing.T) {
		s := newCatchUpCluster(t)
		first := s.writeEarlier(2, uuidN(202), 5)
		s.run(retentionServeOptions)
		s.converged(2, first, 5)
		s.stop()
		for m := range 3 {
			stream, n := s.cl5Next(m, (m+1)%3)
			if planned, said := s.cl5Repair(m, stream, n, true); !planned {
				t.Errorf("%c: %s", 'A'+m, said)
			}
		}
	})
	t.Run("two nodes are new", func(t *testing.T) {
		s := newCatchUpCluster(t)
		stream := s.writeEarlier(0, uuidN(201), 5)
		for _, m := range []int{1, 2} {
			s.writeEarlier(m, uuidN(byte(202+m)), 1)
		}
		s.tear(0, stream, 6, nextFrame(t, stream, 6), 150)
		if planned, said := s.cl5Repair(0, stream, 6, true); !planned {
			t.Error(said)
		}
	})
	t.Run("after a noted loss", func(t *testing.T) {
		s := newCatchUpCluster(t)
		ofC := s.writeEarlier(2, uuidN(202), 5)
		s.run(retentionServeOptions)
		s.converged(2, ofC, 5)
		s.stop()
		s.drop(1, ofC, 5)
		for round := range 4 {
			s.restart(retentionServeOptions)
			var streams [3]record.OriginStream
			for m := range 3 {
				streams[m] = s.own(m)
				s.append(m, 1)
			}
			for m := range 3 {
				for x := range 3 {
					if x != m {
						s.await("the copies", func() bool { return s.hasFrame(x, streams[m], 1) })
					}
				}
			}
			for m := range 3 {
				s.append(m, 1)
			}
			// A writes its word about B's journal when it confirms frames of it, not with each. It can stay away: then A's
			// journal has no proof, and is refused.
			more := 0
			for deadline := time.Now().Add(10 * time.Second); !s.rcl5Names(1, streams[0], streams[1]) && time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
				if more < 40 {
					s.append(1, 1)
					s.append(0, 1)
					more++
				}
			}
			s.stop()
			proof := s.rcl5Names(1, streams[0], streams[1])
			t.Logf("round %d: A's word about B's journal is on B: %v, after %d more frames", round, proof, more)
			for m := range 3 {
				last := s.lastFrame(m, streams[m])
				s.tear(m, streams[m], last+1, nextFrame(t, streams[m], last+1), 150)
				planned, said := s.cl5Repair(m, streams[m], last+1, false)
				// Turned round on 2026-12-25 (docs/spec/Checkpoints-W3-noted-disks.md): B's own journal after its loss was
				// repaired, and A's journal with a proof on B. Now B has the trace from its loss on, and no journal of
				// the cluster is repaired while B is asked.
				_, w := s.witness(1, streams[0], last+1)
				if round > 0 && w.Disk.Trace == "" {
					t.Errorf("round %d: B's disk has no trace of its loss", round)
				}
				if w.Disk.Trace != "" && (planned || !strings.Contains(said, "noted a loss")) {
					t.Errorf("round %d, %c's journal: B has the trace of a loss: planned %v, %s", round, 'A'+m, planned, said)
				}
				if w.Disk.Trace == "" && !planned {
					t.Errorf("round %d, %c's journal on a cluster without a trace: %s", round, 'A'+m, said)
				}
				t.Logf("round %d, %c's journal, %d frames: planned %v; B's trace: %q; A's word about B's journal is on B: %v", round, 'A'+m, last, planned, w.Disk.Trace, proof)
				if err := os.Remove(s.framePath(m, "origin-v3", streams[m], last+1)); err != nil {
					t.Fatal(err)
				}
			}
		}
	})
}

// L3 to the letter, for each kind of damage: the refusal says what to do, and doing it leads out.
func TestRcl5cL3ToTheLetter(t *testing.T) { rcl5DamagedMark(t, false) }

// Finding M3. The same for the mark of a journal that is gone whole. Its last whole frame is 0, and the command that is
// printed is no valid one with that: it lacks --stream NAME.
func TestRcl5cM3_ADamagedMarkOfAJournalThatIsGone(t *testing.T) { rcl5DamagedMark(t, true) }

func rcl5DamagedMark(t *testing.T, gone bool) {
	for name, damage := range map[string]func(mark string) error{
		"half":  func(mark string) error { return os.Truncate(mark, 30) },
		"empty": func(mark string) error { return os.Truncate(mark, 0) },
		"a later one": func(mark string) error {
			raw, err := os.ReadFile(mark)
			return errors.Join(err, os.WriteFile(mark, []byte(strings.Replace(string(raw), "journal-short/1", "journal-short/2", 1)), 0o600))
		},
	} {
		t.Run(name, func(t *testing.T) {
			s, old, ofA := cl5Short(t)
			later, n := s.cl5Next(1, 0)
			if gone {
				if err := os.RemoveAll(filepath.Dir(s.framePath(1, "origin-v3", old, 1))); err != nil {
					t.Fatal(err)
				}
			}
			_, said := s.cl5Repair(1, later, n, false)
			if out, err := s.rcl5Way(1, old.Journal.String(), said); err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
			mark := filepath.Join(filepath.Dir(s.framePath(1, "replica-lost-v3", old, 1)), "short")
			if err := damage(mark); err != nil {
				t.Fatal(err)
			}
			_, err := s.command(1, "journal-witness", s.ask(ofA, 6)...)
			if err == nil {
				t.Fatal("a witness")
			}
			line := err.Error()
			at := strings.Index(line, "--mark-lost "+old.Journal.String()+" ")
			if !strings.Contains(line, "move that file out") || at < 0 {
				t.Fatalf("it does not say what to do: %v", err)
			}
			command, _, _ := strings.Cut(line[at:], ", with the journal's last whole frame")
			last := "4"
			if gone {
				last = "0"
			}
			if err := os.Rename(mark, filepath.Join(t.TempDir(), "short")); err != nil && !errors.Is(err, fs.ErrNotExist) {
				t.Fatal(err)
			}
			out, err := s.command(1, "journal-repair-tail", strings.Fields(strings.Replace(command, "--ends-at N", "--ends-at "+last, 1))...)
			if err == nil || !strings.Contains(err.Error(), "--no-longer-a-witness") {
				t.Fatalf("the printed command neither asks nor says more: %v\n%s", err, out)
			}
			line = err.Error()
			line, _, _ = strings.Cut(line[strings.Index(line, "--mark-lost "+old.Journal.String()):], "\n")
			if out, err := s.command(1, "journal-repair-tail", strings.Fields(line)...); err != nil {
				t.Errorf("the command that the question prints: %v\n%s", err, out)
			}
		})
	}
}
