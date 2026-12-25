package receiver

// Fourth review of cl5 (REVIEW-cl5.md, part 4): attacks on the noting that is whole, the cure of M1.
// The names with N and a number were findings and red; they are cured (N1: the unlisted own journals are noted
// first; N2: a new copy repeats the whole noting; N3: one rule for what is own) and stay as the tests of the cures.

import (
	"errors"
	"fmt"
	"git.buetow.org/homelabfs/internal/recovery/tornwitness"
	"math/rand/v2"
	"os"
	"path"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/vfs"
	"git.buetow.org/homelabfs/internal/vfs/vfstest"
)

func rcl5dOwn(n byte) record.OriginStream {
	s := ownStream()
	s.Journal = id(n)
	return s
}

// rcl5dLose takes the note of s from the disk, with its directory.
func rcl5dLose(t *testing.T, c *vfstest.Cut, s record.OriginStream) {
	t.Helper()
	dir := lostRoot + "/" + streamSuffix(s)
	names, err := listNames(t.Context(), c, dir)
	if err != nil { // no names: a cut left the directory alone, which counts as the note
		t.Fatal(err)
	}
	for _, name := range names {
		if err := c.Unlink(t.Context(), dir+"/"+name); err != nil {
			t.Fatal(err)
		}
	}
	if err := errors.Join(c.SyncDir(t.Context(), dir), c.Rmdir(t.Context(), dir), c.SyncDir(t.Context(), path.Dir(dir))); err != nil {
		t.Fatal(err)
	}
}

// N1. The disk is whole: journal 62 is noted and listed, 63 began later and A's copy names it. A second loss takes the
// note of 62, which the scan sees. The noting that follows is cut off. A noting that writes the note of 62 before the
// one of 63 takes the only sign of that loss away, and then 63, older than the loss, proves.
func TestRcl5dN1_TheSignOfALossIsWrittenOver(t *testing.T) {
	t.Parallel()
	for name, write := range map[string]func(t *testing.T, c *vfstest.Cut) error{
		"by the next start": func(t *testing.T, c *vfstest.Cut) error {
			_, err := starts(t, c, 64, 63, 62)
			if c.Hit { // a copy that cannot be opened does not end the start
				return vfstest.ErrCut
			}
			return err
		},
		"by the mark": func(t *testing.T, c *vfstest.Cut) error {
			_, err := MarkLost(t.Context(), c, rcl5dOwn(63), "why\n", []byte("no whole mark"))
			return err
		},
	} {
		if name == "by the mark" && os.Getenv("HFS_CL5_LONG") == "" {
			continue // the quick set; the order of notes that this asked for went out on 2026-12-25
		}
		t.Run(name, func(t *testing.T) {
			wrong, places, stay := 0, 0, 0
			var disk string
			l := &notedLab{}
			vfstest.Sweep(t, func(t *testing.T, c *vfstest.Cut) {
				l.prepare(t, c, true)
				rcl5dLose(t, c, rcl5dOwn(62))
				if res := l.scan(t, c); res.counts() || res.Noted == 0 {
					t.Fatalf("the scan does not see that the note is gone: %+v", res)
				}
			}, write, func(t *testing.T, c *vfstest.Cut) {
				if names, _ := listNames(t.Context(), c, lostRoot+"/"+streamSuffix(rcl5dOwn(63))); strings.Contains(strings.Join(names, " "), shortMark) {
					return // the mark is there, half: another refusal
				}
				places++
				if !l.scan(t, c).counts() {
					return
				}
				if wrong++; disk == "" {
					disk = notesBelow(t, c)
				}
				l.launch(t, c, 65)
				if l.scan(t, c).counts() {
					stay++
				}
			})
			if wrong > 0 {
				t.Errorf("%d of %d cuts leave a proof by journal 63, which is older than the loss; the next start leaves %d of them. The first:\n%s", wrong, places, stay, disk)
			}
		})
	}
}

// rcl5dDoubtFails: the closure store cannot be read and the first note cannot be written either, as on a full disk.
// Then writes work again, in the same launch.
func rcl5dDoubtFails(t *testing.T) (l *notedLab, c *vfstest.Cut) {
	t.Helper()
	sim, err := vfs.NewSimulator(vfs.Config{})
	if err != nil {
		t.Fatal(err)
	}
	c, l = &vfstest.Cut{Simulator: sim, Left: -1}, &notedLab{}
	l.prepare(t, c, true)
	l.launch(t, c, 64)
	c.Left = 0
	if err := l.r.NoteDoubt(t.Context()); err == nil {
		t.Fatal("the noting did not fail")
	}
	c.Left, c.Hit = -1, false
	return l, c
}

// N2. After a doubt that could not be noted, the daemon goes on: a copy that it makes then gets its own note alone, so
// something of the doubt is durable. The list is whole, and journal 63, older than the doubt, still proves.
func TestRcl5dN2_ADoubtThatOnlyANewCopyNoted(t *testing.T) {
	l, c := rcl5dDoubtFails(t)
	other := newForeign(t, origins[1])
	if _, err := l.r.Ingest(t.Context(), id(30), other.next()); err != nil {
		t.Fatalf("the new copy takes no frame: %v", err)
	}
	if err := l.r.Flush(t.Context()); err != nil {
		t.Fatal(err)
	}
	if notes(t, c, other.stream) != 1 {
		t.Fatal("the new copy has no note")
	}
	if res := l.scan(t, c); res.counts() {
		t.Errorf("%d noted, and the disk counts after the doubt", res.Noted)
	}
	l.launch(t, c, 65)
	if res := l.scan(t, c); res.counts() {
		t.Errorf("after the next start too: %d noted, and the disk counts", res.Noted)
	}
}

// The gap of the rule before 2026-12-25, in its longer form: no cut, but a noting that failed at its first change, on
// a disk with an earlier, whole noting. Nothing of the new doubt is on the disk, and the journal that is older than it
// proved. Turned round: the earlier noting is the trace, and the disk counts for nothing. On a disk without any trace
// the gap stays, as the spec says (TestCl5TraceHistories counts it).
func TestRcl5dTheGapThatStays(t *testing.T) {
	l, c := rcl5dDoubtFails(t)
	l.launch(t, c, 65)
	if res := l.scan(t, c); res.counts() || res.Noted == 0 {
		t.Errorf("after a doubt that left nothing new, on a disk that noted before: the disk counts: %+v", res)
	}
}

// N3. A disk whose own tree has journals of a node that is not the configured one. Scan and receiver disagree on what
// is own. The start leaves such a disk as incomplete for good, though the refusal says that a start ends that.
func TestRcl5dN3_TheOwnTreeOfAnotherNode(t *testing.T) {
	sim, err := vfs.NewSimulator(vfs.Config{})
	if err != nil {
		t.Fatal(err)
	}
	c, l := &vfstest.Cut{Simulator: sim, Left: -1}, &notedLab{}
	l.f = newForeign(t, origins[0])
	l.launch(t, c, 62)
	l.f.next()
	l.send(t)
	stranger := streamOf(id(77))
	mkdirs(t, c, segment.OriginDirectory(stranger))
	src, err := segment.OpenRollingOriginSource(t.Context(), c, stranger, segment.OriginLimits{})
	if err != nil {
		t.Fatal(err)
	}
	x := newForeign(t, stranger.Origin)
	x.stream = stranger
	if _, err := src.Append(t.Context(), x.next()); err != nil {
		t.Fatal(err)
	}
	if err := l.r.NoteDoubt(t.Context()); err != nil {
		t.Fatal(err)
	}
	for n := byte(63); n < 66; n++ {
		l.launch(t, c, n)
	}
	if res := l.scan(t, c); res.counts() { // turned round: it was "the noting is whole"; now a noted disk counts for nothing
		t.Errorf("a noting and three starts later the disk counts: %+v", res)
	}
}

// Own journals of which only an empty directory is left, before the noting: it is not noted, so it must not prove, and
// a start sees the noting as whole. An empty directory of a note counts as a note on both sides.
func TestRcl5dEmptyDirectories(t *testing.T) {
	sim, err := vfs.NewSimulator(vfs.Config{})
	if err != nil {
		t.Fatal(err)
	}
	c, l := &vfstest.Cut{Simulator: sim, Left: -1}, &notedLab{}
	l.prepare(t, c, true)
	dir := segment.OriginDirectory(rcl5dOwn(63))
	names, err := listNames(t.Context(), c, dir)
	if err != nil || len(names) == 0 {
		t.Fatal(names, err)
	}
	for _, name := range names {
		if err := c.Unlink(t.Context(), dir+"/"+name); err != nil {
			t.Fatal(err)
		}
	}
	if err := c.SyncDir(t.Context(), dir); err != nil {
		t.Fatal(err)
	}
	l.launch(t, c, 64)
	if err := l.r.NoteDoubt(t.Context()); err != nil {
		t.Fatal(err)
	}
	for n := byte(65); n < 67; n++ {
		if res := l.scan(t, c); res.counts() || false {
			t.Fatalf("before start %d: %+v", n, res)
		}
		l.launch(t, c, n)
	}

	note := lostRoot + "/" + streamSuffix(rcl5dOwn(62))
	if err := errors.Join(c.Unlink(t.Context(), note+"/"+lossNote), c.SyncDir(t.Context(), note)); err != nil {
		t.Fatal(err)
	}
	l.naming(t) // the present journal, 66: younger than every loss that was noted
	res := l.scan(t, c)
	r := &Receiver{cfg: Config{Backend: c, Self: launchOf(selfNode)}, noted: map[record.OriginStream]bool{}}
	noted, err := r.streamsBelow(t.Context(), lostRoot, nil)
	if res.counts() {
		t.Errorf("the note's file is gone, its directory is there, and the disk counts; the receiver lists %d journals with a note", len(noted))
	}
	if err != nil {
		t.Fatal(err)
	}
}

// Random histories of one disk, the generated search of docs/spec/Checkpoints-W3-noted-disks.md (turned round on
// 2026-12-25; it asked that no journal older than a loss proves). Starts, doubts, a doubt that fails and the node goes
// on, a new copy, the mark, frames that name the present journal, the loss of one note or of two, each cut off at any
// step. The rule: once the trace of a loss was durable the disk never counts again, unless a loss took all of
// replica-lost-v3; and a copy takes a frame in a doubt only with the trace durable. HFS_CL5_LONG=1 walks 1000
// histories, not 80. TestCl5TraceHistories is its name in the spec.
// It walks other histories than TestCl5TraceHistories: those from seed 1000 on.
func TestRcl5dHistories(t *testing.T) { cl5TraceHistories(t, 1000) }

func TestCl5TraceHistories(t *testing.T) { cl5TraceHistories(t, 0) }

func cl5TraceHistories(t *testing.T, first uint64) {
	t.Parallel()
	var n cl5Counts
	seeds := uint64(80)
	if os.Getenv("HFS_CL5_LONG") != "" {
		seeds = 1000
	}
	for seed := first; seed < first+seeds; seed++ {
		h := &cl5History{t: t, seed: seed, n: &n}
		if h.run(); t.Failed() {
			t.Logf("seed %d: %s", seed, strings.Join(h.did, ", "))
			break
		}
	}
	t.Logf("%d looks at a disk that counts, %d at one with the trace, %d cuts, %d doubts that left no trace (the gap), %d times all of the trace was lost, %d frames of a new copy in a doubt", n.counts, n.refused, n.cuts, n.gap, n.allLost, n.newCopy)
	if n.counts < 50 || n.refused < 50 || n.cuts < 50 || n.gap == 0 || n.allLost == 0 || n.newCopy == 0 {
		t.Error("the histories show too little")
	}
}

// rcl5dStart is starts with a cut only in the receiver's own steps: cut is called just before Open.
func rcl5dStart(t *testing.T, c *vfstest.Cut, n byte, before []byte, cut func()) (*Receiver, error) {
	t.Helper()
	open := func(n byte) (*segment.OriginSource, error) {
		if err := mkdirAll(t.Context(), c, segment.OriginDirectory(rcl5dOwn(n))); err != nil {
			return nil, err
		}
		src, err := segment.OpenRollingOriginSource(t.Context(), c, rcl5dOwn(n), segment.OriginLimits{})
		if err != nil { // torn by a cut
			src, _, err = segment.OpenCutOwn(t.Context(), c, rcl5dOwn(n), segment.OriginLimits{})
		}
		return src, err
	}
	var earlier []*segment.OriginSource
	for _, m := range before {
		src, err := open(m)
		if err != nil {
			return nil, err
		}
		if src != nil {
			earlier = append(earlier, src)
		}
	}
	own, err := open(n)
	if err != nil {
		return nil, err
	}
	self := launchOf(selfNode)
	self.Incarnation = id(n)
	cut()
	return Open(t.Context(), Config{Backend: c, Self: self, Authority: authority(), Volume: id(2), Own: own, OwnStream: rcl5dOwn(n), Earlier: earlier, Interval: 1})
}

type cl5Counts struct{ counts, refused, cuts, gap, allLost, newCopy int }

// cl5History is one history. traced: a look saw the trace, and no loss took all of it since. doubt: this launch is in a
// doubt, noted or not.
type cl5History struct {
	t      *testing.T
	seed   uint64
	n      *cl5Counts
	r      *rand.Rand
	c      *vfstest.Cut
	l      *notedLab
	ids    []int
	before []byte
	launch int
	traced bool
	marked bool // the mark was begun
	stuck  bool // a doubt could not be noted: the open copy takes no frame in this launch
	doubt  bool
	copies byte
	did    []string
}

// look asks the scan. durable: every change so far was synced or a power cut is behind it; only then a trace that is
// seen is one that stays.
func (h *cl5History) look(durable bool) {
	q := tornwitness.Question{Stream: h.l.f.stream, Sequence: uint64(len(h.l.f.frames) + 1)}
	res, err := tornwitness.Scan(h.t.Context(), h.c, q, nil)
	if err != nil && !h.marked { // this lab's journal names are no names for the mark's reader: with it the disk is unread
		h.t.Fatalf("seed %d: the disk cannot be read: %v", h.seed, err)
	}
	if err == nil && res.Unproved() == "" {
		if h.n.counts++; h.traced {
			h.t.Errorf("seed %d: the disk had the trace of a loss and counts again:\n%s", h.seed, namesBelow(h.t, h.c, lostRoot))
		}
		return
	}
	if h.n.refused++; durable {
		h.traced = true
	}
}

// start is one start; false: the power went.
func (h *cl5History) start(cut bool) bool {
	h.launch++
	n := byte(100 + h.ids[h.launch])
	rcv, err := rcl5dStart(h.t, h.c, n, h.before, func() {
		if cut {
			h.c.Left, h.c.Part = h.r.IntN(4+h.r.IntN(36)), h.r.IntN(3)
		}
	})
	h.before = append(h.before, n)
	h.c.Left = -1
	if h.c.Hit {
		return false
	}
	if err != nil {
		h.t.Fatalf("seed %d, %s: %v", h.seed, strings.Join(h.did, ", "), err)
	}
	h.l.r, h.l.last, h.doubt, h.stuck = rcv, n, false, false
	return true
}

// up starts until a start comes through.
func (h *cl5History) up(cut bool) {
	for !h.start(cut) {
		h.crash("start, cut")
		cut = false
	}
	h.did = append(h.did, "start")
	h.l.sent = int(h.l.r.Status(h.l.f.stream).Through)
}

func (h *cl5History) crash(what string) {
	h.n.cuts++
	h.did = append(h.did, what)
	h.c.Crash()
	h.c.Hit = false
	h.look(true)
}

// noteDoubt: a doubt that is noted, that the power cuts, or that fails at a write and the node goes on.
func (h *cl5History) noteDoubt() {
	kind := h.r.IntN(4)
	if kind > 0 {
		h.c.Left, h.c.Part = h.r.IntN(30), h.r.IntN(3)
	}
	err := h.l.r.NoteDoubt(h.t.Context())
	h.c.Left, h.doubt = -1, true
	switch {
	case !h.c.Hit && err != nil:
		h.t.Fatal(err)
	case !h.c.Hit:
		h.did = append(h.did, "doubt")
		if h.look(true); !h.traced {
			h.t.Errorf("seed %d: a doubt was noted and the disk counts", h.seed)
		}
	case kind == 1: // no power cut: the write failed, as on a full disk
		h.c.Hit, h.stuck, h.did = false, true, append(h.did, "doubt, fails")
		if !strings.Contains(err.Error(), "What to do") {
			h.t.Errorf("seed %d: the failed noting does not say what to do: %v", h.seed, err)
		}
	default:
		was := h.traced
		h.crash("doubt, cut")
		if !was && !h.traced {
			h.n.gap++
		}
		h.up(h.r.IntN(2) == 0)
	}
}

// newCopy: a journal of another node comes for the first time. In a doubt it takes a frame only behind the trace.
func (h *cl5History) newCopy() {
	h.copies++
	x := newForeign(h.t, origins[1])
	x.stream.Journal = id(200 + h.copies)
	_, err := h.l.r.Ingest(h.t.Context(), id(30), x.next())
	if err == nil {
		err = h.l.r.Flush(h.t.Context())
	}
	h.did = append(h.did, fmt.Sprintf("a new copy (%v)", err == nil))
	if err != nil || !h.doubt {
		return
	}
	h.n.newCopy++
	h.c.Crash() // what is durable now
	if h.look(true); !h.traced {
		h.t.Errorf("seed %d: a new copy took a frame in a doubt, and the disk has no trace", h.seed)
	}
	h.up(false)
}

// mark: the operator's mark of the present own journal, on the stopped node, cut or not.
func (h *cl5History) mark() {
	s := rcl5dOwn(h.l.last)
	raw, err := tornwitness.ShortMark{Journal: tornwitness.StreamText(s), EndsAt: 0, Made: "2026-12-25T00:00:00Z", Starts: "1", Why: "a test"}.Encode()
	if err != nil {
		h.t.Fatal(err)
	}
	cut := h.r.IntN(2) == 0
	if cut {
		h.c.Left, h.c.Part = h.r.IntN(30), h.r.IntN(3)
	}
	h.marked = true
	_, err = MarkLost(h.t.Context(), h.c, s, "why\n", raw)
	h.c.Left = -1
	if h.c.Hit {
		h.crash("mark, cut")
	} else if err != nil {
		h.t.Fatal(err)
	} else if h.did = append(h.did, "mark"); true {
		if h.look(true); !h.traced {
			h.t.Errorf("seed %d: a marked disk counts", h.seed)
		}
	}
	h.up(h.r.IntN(2) == 0)
}

// lose takes one note from the disk, or two, or, rarely, all of replica-lost-v3: the loss without a trace.
func (h *cl5History) lose() {
	noted, err := h.l.r.streamsBelow(h.t.Context(), lostRoot, nil)
	if err != nil {
		h.t.Fatal(err)
	}
	if len(noted) == 0 {
		return
	}
	h.r.Shuffle(len(noted), func(i, j int) { noted[i], noted[j] = noted[j], noted[i] })
	n := min(1+h.r.IntN(2), len(noted))
	all := h.r.IntN(8) == 0
	if all {
		n = len(noted)
	}
	for _, s := range noted[:n] {
		rcl5dLose(h.t, h.c, s)
	}
	h.did = append(h.did, fmt.Sprintf("%d notes of %d are lost", n, len(noted)))
	if all && cl5LoseTree(h.t, h.c) {
		h.traced, h.marked, h.did = false, false, append(h.did, "all of the trace is lost")
		h.n.allLost++
	}
	h.look(false)
	h.up(h.r.IntN(3) > 0) // a disk loses something and the node starts again
}

// cl5LoseTree removes what is left below lostRoot, and lostRoot; false if a file is in the way.
func cl5LoseTree(t *testing.T, c *vfstest.Cut) bool {
	var walk func(dir string) bool
	walk = func(dir string) bool {
		names, err := listNames(t.Context(), c, dir)
		if err != nil {
			t.Fatal(err)
		}
		for _, name := range names {
			if !walk(dir + "/" + name) {
				return false
			}
		}
		return errors.Join(c.SyncDir(t.Context(), dir), c.Rmdir(t.Context(), dir), c.SyncDir(t.Context(), path.Dir(dir))) == nil
	}
	return walk(lostRoot)
}

func (h *cl5History) run() {
	h.r = rand.New(rand.NewPCG(h.seed, 4))
	modes := []vfs.LossMode{vfs.Lose, vfs.Keep}
	names := modes[h.r.IntN(2)]
	sim, err := vfs.NewSimulator(vfs.Config{DataLoss: modes[h.r.IntN(2)], NamespaceLoss: names})
	if err != nil {
		h.t.Fatal(err)
	}
	h.c, h.l = &vfstest.Cut{Simulator: sim, Left: -1}, &notedLab{f: newForeign(h.t, origins[0])}
	h.ids, h.launch = h.r.Perm(20), -1 // a journal's name says nothing of its age
	h.up(false)
	h.l.f.next()
	h.l.send(h.t)
	for h.launch < 16 && len(h.did) < 24 && !h.t.Failed() {
		switch step := h.r.IntN(12); {
		case step < 3:
			h.up(h.r.IntN(2) == 0)
		case step < 5 && h.stuck:
			if _, err := h.l.r.Ingest(h.t.Context(), id(30), h.l.f.next()); err == nil {
				h.t.Errorf("seed %d: the open copy takes a frame after a doubt that could not be noted", h.seed)
			}
			h.l.f.frames = h.l.f.frames[:len(h.l.f.frames)-1]
		case step < 5:
			h.did = append(h.did, "name")
			h.l.naming(h.t)
		case step < 8:
			h.noteDoubt()
		case step < 9:
			h.newCopy()
		case step < 10:
			h.mark()
		default:
			h.lose()
		}
		h.look(false)
	}
}
