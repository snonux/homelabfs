package normalnode

import (
	"errors"
	"os"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/recovery/survey"
	"git.buetow.org/homelabfs/internal/recovery/takeover"
	"git.buetow.org/homelabfs/internal/replication/receiver"
	"git.buetow.org/homelabfs/internal/workstats"
)

// journalAt is the longest journal on the disk of node i that is its own, or a copy.
func (x *choosing) journalAt(i int, own bool) (dir string, j survey.Journal) {
	x.t.Helper()
	d, err := x.nodes[i].launch(nil).read(x.t.Context())
	if err != nil {
		x.t.Fatal(err)
	}
	for _, have := range d.disk.Journals {
		if mine := have.Stream.Origin == x.nodes[i].starts[0].Node; mine == own && len(have.Frames) > len(j.Frames) {
			j = have
		}
	}
	if len(j.Frames) < 4 {
		x.t.Fatalf("%d frames", len(j.Frames))
	}
	if own {
		return segment.OriginDirectory(j.Stream), j
	}
	return receiver.CopyDirectory(j.Stream), j
}

// rots changes some bytes of frame n in its place, as a disk does by itself: no size, no name and no other file says it.
func (x *choosing) rots(i int, dir string, n uint64) {
	x.t.Helper()
	f, err := x.nodes[i].disk.Open(x.t.Context(), dir+"/"+segment.FrameName(n), os.O_WRONLY, 0)
	if err != nil {
		x.t.Fatal(err)
	}
	_, err = f.WriteAt(x.t.Context(), []byte("rotten"), 40)
	if err = errors.Join(err, f.Sync(x.t.Context()), f.Close()); err != nil {
		x.t.Fatal(err)
	}
}

// A frame that rots behind S5 ends the next ask, whichever it is, as damage of that node: one of work, and one of the report, of which a node keeps
// the sum alone.
func TestAFrameThatRotsBehindS5(t *testing.T) {
	half := func(own bool) func(x *choosing) (string, uint64) {
		return func(x *choosing) (string, uint64) {
			dir, j := x.journalAt(1, own)
			return dir, uint64(len(j.Frames) / 2)
		}
	}
	report := func(x *choosing) (string, uint64) {
		d, err := x.at(1).read(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		for _, j := range d.disk.Journals {
			for n, raw := range j.Frames {
				if at, err := record.PlaceOf(raw); err == nil && segment.RecoveryKind(at.Kind) && j.Stream.Origin == x.nodes[1].starts[0].Node {
					return segment.OriginDirectory(j.Stream), uint64(n) + 1 //nolint:gosec // a small journal
				}
			}
		}
		t.Fatal("no frame of a report")
		return "", 0
	}
	for _, d := range []struct {
		name string
		at   func(x *choosing) (string, uint64)
	}{{"the own journal", half(true)}, {"a copy", half(false)}, {"the report", report}} {
		rots := func(x *choosing) {
			dir, n := d.at(x)
			x.rots(1, dir, n)
		}
		x := aWorld(t, 960)
		rots(x)
		if err := x.toM4(); err == nil {
			t.Fatalf("%s: a step up to M4 takes it", d.name)
		} else {
			t.Logf("%s: %v", d.name, err)
		}
		x = aWorld(t, 960)
		if err := x.toM4(); err != nil {
			t.Fatal(err)
		}
		y := x.installing()
		if err := y.toI3(); err != nil {
			t.Fatal(err)
		}
		z := y.activating()
		rots(x)
		for _, writes := range []bool{true, false, true} { // I3 again, the look of I4, and I3
			q := z.q.Install
			q.Writes = writes
			if _, err := z.courier().Install(t.Context(), record.ReportStored, z.self(z.nodes[1]), q); err == nil {
				t.Fatalf("%s: writes %t: it is taken", d.name, writes)
			}
			if _, err := z.courier().Install(t.Context(), record.ReportStored, z.self(z.nodes[0]), q); err != nil {
				t.Fatalf("the other node: %v", err)
			}
		}
		if _, err := z.active(record.ReportActivated, 1); err == nil {
			t.Fatalf("%s: I5 takes it", d.name)
		}
	}
}

// What a look sees of a disk ends every ask at once, also one that goes on from memory: a file that is gone, and one that another one took
// the place of.
func TestAnAskSeesADiskThatChanged(t *testing.T) {
	for name, changes := range map[string]func(x *choosing, dir string, j survey.Journal) error{
		"a file is gone": func(x *choosing, dir string, j survey.Journal) error {
			return x.nodes[1].disk.Unlink(x.t.Context(), dir+"/"+segment.FrameName(2))
		},
		"the last file is gone": func(x *choosing, dir string, j survey.Journal) error {
			return x.nodes[1].disk.Unlink(x.t.Context(), dir+"/"+segment.FrameName(uint64(len(j.Frames))))
		},
		"another file in its place": func(x *choosing, dir string, j survey.Journal) error {
			ctx, disk, name := x.t.Context(), x.nodes[1].disk, dir+"/"+segment.FrameName(2)
			if err := disk.Unlink(ctx, name); err != nil {
				return err
			}
			f, err := disk.Open(ctx, name, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o600)
			if err != nil {
				return err
			}
			raw := slices.Clone(j.Frames[1])
			raw[len(raw)-1]++
			_, err = f.WriteAt(ctx, raw, 0)
			return errors.Join(err, f.Close())
		},
	} {
		t.Run(name, func(t *testing.T) {
			x := aWorld(t, 960)
			if err := x.selects(); err != nil {
				t.Fatal(err)
			}
			dir, j := x.journalAt(1, false)
			if _, err := x.says(record.ReportRecover, 1); err != nil {
				t.Fatal(err)
			}
			if err := changes(x, dir, j); err != nil {
				t.Fatal(err)
			}
			for range 2 {
				_, err := x.says(record.ReportView, 1)
				if err == nil {
					t.Fatal("M4 takes it")
				}
				t.Log(err)
			}
		})
	}
}

// The memory of a node is that of one report, whatever it is asked: it is gone with the attempt, once the node serves, and after an hour.
func TestWhatAnAskTakesFromMemory(t *testing.T) {
	z := behindI4(t, 961)
	r := z.at(0)
	again := func(what string, whole bool) {
		t.Helper()
		before := workstats.Read()
		if _, err := z.courier().Install(t.Context(), record.ReportStored, z.self(z.nodes[0]), z.q.Install); err != nil {
			t.Fatalf("%s: %v", what, err)
		}
		did := workstats.Read().Sub(before)
		d, err := r.read(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		frames := int64(0)
		for _, j := range d.disk.Journals {
			frames += int64(len(j.Frames))
		}
		if did.FramesRead < frames || (did.FramesDecoded > frames) != whole {
			t.Errorf("%s read %d and decoded %d of %d frames", what, did.FramesRead, did.FramesDecoded, frames)
		}
	}
	again("the same ask", false)
	r.memory().disk.since = r.memory().disk.since.Add(-keptFor)
	again("an hour later", true)
	if most, took := r.memory().disk.kept.most, r.memory().disk.kept.took; took == 0 || took > most {
		t.Errorf("%d bytes of %d", took, most)
	}
	for _, s := range r.memory().disk.kept.streams {
		for n, raw := range s.frames {
			if at, err := record.PlaceOf(raw); err != nil || at.Sequence != n || segment.RecoveryKind(at.Kind) {
				t.Errorf("frame %d is kept as %d: %v", at.Sequence, n, err)
			}
		}
	}
	if _, err := z.active(record.ReportServe, 0); err != nil || r.memory().disk != nil {
		t.Fatalf("it is kept once the node serves: %v", err)
	}
	r = z.at(1)
	if r.memory().disk == nil {
		t.Fatal("nothing was kept at the other node")
	}
	r.promise.Transition = id(99)
	if r.forgetsOther(); r.memory().disk != nil {
		t.Fatal("it is kept for another attempt")
	}
}

// A disk with more than the memory takes says the same, from memory and from the disk.
func TestAskWithLittleMemory(t *testing.T) {
	x := aWorld(t, 962)
	first, err := x.says(record.ReportSelect, 0)
	if err != nil {
		t.Fatal(err)
	}
	r := x.at(0)
	all := r.memory().disk.kept.took
	for _, most := range []int64{1, all / 3, all - 1, all} {
		r.memory().choice = nil
		r.memory().disk = &reportKept{of: r.promise, since: r.memory().disk.since, kept: planKept{most: most}}
		for range 2 {
			says, err := x.says(record.ReportSelect, 0)
			if err != nil || says != first {
				t.Fatalf("with %d of %d bytes: %v %s", most, all, err, takeover.EndName(err))
			}
			if took := r.memory().disk.kept.took; took > most {
				t.Fatalf("it keeps %d of %d bytes", took, most)
			}
			r.memory().choice = nil
		}
	}
}

// Without an ask what is kept goes after a while, and an ask in between keeps it.
func TestWhatIsKeptGoesWithoutAnAsk(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := &takeoverStart{}
		has := func() bool {
			s.reporting.Lock()
			defer s.reporting.Unlock()
			return s.reports.disk != nil || s.reports.choice != nil
		}
		ask := func() {
			s.reporting.Lock()
			defer s.reporting.Unlock()
			s.reports.disk, s.reports.choice = &reportKept{}, &keptChoice{}
			s.letsGo(keptIdle)
		}
		for range 2 {
			ask()
			time.Sleep(keptIdle - time.Second)
			ask()
			time.Sleep(keptIdle - time.Second)
			if !has() {
				t.Fatal("it went although the node was asked")
			}
			if time.Sleep(2 * time.Second); has() {
				t.Fatal("it stays")
			}
		}
	})
	s := &takeoverStart{} // an ask that takes longer than that, in real time: a wait for a lock stops the clock of a bubble
	s.reporting.Lock()
	s.reports.disk = &reportKept{}
	s.letsGo(10 * time.Millisecond)
	time.Sleep(50 * time.Millisecond) // the timer waits for the end of it
	s.letsGo(time.Hour)
	s.reporting.Unlock()
	time.Sleep(5 * time.Millisecond)
	s.reporting.Lock()
	defer s.reporting.Unlock()
	if s.reports.idle.Stop(); s.reports.disk == nil && time.Since(s.reports.asked) < 10*time.Millisecond {
		t.Fatal("it went in an ask")
	}
}
