package receiver

import (
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/vfs/vfstest"
)

func notes(t *testing.T, b segment.Backend, s record.OriginStream) (whole int) {
	t.Helper()
	names, err := listNames(t.Context(), b, lostRoot+"/"+streamSuffix(s))
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range names {
		if name == lossNote {
			whole++
		}
	}
	return whole
}

// starts opens the next launch n of the node over the own streams of the launches before.
func starts(t *testing.T, b segment.Backend, n byte, before ...byte) (*Receiver, error) {
	t.Helper()
	open := func(n byte) (record.OriginStream, *segment.OriginSource, error) {
		stream := ownStream()
		stream.Journal = id(n)
		if err := mkdirAll(t.Context(), b, segment.OriginDirectory(stream)); err != nil {
			return stream, nil, err
		}
		own, err := segment.OpenRollingOriginSource(t.Context(), b, stream, segment.OriginLimits{})
		return stream, own, err
	}
	var earlier []*segment.OriginSource
	for _, m := range before {
		_, src, err := open(m)
		if err != nil { // torn by the cut: up to its last whole frame, as the daemon reads it
			stream := ownStream()
			stream.Journal = id(m)
			if src, _, err = segment.OpenCutOwn(t.Context(), b, stream, segment.OriginLimits{}); err != nil {
				return nil, err
			}
		}
		if src != nil {
			earlier = append(earlier, src)
		}
	}
	stream, own, err := open(n)
	if err != nil {
		return nil, err
	}
	self := launchOf(selfNode)
	self.Incarnation = id(n)
	return Open(t.Context(), Config{Backend: b, Self: self, Authority: authority(), Volume: id(2), Own: own, OwnStream: stream, Earlier: earlier, Interval: time.Nanosecond})
}

// The power goes at every step of a start that finds a loss and gets the frames back. Whenever
// a frame that was lost is there again, the note is there too. In the next start, before the
// first loss ended, the disk loses a frame again, and the power has not to go for that.
func TestLossIsNotedBeforeAFrameComesBack(t *testing.T) {
	const confirmed, left = 5, 2
	var f *foreign
	gone := func(t *testing.T, b *vfstest.Cut, from, to int) {
		t.Helper()
		for n := to; n >= from; n-- {
			if _, err := b.Simulator.Stat(t.Context(), copyFile(f.stream, n)); err != nil {
				continue
			}
			if err := b.Simulator.Unlink(t.Context(), copyFile(f.stream, n)); err != nil {
				t.Fatal(err)
			}
		}
		if err := b.Simulator.SyncDir(t.Context(), replicaDirectory(f.stream)); err != nil {
			t.Fatal(err)
		}
	}
	fill := func(t *testing.T, r *Receiver, to int) error {
		for _, frame := range f.frames[:to] {
			if _, err := r.Ingest(t.Context(), id(30), frame); err != nil {
				return err
			}
			if err := r.Flush(t.Context()); err != nil {
				return err
			}
		}
		return nil
	}
	early := 0
	vfstest.Sweep(t, func(t *testing.T, c *vfstest.Cut) {
		f = newForeign(t, origins[0])
		for range confirmed {
			f.next()
		}
		r, err := starts(t, c, 61)
		if err == nil {
			err = fill(t, r, confirmed)
		}
		if err != nil {
			t.Fatal(err)
		}
		if notes(t, c, f.stream) != 0 {
			t.Fatal("a note without a loss")
		}
		gone(t, c, left+1, confirmed)
	}, func(t *testing.T, c *vfstest.Cut) error {
		r, err := starts(t, c, 62, 61)
		if err != nil {
			return err
		}
		if err := r.streams[f.stream].err; err != nil {
			return err
		}
		return fill(t, r, confirmed)
	}, func(t *testing.T, c *vfstest.Cut) {
		back := func() (n int) {
			for n = left; ; n++ {
				if _, err := c.Simulator.Stat(t.Context(), copyFile(f.stream, n+1)); err != nil {
					return n
				}
			}
		}
		if n := back(); n > left && notes(t, c, f.stream) != 1 {
			t.Fatalf("frame %d is back and no note says that it was lost", n)
		} else if n == left && notes(t, c, f.stream) == 1 {
			early++
		}
		r, err := starts(t, c, 63, 61, 62)
		if err != nil {
			t.Fatal(err)
		}
		if err := fill(t, r, confirmed-1); err != nil {
			t.Fatal(err)
		}
		gone(t, c, confirmed-1, confirmed) // a second loss, below what the first one lost
		if r, err = starts(t, c, 64, 61, 62, 63); err != nil {
			t.Fatal(err)
		}
		if lost := r.Lost(); len(lost) != 1 || lost[0].Confirmed != confirmed || notes(t, c, f.stream) != 1 {
			t.Fatalf("lost %+v, %d notes", lost, notes(t, c, f.stream))
		}
		if err := fill(t, r, confirmed); err != nil {
			t.Fatal(err)
		}
		if len(r.Lost()) != 0 || r.Holds(t.Context(), f.refs(confirmed)...) != nil || notes(t, c, f.stream) != 1 {
			t.Fatalf("at the end: lost %+v, %d notes", r.Lost(), notes(t, c, f.stream))
		}
	})
	if early == 0 {
		t.Fatal("no cut came between the note and the first frame")
	}
}

// Without the note the copy takes no frame, and the next open tries again.
func TestLossThatCannotBeNoted(t *testing.T) {
	l, f := lostLab(t, 5, 3, 0)
	root := lostRoot + "/" + streamSuffix(f.stream)
	if err := l.sim.Unlink(t.Context(), root+"/"+lossNote); err != nil {
		t.Fatal(err)
	}
	before := l.own
	c := &vfstest.Cut{Simulator: l.sim, Left: -1}
	cfg := l.rcv.cfg
	cfg.Backend = c
	failed := 0
	for n := 0; ; n++ { // every changing step of the open; those of the note are among them
		c.Left, c.Hit = n, false
		r, err := Open(t.Context(), cfg)
		if !c.Hit {
			break
		}
		c.Left = -1
		if err != nil {
			continue
		}
		if err := r.streams[f.stream].err; err != nil && strings.Contains(err.Error(), "cannot be noted") {
			failed++
		}
		if _, err := r.Ingest(t.Context(), id(30), f.frames[3]); err == nil {
			t.Fatalf("step %d: a frame came in without the note", n)
		}
	}
	if failed < 4 {
		t.Fatalf("only %d steps of the note failed", failed)
	}
	l.relaunch(62, l.rcv.cfg.Earlier[0], before)
	for _, frame := range f.frames[3:5] {
		l.ingest(frame)
	}
	l.whole(f, 5)
	if notes(t, l.sim, f.stream) != 1 {
		t.Fatal("no note")
	}
}

// One failed read and a whole copy are no loss. What only a closure checkpoint covers is one,
// also of a stream that has no copy here.
func TestLossKnownToTheCallerOnly(t *testing.T) {
	l, f := lostLab(t, 5, 5, 0)
	other := streamOf(origins[1])
	for _, c := range []struct {
		stream    record.OriginStream
		confirmed uint64
		noted     int
	}{{f.stream, 5, 0}, {f.stream, 6, 1}, {other, 1, 1}} {
		if err := l.rcv.NoteLost(t.Context(), c.stream, c.confirmed); err != nil || notes(t, l.sim, c.stream) != c.noted {
			t.Fatalf("%d: %d notes, %v", c.confirmed, notes(t, l.sim, c.stream), err)
		}
	}
	l, f = lostLab(t, 5, 5, 0)
	l.lostByOneRead(f, 5)
	if notes(t, l.sim, f.stream) != 0 {
		t.Fatal("a failed read was noted as a loss")
	}
}

// The process dies at every step of the open that writes the note, and the power stays. The
// next one finds a name that may not be durable. Then the frames come back, and the power goes.
func TestNoteIsDurableAfterAKilledStart(t *testing.T) {
	for n := 0; ; n++ {
		l, f := cutLab(t, 5, segment.OriginLimits{})
		l.flush()
		for k := 4; k <= 5; k++ {
			if err := l.sim.Unlink(t.Context(), copyFile(f.stream, k)); err != nil {
				t.Fatal(err)
			}
		}
		c := &vfstest.Cut{Simulator: l.sim, Left: -1}
		if _, err := starts(t, c, 61); err != nil { // its own stream is there before the kill
			t.Fatal(err)
		}
		open := func() (*Receiver, error) {
			cfg := l.rcv.cfg
			own, err := segment.OpenRollingOriginSource(t.Context(), l.sim, ownStream(), segment.OriginLimits{})
			if err != nil {
				return nil, err
			}
			stream := ownStream()
			stream.Journal = id(61)
			if cfg.Own, err = segment.OpenRollingOriginSource(t.Context(), l.sim, stream, segment.OriginLimits{}); err != nil {
				return nil, err
			}
			cfg.Backend, cfg.OwnStream, cfg.Self.Incarnation, cfg.Earlier = c, stream, id(61), []*segment.OriginSource{own}
			return Open(t.Context(), cfg)
		}
		c.Left = n
		_, _ = open()
		killed := c.Hit
		c.Left = -1
		r, err := open()
		if err != nil {
			t.Fatal(err)
		}
		if rep, err := r.Ingest(t.Context(), id(30), f.frames[3]); err != nil || rep.Action != Appended {
			t.Fatalf("step %d: %+v, %v", n, rep, err)
		}
		l.sim.Crash()
		if notes(t, l.sim, f.stream) != 1 {
			t.Fatalf("step %d: frame 4 is back, and the note went with the power", n)
		}
		if !killed {
			return
		}
	}
}

// Finding 1 of the review of way 1. The disk lost confirmed frames of one journal. The power
// goes at every step of the next start: when a lost frame is there again, every journal that lay
// on the disk has its note, whichever of the two copies lost something, and the own journal too.
func TestLossIsNotedForEveryJournal(t *testing.T) {
	for _, order := range [][2]int{{0, 1}, {1, 0}} {
		var f, other *foreign
		var between int
		all := func(t *testing.T, c *vfstest.Cut) int {
			own := ownStream()
			own.Journal = id(61)
			return notes(t, c, f.stream) + notes(t, c, other.stream) + notes(t, c, own)
		}
		vfstest.Sweep(t, func(t *testing.T, c *vfstest.Cut) {
			f, other = newForeign(t, origins[order[0]]), newForeign(t, origins[order[1]])
			r, err := starts(t, c, 61)
			if err != nil {
				t.Fatal(err)
			}
			for _, frame := range [][]byte{f.next(), f.next(), other.next()} {
				if _, err := r.Ingest(t.Context(), id(30), frame); err != nil {
					t.Fatal(err)
				}
			}
			if err := r.Flush(t.Context()); err != nil {
				t.Fatal(err)
			}
			if err := c.Simulator.Unlink(t.Context(), copyFile(f.stream, 2)); err != nil {
				t.Fatal(err)
			}
			if err := c.Simulator.SyncDir(t.Context(), replicaDirectory(f.stream)); err != nil {
				t.Fatal(err)
			}
		}, func(t *testing.T, c *vfstest.Cut) error {
			r, err := starts(t, c, 62, 61)
			if err == nil {
				_, err = r.Ingest(t.Context(), id(30), f.frames[1])
			}
			return err
		}, func(t *testing.T, c *vfstest.Cut) {
			_, err := c.Simulator.Stat(t.Context(), copyFile(f.stream, 2))
			n := all(t, c)
			if err == nil && n != 3 {
				t.Fatalf("frame 2 is back with %d of 3 notes", n)
			}
			if n == 1 || n == 2 {
				between++
			}
			r, err := starts(t, c, 63, 61, 62)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := r.Ingest(t.Context(), id(30), f.frames[1]); err != nil || all(t, c) != 3 {
				t.Fatalf("the start after it: %d notes, %v", all(t, c), err)
			}
		})
		if between == 0 {
			t.Fatal("no cut came between two notes")
		}
	}
}

// Finding 2. If the caller cannot tell what was confirmed, every journal is noted, also one
// whose copy is made later. If a note fails, no copy takes a frame.
func TestDoubtIsNotedLikeALoss(t *testing.T) {
	l, f := lostLab(t, 5, 5, 0)
	c := &vfstest.Cut{Simulator: l.sim, Left: 0}
	l.rcv.cfg.Backend = c
	if err := l.rcv.NoteDoubt(t.Context()); err == nil {
		t.Fatal("no error")
	}
	c.Left = -1
	if _, err := l.rcv.Ingest(t.Context(), id(30), f.frames[5]); err == nil || !strings.Contains(err.Error(), "cannot be noted") {
		t.Fatalf("a frame came in without the note: %v", err)
	}
	l, f = lostLab(t, 5, 5, 0)
	if err := l.rcv.NoteDoubt(t.Context()); err != nil {
		t.Fatal(err)
	}
	later := newForeign(t, origins[1])
	l.ingest(later.next())
	l.ingest(f.frames[5])
	if notes(t, l.sim, f.stream) != 1 || notes(t, l.sim, later.stream) != 1 {
		t.Fatal("a journal without a note")
	}
}
