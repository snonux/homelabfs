package receiver

import (
	"bytes"
	"context"
	"errors"
	"maps"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/vfs/vfstest"
)

// Task 9d5, slice 6c5b, conditions 4 and 5: a lost copy whose last write was cut off gets its
// frames back, and nobody rests on it before the last confirmed one is there.

// lostLab: an earlier launch confirmed all frames up to confirmed. The copy has whole ones up
// to whole and cut bytes of the next, none if cut is 0. The present launch opened it.
func lostLab(t *testing.T, confirmed, whole, cut int) (*lab, *foreign) {
	t.Helper()
	l, f := cutLab(t, confirmed, segment.OriginLimits{})
	l.flush()
	for n := whole + 1; n <= confirmed; n++ {
		if err := l.sim.Unlink(t.Context(), copyFile(f.stream, n)); err != nil {
			t.Fatal(err)
		}
	}
	if err := l.sim.SyncDir(t.Context(), replicaDirectory(f.stream)); err != nil {
		t.Fatal(err)
	}
	if cut > 0 {
		put(t, l.sim, copyFile(f.stream, whole+1), f.frames[whole][:cut], true)
	}
	l.relaunch(61, l.own)
	return l, f
}

// whole: the copy is good again and holds the frames up to n.
func (l *lab) whole(f *foreign, n int) {
	l.t.Helper()
	if st := l.rcv.Status(f.stream); st.State != StateOK || st.Through != uint64(n) || len(l.rcv.Lost()) != 0 || len(l.rcv.Refused()) != 0 {
		l.t.Fatalf("%+v, lost %+v", st, l.rcv.Lost())
	}
	if err := l.rcv.Holds(l.t.Context(), f.refs(n)...); err != nil {
		l.t.Fatal(err)
	}
}

// Frames 4 and 5 were confirmed, 4 is cut off. Nothing moves until O sends exactly frame 4.
func TestLostCopyCutFrameWaitsForO(t *testing.T) {
	const size = 60 // within the identity: another frame 4 begins alike
	at4 := LostCopy{Through: 3, Confirmed: 5, Cut: true}
	open := func(t *testing.T, confirmed, cut int) (*lab, *foreign, map[string]string) {
		l, f := lostLab(t, confirmed, 3, cut)
		want := at4
		want.Stream, want.Confirmed = f.stream, uint64(confirmed)
		before := treeOf(t, l.sim, "replica-v3")
		if before[copyFile(f.stream, 4)] != string(f.frames[3][:cut]) {
			t.Fatal("the cut frame is not in place")
		}
		l.lostAsItIs(f, want, before)
		return l, f, before
	}
	t.Run("O has it no more", func(t *testing.T) {
		l, f, before := open(t, 5, size)
		l.flush() // the lower checkpoint tells O where to begin
		if rep, err := l.rcv.Need(t.Context(), f.stream); err != nil || rep.Through != 3 || l.rcv.Status(f.stream).CheckpointThrough != 3 {
			t.Fatalf("%+v, %v", rep, err)
		}
		if rep := l.ingest(f.frames[4]); rep.Action != Hole || rep.HoleAt != 4 {
			t.Fatalf("frame 5: %+v", rep)
		}
		if rep := l.ingest(f.frames[2]); rep.Action != Duplicate {
			t.Fatalf("frame 3: %+v", rep)
		}
		l.lostAsItIs(f, LostCopy{Stream: f.stream, Through: 3, Confirmed: 5, Cut: true}, before)
		l.relaunch(62, l.rcv.cfg.Earlier[0], l.own)
		l.lostAsItIs(f, LostCopy{Stream: f.stream, Through: 3, Confirmed: 5, Cut: true}, before)
	})
	for name, c := range map[string]struct {
		confirmed, cut int
		alike          bool
	}{
		"another hash than confirmed, the bytes alike": {4, size, true},
		"other bytes": {5, 200, false},
	} {
		t.Run(name, func(t *testing.T) {
			l, f, before := open(t, c.confirmed, c.cut)
			other := swapped(f, 4)
			if bytes.HasPrefix(other, f.frames[3][:c.cut]) != c.alike {
				t.Fatal("not the case that this is about")
			}
			if rep := l.ingest(other); rep.Action != Conflict || rep.Through != 3 {
				t.Fatalf("%+v", rep)
			}
			if !maps.Equal(before, treeOf(t, l.sim, "replica-v3")) || len(l.rcv.SetAside()) != 0 {
				t.Fatal("the copy was changed")
			}
			if kept, err := l.rcv.Quarantined(t.Context(), f.stream); err != nil || len(kept) != 1 || !bytes.Equal(kept[0], other) {
				t.Fatalf("%d frames kept, %v", len(kept), err)
			}
		})
	}
	for _, cut := range []int{0, 1, size, 200} {
		l, f := lostLab(t, 5, 3, 0)
		put(t, l.sim, copyFile(f.stream, 4), f.frames[3][:cut], true)
		l.relaunch(62, l.rcv.cfg.Earlier[0], l.own)
		if rep := l.ingest(f.frames[3]); rep.Action != Appended || rep.Through != 4 {
			t.Fatalf("%d bytes: %+v", cut, rep)
		}
		aside := l.rcv.SetAside()
		if len(aside) != 1 || aside[0].Sequence != 4 || aside[0].Length != uint64(cut) || !strings.HasPrefix(aside[0].Path, "replica-v3/torn-evidence/") {
			t.Fatalf("set aside: %+v", aside)
		}
		if got, err := readWhole(t.Context(), l.sim, aside[0].Path); err != nil || !bytes.Equal(got, f.frames[3][:cut]) {
			t.Fatalf("%d bytes there, %v", len(got), err)
		}
		if err := l.rcv.Holds(t.Context(), f.ref(4)); !errors.Is(err, ErrCopyUnusable) {
			t.Fatalf("before frame 5 is back: %v", err)
		}
		l.ingest(f.frames[4])
		l.whole(f, 5)
	}
}

// Frame 4 is back, frame 5 not yet: in this launch, its next round and the next launch.
func TestLostCopyStaysLost(t *testing.T) {
	back := func(t *testing.T) (*lab, *foreign) {
		l, f := lostLab(t, 5, 3, 0)
		l.flush()
		l.ingest(f.frames[3])
		l.flush()
		if st := l.rcv.Status(f.stream); st.CheckpointThrough != 4 {
			t.Fatalf("%+v", st)
		}
		return l, f
	}
	for name, again := range map[string]func(l *lab){
		"the same round":  func(*lab) {},
		"the next round":  func(l *lab) { l.relaunch(61, l.rcv.cfg.Earlier[0]) },
		"the next launch": func(l *lab) { l.relaunch(62, l.rcv.cfg.Earlier[0], l.own) },
		"the next launch, in the other order": func(l *lab) {
			l.relaunch(62, l.own, l.rcv.cfg.Earlier[0])
		},
	} {
		t.Run(name, func(t *testing.T) {
			l, f := back(t)
			again(l)
			l.lostAsItIs(f, LostCopy{Stream: f.stream, Through: 4, Confirmed: 5}, treeOf(t, l.sim, "replica-v3"))
			if _, err := l.rcv.Copy(f.stream); !errors.Is(err, ErrCopyUnusable) {
				t.Fatalf("a reader gets it: %v", err)
			}
			l.ingest(f.frames[4])
			l.whole(f, 5)
			l.flush()
			l.relaunch(63, append(slices.Clone(l.rcv.cfg.Earlier), l.own)...)
			l.whole(f, 5)
		})
		t.Run(name+", another frame 5", func(t *testing.T) {
			l, f := back(t)
			again(l)
			if rep := l.ingest(swapped(f, 5)); rep.Action != Conflict || rep.Through != 4 {
				t.Fatalf("%+v", rep)
			}
		})
	}
	t.Run("a second cut end below a lower checkpoint", func(t *testing.T) {
		l, f := back(t) // this very launch confirmed 4 last, and 5 is cut now
		put(t, l.sim, copyFile(f.stream, 5), f.frames[4][:100], true)
		l.relaunch(61, l.rcv.cfg.Earlier[0])
		l.lostAsItIs(f, LostCopy{Stream: f.stream, Through: 4, Confirmed: 5, Cut: true}, treeOf(t, l.sim, "replica-v3"))
		l.ingest(f.frames[4])
		l.whole(f, 5)
	})
	t.Run("a full copy", func(t *testing.T) {
		l, f := back(t)
		cfg := l.rcv.cfg
		cfg.CopyLimits = segment.OriginLimits{Instance: segment.Limits{Segments: 4, Bytes: 1 << 20}, Instances: 1}
		r, err := Open(t.Context(), cfg)
		if err != nil {
			t.Fatal(err)
		}
		l.rcv = r
		if rep := l.ingest(f.frames[4]); rep.Action != Blocked {
			t.Fatalf("%+v", rep)
		}
		if st := r.Status(f.stream); st.State != StateCapped {
			t.Fatalf("%+v", st)
		}
		if _, err := r.Copy(f.stream); !errors.Is(err, ErrCopyUnusable) {
			t.Fatalf("a full copy that lost frames: %v", err)
		}
	})
}

// The launch that confirmed what the copy lost says nothing about it any more, also once all
// is back; the next launch does.
func TestLostCopyInItsOwnLaunch(t *testing.T) {
	l, f := cutLab(t, 4, segment.OriginLimits{})
	l.flush()
	put(t, l.sim, copyFile(f.stream, 4), f.frames[3][:60], true)
	l.open()
	l.ingest(f.frames[3])
	if got := l.rcv.Lost(); len(got) != 1 || got[0].Confirmed != 4 || got[0].Through != 4 || got[0].Cut {
		t.Fatalf("%+v", got)
	}
	l.relaunch(61, l.own)
	l.whole(f, 4)
}

// The power goes at every step of the open of a lost copy, of the repair when O's frame comes,
// and of what follows. The bytes that were cut off are never gone, and no start takes the copy
// for whole before frame 3, which an earlier launch confirmed, is back.
func TestLostCopyRepairKilledAtEachStep(t *testing.T) {
	const size = 150
	for _, limit := range []segment.OriginLimits{{}, twoEach} { // twoEach: a seal lies before frame 3
		var f *foreign
		var first *segment.OriginSource
		start := func(t *testing.T, b segment.Backend, n byte) (*Receiver, error) {
			stream := ownStream()
			stream.Journal = id(n)
			if err := mkdirAll(t.Context(), b, segment.OriginDirectory(stream)); err != nil {
				return nil, err
			}
			own, err := segment.OpenRollingOriginSource(t.Context(), b, stream, segment.OriginLimits{})
			if err != nil {
				return nil, err
			}
			self := launchOf(selfNode)
			self.Incarnation = id(n)
			return Open(t.Context(), Config{Backend: b, Self: self, Authority: authority(), Volume: id(2), Own: own, OwnStream: stream,
				CopyLimits: limit, Earlier: []*segment.OriginSource{first}})
		}
		fill := func(t *testing.T, r *Receiver) error {
			for _, frame := range f.frames {
				if _, err := r.Ingest(t.Context(), id(30), frame); err != nil {
					return err
				}
				if err := r.Flush(t.Context()); err != nil {
					return err
				}
			}
			return nil
		}
		vfstest.Sweep(t, func(t *testing.T, c *vfstest.Cut) {
			var l *lab
			l, f = cutLabOn(t, c.Simulator, limit)
			l.ingest(f.frames[2])
			l.flush()
			first = l.own
			f.next()
			put(t, l.sim, copyFile(f.stream, 3), f.frames[2][:size], true)
		}, func(t *testing.T, c *vfstest.Cut) error {
			r, err := start(t, c, 61)
			if err != nil {
				return err
			}
			if err := r.streams[f.stream].err; err != nil {
				return err
			}
			return fill(t, r)
		}, func(t *testing.T, c *vfstest.Cut) { killedRepair(t, c, f, start, fill, f.frames[2][:size]) })
	}
}

// killedRepair is what the next start finds after a cut within TestLostCopyRepairKilledAtEachStep.
func killedRepair(t *testing.T, c *vfstest.Cut, f *foreign, start func(*testing.T, segment.Backend, byte) (*Receiver, error), fill func(*testing.T, *Receiver) error, rest []byte) {
	t.Helper()
	there := func() (aside bool) {
		inPlace := false
		for name, data := range treeOf(t, c.Simulator, "replica-v3") {
			if data == string(rest) {
				aside = aside || strings.Contains(name, "torn-evidence/")
				inPlace = inPlace || name == copyFile(f.stream, 3)
			}
		}
		if !aside && !inPlace {
			t.Fatal("what was cut off is gone")
		}
		return aside
	}
	there()
	r, err := start(t, c, 62)
	if err != nil {
		t.Fatal(err)
	}
	st := r.Status(f.stream)
	if back := st.Through >= 3; back != (st.State == StateOK) || !back && st.State != StateLost {
		t.Fatalf("%+v, %v", st, r.streams[f.stream].err)
	}
	there()
	if err := fill(t, r); err != nil {
		t.Fatal(err)
	}
	if err := r.Holds(t.Context(), f.refs(4)...); err != nil || !there() {
		t.Fatalf("at the end: %v, set aside %v", err, there())
	}
}

// The present own stream has a lower checkpoint of a copy whose origin left S, and an earlier
// one the higher. The lower one is written again near the tail, so that the present stream can
// be trimmed; the loss stays known by the earlier one.
func TestDepartedLostCopyLetsThePresentStreamGo(t *testing.T) {
	l := newLab(t, segment.OriginLimits{Instance: segment.Limits{Segments: 8, Bytes: 64 << 10}, Instances: 12})
	f := newForeign(t, origins[0])
	l.ingest(f.next())
	l.ingest(f.next())
	l.flush()
	first := l.own
	if err := l.sim.Unlink(t.Context(), copyFile(f.stream, 2)); err != nil {
		t.Fatal(err)
	}
	l.relaunchKept(l.sim, 61, true, nil, first)
	l.flush() // 1
	at := l.checkpointsOf(f.stream)
	if len(at) != 1 {
		t.Fatalf("%v", at)
	}
	l.relaunchKept(l.sim, 61, true, origins[:1], first)
	l.fillUp()
	l.flush()
	if got := l.checkpointsOf(f.stream); len(got) != 2 {
		t.Fatalf("checkpoints at %v", got)
	}
	l.relaunchKept(l.sim, 62, true, nil, first, l.own)
	if got := l.rcv.Lost(); len(got) != 1 || got[0].Through != 1 || got[0].Confirmed != 2 {
		t.Fatalf("back in S: %+v", got)
	}
}

// Two launches wrote the same own journal: the lower checkpoint of the second one hides the
// higher one of the first no more than in a journal of its own.
func TestLostCopyInOneJournal(t *testing.T) {
	l, f := cutLab(t, 3, segment.OriginLimits{})
	l.flush()
	if err := l.sim.Unlink(t.Context(), copyFile(f.stream, 3)); err != nil {
		t.Fatal(err)
	}
	for n := byte(61); n < 63; n++ {
		l.self.Incarnation = id(n)
		l.open()
		l.flush()
		l.lostAsItIs(f, LostCopy{Stream: f.stream, Through: 2, Confirmed: 3}, treeOf(t, l.sim, "replica-v3"))
	}
	l.ingest(f.frames[2])
	l.whole(f, 3)
}

// The closure checkpoint alone has the cut frame. The launch whose own checkpoint holds goes on
// with it as soon as the frame is back: it never confirmed what was lost.
func TestLostCopyOfAClosureCheckpoint(t *testing.T) {
	l, f := cutLab(t, 3, segment.OriginLimits{})
	l.flush()
	put(t, l.sim, copyFile(f.stream, 4), f.frames[3][:60], true)
	ref := f.ref(4)
	l.covers(&ref, nil)
	l.lostAsItIs(f, LostCopy{Stream: f.stream, Through: 3, Confirmed: 4, Cut: true}, treeOf(t, l.sim, "replica-v3"))
	l.ingest(f.frames[3])
	l.whole(f, 4)
	l.flush()
	if st := l.rcv.Status(f.stream); st.CheckpointThrough != 4 {
		t.Fatalf("%+v", st)
	}
}

// A resync takes the place of what was lost at or below its base. It does not go over a cut
// frame that waits for its origin.
func TestLostCopyAndAResync(t *testing.T) {
	for _, cut := range []int{0, 60} {
		l, f := lostLab(t, 5, 3, cut)
		last := f.ref(5)
		sources := []record.SourceCut{{Stream: f.stream, Through: 5, Last: &last}}
		policy := f.ref(1)
		policy.Kind = record.NormalReplicaPolicyKind
		plan := &stagePlan{d: record.Hash{9}, basis: policy, m: record.ClosureCheckpoint{Sources: sources}}
		before := treeOf(t, l.sim, "replica-v3")
		err := l.rcv.installCopies(t.Context(), plan)
		if cut > 0 {
			if err == nil || !strings.Contains(err.Error(), "frame 4 of the copy") || !maps.Equal(before, treeOf(t, l.sim, "replica-v3")) {
				t.Fatalf("over a cut frame: %v", err)
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		l.rcv.installed = &installedRoot{cuts: map[record.OriginStream]record.SourceCut{f.stream: sources[0]}}
		if err := l.rcv.reloadCopies(t.Context(), plan.m); err != nil {
			t.Fatal(err)
		}
		if st := l.rcv.Status(f.stream); st.State != StateOK || st.Through != 5 || len(l.rcv.Lost()) != 0 {
			t.Fatalf("%+v, lost %+v", st, l.rcv.Lost())
		}
	}
}

// A canceled look at the copy of an origin that left forgets nothing that was confirmed.
func TestCanceledLookKeepsTheHighest(t *testing.T) {
	l, f := lostLab(t, 5, 3, 0)
	c := l.rcv.streams[f.stream]
	c.src, c.err = nil, nil
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	l.rcv.loadDeparted(ctx, c)
	if c.src != nil || !slices.Equal(c.highest, []record.NormalRef{f.ref(5)}) {
		t.Fatalf("%+v", c)
	}
}

// lostByOneRead opens the copy again while one read of confirmed frame n fails, the one that
// makes a whole copy lost.
func (l *lab) lostByOneRead(f *foreign, n int) {
	l.t.Helper()
	cfg := l.rcv.cfg
	for at := 1; ; at++ {
		d := &rev45Read{Simulator: l.sim, name: copyFile(f.stream, n), at: at}
		cfg.Backend = d
		r, err := Open(l.t.Context(), cfg)
		if err != nil {
			l.t.Fatal(err)
		}
		if d.n < at {
			l.t.Fatal("no single read makes the copy lost")
		}
		if l.rcv = r; r.Status(f.stream).State == StateLost {
			return
		}
	}
}

// One failed read made a whole copy lost. The next flush reads the frame again, in the launch
// that confirmed it and in a later one, and a gap that was noted meanwhile stays one.
func TestFailedReadEndsWithTheNextFlush(t *testing.T) {
	for _, same := range []bool{true, false} {
		for _, gap := range []bool{true, false} {
			l, f := cutLab(t, 5, segment.OriginLimits{})
			l.flush()
			if !same {
				l.relaunch(61, l.own)
			}
			l.lostByOneRead(f, 5)
			if err := l.rcv.Holds(t.Context(), f.ref(1)); err == nil {
				t.Fatal("somebody may rest on a copy whose confirmed frame was not read")
			}
			f.next()
			if gap {
				f.next()
				if rep := l.ingest(f.frames[6]); rep.Action != Hole || rep.HoleAt != 6 {
					t.Fatalf("%+v", rep)
				}
			}
			l.flush()
			if st := l.rcv.Status(f.stream); gap && st.State != StateHole || !gap && st.State != StateOK || st.CheckpointThrough != 5 || len(l.rcv.Refused()) != 0 {
				t.Fatalf("same launch %v, gap %v: %+v, lost %+v", same, gap, st, l.rcv.Lost())
			}
			for n := 6; n <= len(f.frames); n++ {
				l.ingest(f.frames[n-1])
			}
			l.whole(f, len(f.frames))
			l.flush()
			if st := l.rcv.Status(f.stream); st.CheckpointThrough != uint64(len(f.frames)) {
				t.Fatalf("no checkpoint after it: %+v", st)
			}
		}
	}
}

// What a flush reads again must be the confirmed frame: another one in its place, or none,
// leaves the copy lost however often it looks.
func TestFlushEndsNoRealLoss(t *testing.T) {
	l, f := lostLab(t, 5, 3, 0)
	other := swapped(f, 4)
	want := LostCopy{Stream: f.stream, Through: 3, Confirmed: 5}
	for range 3 {
		l.flush()
		if got := l.rcv.Lost(); !slices.Equal(got, []LostCopy{want}) {
			t.Fatalf("%+v", got)
		}
	}
	l, f = lostLab(t, 4, 3, 0)
	put(t, l.sim, copyFile(f.stream, 4), other, true)
	l.relaunch(62, append(l.rcv.cfg.Earlier, l.own)...)
	want = LostCopy{Stream: f.stream, Through: 4, Confirmed: 4}
	for range 3 {
		l.flush()
		if got := l.rcv.Lost(); !slices.Equal(got, []LostCopy{want}) {
			t.Fatalf("another frame 4: %+v", got)
		}
	}
	if err := l.rcv.Holds(t.Context(), f.ref(1)); err == nil {
		t.Fatal("somebody may rest on it")
	}
}
