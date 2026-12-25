package receiver

// Fourth review of cl5 (REVIEW-cl5.md, part 4): attacks on the noting that is whole, the cure of M1.
// The names with N and a number were findings and red; they are cured (N1: the unlisted own journals are noted
// first; N2: a new copy repeats the whole noting; N3: one rule for what is own) and stay as the tests of the cures.

import (
	"errors"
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
		t.Run(name, func(t *testing.T) {
			wrong, places, stay := 0, 0, 0
			var disk string
			l := &notedLab{}
			vfstest.Sweep(t, func(t *testing.T, c *vfstest.Cut) {
				l.prepare(t, c, true)
				rcl5dLose(t, c, rcl5dOwn(62))
				if res := l.scan(t, c); res.Younger != nil || res.Incomplete == "" {
					t.Fatalf("the scan does not see that the note is gone: %+v", res)
				}
			}, write, func(t *testing.T, c *vfstest.Cut) {
				if names, _ := listNames(t.Context(), c, lostRoot+"/"+streamSuffix(rcl5dOwn(63))); strings.Contains(strings.Join(names, " "), shortMark) {
					return // the mark is there, half: another refusal
				}
				places++
				if l.scan(t, c).Younger == nil {
					return
				}
				if wrong++; disk == "" {
					disk = notesBelow(t, c)
				}
				l.launch(t, c, 65)
				if l.scan(t, c).Younger != nil {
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
	if res := l.scan(t, c); res.Younger != nil {
		t.Errorf("%d noted, and journal %s, older than the doubt, proves", res.Noted, res.Younger.Journal)
	}
	l.launch(t, c, 65)
	if res := l.scan(t, c); res.Younger != nil {
		t.Errorf("after the next start too: %d noted, proof %+v", res.Noted, res.Younger)
	}
}

// The gap that the author leaves, in its longer form: no cut, but a noting that failed at its first change. Nothing of
// the doubt is on the disk, and the next start, which can read the store, says nothing. Not red: it says what is so.
func TestRcl5dTheGapThatStays(t *testing.T) {
	l, c := rcl5dDoubtFails(t)
	l.launch(t, c, 65)
	res := l.scan(t, c)
	t.Logf("after a doubt that left nothing: %d noted, incomplete %q, proof %+v", res.Noted, res.Incomplete, res.Younger)
	if res.Younger == nil {
		t.Error("the gap is closed; the spec says that it stays")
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
	if res := l.scan(t, c); res.Incomplete != "" {
		t.Errorf("a whole noting and three starts later: %s", res.Incomplete)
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
		if res := l.scan(t, c); res.Younger != nil || res.Incomplete != "" {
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
	noted, err := r.ownNoted(t.Context())
	t.Logf("the note's file is gone, its directory is there: incomplete %q, proof %+v; the receiver lists %d own journals with a note", res.Incomplete, res.Younger, len(noted))
	if err != nil {
		t.Fatal(err)
	}
}

// Random histories of one disk: starts, doubts and frames that name the present journal, cut off at any step, and the
// loss of a note or of the list on a disk whose noting is whole. The rule: once the disk said that its noting is not
// whole, or a doubt changed something or was noted, no journal begun up to then proves, ever. HFS_CL5_LONG=1 walks 1000 histories, not 80.
func TestRcl5dHistories(t *testing.T) {
	t.Parallel()
	proofs, incomplete, cuts, wrong := 0, 0, 0, 0
	seeds := uint64(80)
	if os.Getenv("HFS_CL5_LONG") != "" {
		seeds = 1000
	}
	for seed := range seeds {
		if rcl5dHistory(t, seed, &proofs, &incomplete, &cuts) {
			continue
		}
		if wrong++; wrong == 3 {
			break
		}
	}
	t.Logf("%d looks with a proof, %d with a noting that is not whole, %d cuts", proofs, incomplete, cuts)
	if proofs < 50 || incomplete < 50 || cuts < 50 {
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

func rcl5dHistory(t *testing.T, seed uint64, proofs, incomplete, cuts *int) bool {
	r := rand.New(rand.NewPCG(seed, 4))
	modes := []vfs.LossMode{vfs.Lose, vfs.Keep}
	names := modes[r.IntN(2)]
	sim, err := vfs.NewSimulator(vfs.Config{DataLoss: modes[r.IntN(2)], NamespaceLoss: names})
	if err != nil {
		t.Fatal(err)
	}
	c := &vfstest.Cut{Simulator: sim, Left: -1}
	l := &notedLab{f: newForeign(t, origins[0])}
	ids := r.Perm(20) // a journal's name says nothing of its age
	born := map[string]int{}
	var before []byte
	launch := -1
	older := map[string]bool{} // the own journals that had a file when the disk showed a loss, or a doubt was noted
	var did []string
	mark := func() {
		here, err := l.r.streamsBelow(t.Context(), originRoot, nil)
		if err != nil {
			t.Fatal(err)
		}
		for _, s := range here {
			if names, err := listNames(t.Context(), c, segment.OriginDirectory(s)); err != nil || len(names) > 0 {
				older[streamSuffix(s)] = true
			}
		}
	}

	look := func() bool {
		res := l.scan(t, c)
		if res.Younger != nil {
			*proofs++
			if older[res.Younger.Journal] {
				t.Errorf("seed %d: the journal of launch %d proves, and it is older than a loss that the disk showed: %s\n%s", seed, born[res.Younger.Journal], strings.Join(did, ", "), notesBelow(t, c))
				return false
			}
		}
		if res.Incomplete != "" {
			*incomplete++
			mark()
		}
		return true
	}
	start := func(cut bool) bool { // false: the power went
		launch++
		n := byte(100 + ids[launch])
		born[streamSuffix(rcl5dOwn(n))] = launch
		rcv, err := rcl5dStart(t, c, n, before, func() {
			if cut {
				c.Left, c.Part = r.IntN(4+r.IntN(36)), r.IntN(3) // mostly early, where a noting begins
			}
		})
		before = append(before, n)
		c.Left = -1
		if c.Hit {
			return false
		}
		if err != nil {
			t.Fatalf("seed %d, %s: %v", seed, strings.Join(did, ", "), err)
		}
		l.r, l.last = rcv, n
		return true
	}
	up := func(cut bool) {
		for !start(cut) {
			*cuts++
			did = append(did, "start, cut")
			c.Crash()
			c.Hit, cut = false, false
			if !look() {
				return
			}
		}
		did = append(did, "start")
		l.sent = int(l.r.Status(l.f.stream).Through)
	}
	up(false)
	l.f.next()
	l.send(t)
	for launch < 16 && len(did) < 24 {
		switch step := r.IntN(10); {
		case step < 3:
			up(r.IntN(2) == 0)
		case step < 6:
			did = append(did, "name")
			l.naming(t)
		case step < 8:
			old, cut := notesBelow(t, c), r.IntN(3) > 0
			if cut {
				c.Left, c.Part = r.IntN(30), r.IntN(3)
			}
			err := l.r.NoteDoubt(t.Context())
			c.Left = -1
			if !c.Hit {
				if err != nil {
					t.Fatal(err)
				}
				did = append(did, "doubt")
				mark()
				break
			}
			*cuts++
			c.Crash()
			c.Hit, did = false, append(did, "doubt, cut")
			if notesBelow(t, c) != old {
				mark()
			}
			if !look() {
				return false
			}
			up(r.IntN(2) == 0)
		default:
			res := l.scan(t, c)
			if res.Noted == 0 || res.Incomplete != "" {
				continue
			}
			listed, err := l.r.readNotedOwn(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			if len(listed) == 0 || r.IntN(4) == 0 {
				did = append(did, "the list is lost")
				if err := errors.Join(c.Unlink(t.Context(), notedOwnFile), c.SyncDir(t.Context(), lostRoot)); err != nil {
					t.Fatal(err)
				}
			} else {
				did = append(did, "a note is lost")
				rcl5dLose(t, c, listed[r.IntN(len(listed))])
			}
			if !look() {
				return false
			}
			up(r.IntN(3) > 0) // a disk loses something and the node starts again
		}
		if t.Failed() || !look() {
			return false
		}
	}
	return true
}
