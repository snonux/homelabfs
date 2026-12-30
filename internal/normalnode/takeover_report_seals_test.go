package normalnode

// What the seals of earlier attempts and what a repair set aside say of a disk, and what a call of a report costs
// (docs/reviews/REVIEW-ad5-t8.md, F2 to F6).

import (
	"errors"
	"os"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/recovery/survey"
	"git.buetow.org/homelabfs/internal/replication/receiver"
	"git.buetow.org/homelabfs/internal/vfs"
)

// nextAttempt is a later one over the same authority.
func (s *small) nextAttempt() {
	s.promise.Transition, s.promise.Epoch, s.promise.Term = id(210), s.promise.Epoch+1, s.promise.Term+1
}

// What a seal said of the disk holds for every later attempt too, and a disk that is as it was stays without a mark.
func TestASealIsHeldAgainstTheDiskOfALaterAttempt(t *testing.T) {
	s := newSmall(t, vfs.Lose, vfs.Lose)
	s.seals()
	s.nextAttempt()
	if out := s.seals(); out.Set.Unknown() {
		t.Fatal(out.Report.Disk.Mark)
	}
	s.promise.Transition, s.promise.Epoch = id(211), s.promise.Epoch+1
	old, err := vfs.NewSimulator(vfs.Config{})
	if err != nil {
		t.Fatal(err)
	}
	own, err := NewSharedJournals(old, s.limits).Journal(t.Context(), s.work)
	if err != nil {
		t.Fatal(err)
	}
	for k := uint64(1); k <= 3; k++ {
		if _, err := own.Append(t.Context(), ownFrame(t, s.work, k)); err != nil {
			t.Fatal(err)
		}
	}
	s.disk = old
	if out := s.seals(); !out.Set.Unknown() {
		t.Fatal("the disk was set back behind two reports, and there is no mark")
	}
}

// A copy of another report was cut behind this node's own whole one. Under the next attempt that is no lost work, before
// a repair and after it.
func TestACutForwardMarksNoLaterAttempt(t *testing.T) {
	other := newSmallOf(t, id(4), vfs.Lose, vfs.Lose).seals().Set
	for _, repaired := range []bool{false, true} {
		s := newSmall(t, vfs.Lose, vfs.Lose)
		r := s.launch(nil)
		if _, err := r.seal(t.Context()); err != nil {
			t.Fatal(err)
		}
		kept, err := r.forward(t.Context(), other.Frames)
		if err != nil {
			t.Fatal(err)
		}
		s.cutTo(s.at(r.own(), kept.Refs[len(kept.Refs)-1].Sequence), 60)
		if repaired {
			reviewT8Aside(t, s, r.own())
		}
		s.nextAttempt()
		if out := s.seals(); out.Set.Unknown() {
			t.Fatalf("repaired %v: %s", repaired, out.Report.Disk.Mark)
		}
	}
}

// A report is cut at each sync, in a frame or in the seal of an instance, and the end is set aside. No work is lost.
func TestARepairedReportHasNoMark(t *testing.T) {
	frames, seals := 0, 0
	for at := 1; ; at++ {
		s := newSmall(t, vfs.Tear, vfs.Keep)
		if _, cut := s.interrupted(false, at); !cut {
			break
		}
		s.crash()
		end, err := segment.FindOwnCutEnd(t.Context(), s.disk, s.empty, s.limits)
		if err != nil || end == nil {
			continue // zeros in it, or whole
		}
		if end.Seal {
			seals++
		} else {
			frames++
		}
		reviewT8Aside(t, s, s.empty)
		s.whole(at)
	}
	if frames == 0 {
		t.Fatal("no frame was cut")
	}
	if seals == 0 { // the disk model may tear none: the name of one says the same
		if place, ok := segment.AsidePlace("x00000000000000000001.00.partial"); !ok || place == 0 {
			t.Fatal(place, ok)
		}
	}
}

// Work that was set aside is a mark, also beside the seal of a later launch; so is a name that nobody knows.
func TestAnEndOfWorkThatWasSetAsideIsAMark(t *testing.T) {
	s := newSmall(t, vfs.Lose, vfs.Lose)
	s.cutTo(s.at(s.work, 4), 60)
	reviewT8Aside(t, s, s.work)
	for range 2 {
		if out := s.seals(); !out.Set.Unknown() {
			t.Fatal("no mark")
		}
		s.nextAttempt()
	}
	for _, name := range []string{"note", "x1.partial", "s1.partial", "a00000000000000000001.partial"} {
		if place, ok := segment.AsidePlace(name); ok {
			t.Errorf("%s has place %d", name, place)
		}
	}
}

// A damaged seal of another attempt is refused by its name: what it said of the disk is not known.
func TestADamagedSealOfAnEarlierAttempt(t *testing.T) {
	s := newSmall(t, vfs.Lose, vfs.Lose)
	s.seals()
	seals := reportSeals{s.control, s.promise.Transition}
	names, err := namesIn(t.Context(), s.control, seals.dir())
	if err != nil {
		t.Fatal(err)
	}
	reviewT8Overwrite(t, s.control, seals.dir()+"/"+names[0], 40, []byte{0xff, 0xff})
	s.nextAttempt()
	if _, err := s.launch(nil).seal(t.Context()); !errors.Is(err, errSealDamaged) {
		t.Fatal(err)
	}
}

// The bound is of the work. A disk that is just below it reports, repeats that and keeps the reports of others.
func TestAReportCountsNoReport(t *testing.T) {
	other := newSmallOf(t, id(4), vfs.Lose, vfs.Lose).seals().Set
	s := newSmall(t, vfs.Lose, vfs.Lose)
	var work int64
	for _, raw := range s.frames() {
		work += record.WorkOf(raw)
	}
	r := s.launch(nil)
	r.most = work - 1
	if _, err := r.seal(t.Context()); !errors.Is(err, survey.ErrTooLarge) {
		t.Fatal(err)
	}
	var first survey.Set
	for range 3 {
		r := s.launch(nil)
		r.most, r.mostReports = work, maxSealed
		out, err := r.seal(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if first.Refs == nil {
			first = out.Set
		} else if !slices.Equal(first.Refs, out.Set.Refs) {
			t.Fatal("another report")
		}
		if _, err := r.forward(t.Context(), other.Frames); err != nil {
			t.Fatal(err)
		}
	}
}

// The reports have a bound of their own (C2 of the review of the cures). Those of attempts that are over take next to
// nothing of it. A report that would be above is refused before a byte of it is written, this node's own or another one.
func TestTheRoomForReports(t *testing.T) {
	s := newSmall(t, vfs.Lose, vfs.Lose)
	size := func(set survey.Set) (n int64) {
		for _, raw := range set.Frames {
			n += int64(len(raw))
		}
		return n
	}
	var r *nodeReport
	var written, last int64
	for k := range 16 { // each by a launch of its own, so that the reports grow
		s.promise.Transition, s.promise.Epoch = id(byte(210+k)), s.promise.Epoch+1
		r = s.launch(nil)
		out, err := r.seal(t.Context())
		if err != nil {
			t.Fatal(k, err)
		}
		last = size(out.Set)
		written += 2 * last // the seal too
	}
	d, err := r.read(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	all, names := maxSealed-d.room, maxNames-d.names
	if before := written - 2*last; all != 2*last || names == 0 || names > before/3 { // the more starts, the less of it
		t.Fatalf("a look keeps %d and %d bytes of %d, and the last report has %d", all, names, written, last)
	}
	o := newSmallOf(t, id(4), vfs.Lose, vfs.Lose)
	o.promise = s.promise
	other, before := o.seals().Set, len(s.frames())
	r.mostReports, r.remembers = all+size(other)-1, nil
	if _, err := r.forward(t.Context(), other.Frames); !errors.Is(err, errReportRoom) || !errors.Is(err, survey.ErrTooLarge) {
		t.Fatal(err)
	}
	if n := len(s.frames()); n != before {
		t.Fatalf("%d frames of a report that has no room", n-before)
	}
	r.mostReports, r.remembers = all-1, nil
	if _, err := r.seal(t.Context()); !errors.Is(err, errReportRoom) {
		t.Fatal(err)
	}
	r.mostReports, r.mostNames, r.remembers = all+size(other), names-1, nil
	if _, err := r.seal(t.Context()); !errors.Is(err, errReportNames) || !errors.Is(err, survey.ErrTooLarge) {
		t.Fatal(err)
	}
	r.mostNames, r.remembers = names, nil
	if _, err := r.forward(t.Context(), other.Frames); err != nil {
		t.Fatal(err)
	}
}

// One launch syncs what was there once, and keeps the reports of others without another look at the disk.
func TestAForwardUsesTheLookOfTheReport(t *testing.T) {
	other, third := newSmallOf(t, id(4), vfs.Lose, vfs.Lose).seals().Set, newSmallOf(t, id(3), vfs.Lose, vfs.Lose).seals().Set
	s := newSmall(t, vfs.Lose, vfs.Lose)
	name, reads := s.at(s.work, 2), 0
	var disk *reviewT3Disk
	r := s.launch(func(d *vfs.Simulator) segment.Backend {
		if d == s.control {
			return d
		}
		disk = &reviewT3Disk{Backend: d, look: func(n string) error {
			if n == name {
				reads++
			}
			return nil
		}}
		return disk
	})
	calls := func(do func() error) (read, synced int) {
		t.Helper()
		reads, disk.writes = 0, nil
		if err := do(); err != nil {
			t.Fatal(err)
		}
		for _, w := range disk.writes {
			if w == "open "+name {
				synced++
			}
		}
		return reads, synced
	}
	seal := func() error { _, err := r.seal(t.Context()); return err }
	if _, synced := calls(seal); synced != 1 {
		t.Fatalf("the report synced frame 2 %d times", synced)
	}
	if _, synced := calls(seal); synced != 0 {
		t.Fatalf("its repeat synced frame 2 %d times", synced)
	}
	for range 2 {
		for _, set := range []survey.Set{other, third} {
			if read, _ := calls(func() error { _, err := r.forward(t.Context(), set.Frames); return err }); read != 0 {
				t.Fatalf("a forward read frame 2 %d times", read)
			}
		}
	}
	s.keeps([]survey.Set{other, third})
	s.nextAttempt()
	r.promise = s.promise // the same launch, asked for another attempt: the look before says nothing of it
	if _, err := r.forward(t.Context(), other.Frames); err == nil {
		t.Fatal("a report of the attempt before is kept for this one")
	}
	if _, err := r.reported(t.Context()); !errors.Is(err, errNoReport) {
		t.Fatal(err)
	}
}

// A frame that this node got behind the look of its report is no longer lacking.
func TestWhatAForwarderLacksIsLookedForNow(t *testing.T) {
	other := newSmallOf(t, id(4), vfs.Lose, vfs.Lose).seals().Set
	s := newSmall(t, vfs.Lose, vfs.Lose)
	r := s.launch(nil)
	if _, err := r.seal(t.Context()); err != nil {
		t.Fatal(err)
	}
	lacks := func() []record.NormalRef {
		t.Helper()
		out, err := r.forward(t.Context(), other.Frames)
		if err != nil {
			t.Fatal(err)
		}
		return out.Lacks
	}
	if got := lacks(); len(got) != 1 {
		t.Fatal(got)
	}
	s.copies(originStream(s.auth, id(4), id(61)), 4)
	if got := lacks(); len(got) != 0 {
		t.Fatal(got)
	}
}

// copies puts the first n frames of a journal of another node into this disk, as its receiver does.
func (s *small) copies(stream record.OriginStream, n uint64) {
	s.t.Helper()
	dir := ""
	for _, part := range strings.Split(receiver.CopyDirectory(stream), "/") {
		dir = strings.TrimPrefix(dir+"/"+part, "/")
		if err := s.disk.Mkdir(s.t.Context(), dir, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
			s.t.Fatal(err)
		}
	}
	for k := uint64(1); k <= n; k++ {
		f, err := s.disk.Open(s.t.Context(), dir+"/"+segment.FrameName(k), os.O_CREATE|os.O_RDWR, 0o600)
		if err != nil {
			s.t.Fatal(err)
		}
		_, err = f.WriteAt(s.t.Context(), ownFrame(s.t, stream, k), 0)
		if err := errors.Join(err, f.Sync(s.t.Context()), f.Close()); err != nil {
			s.t.Fatal(err)
		}
	}
}

// What a look counts for the plan is what the report then reads, of which it counts no report.
func TestThePlanCountsWhatAReportReads(t *testing.T) {
	s := newSmall(t, vfs.Lose, vfs.Lose)
	other := originStream(s.auth, id(4), id(61))
	s.copies(other, 2)
	work := record.WorkOf(ownFrame(t, other, 1)) + record.WorkOf(ownFrame(t, other, 2))
	for _, raw := range s.frames() {
		work += record.WorkOf(raw)
	}
	if d := s.launch(nil).look(t.Context()); d.work != work || len(d.wrote) != 1 || d.self != id(2) || d.reports() != nil {
		t.Fatalf("%d bytes, not %d; %d launches, %v", d.work, work, len(d.wrote), d.reports())
	}
	r := s.launch(nil)
	r.most = work
	if _, err := r.seal(t.Context()); err != nil {
		t.Fatal(err)
	}
	if d := s.launch(nil).look(t.Context()); d.work != work {
		t.Fatalf("behind the report it is %d bytes, not %d", d.work, work)
	}
}
