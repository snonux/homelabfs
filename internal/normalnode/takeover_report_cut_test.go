package normalnode

// A kill and a power cut at each sync of a report, and the ends that they leave (task ad5, T8).

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/recovery/survey"
	"git.buetow.org/homelabfs/internal/replication/receiver"
	"git.buetow.org/homelabfs/internal/vfs"
)

// small is node C with four frames of work in one journal and none in another.
type small struct {
	*reported
	work, empty record.OriginStream
}

func newSmall(t *testing.T, loss, names vfs.LossMode) *small {
	return newSmallOf(t, id(2), loss, names)
}

func newSmallOf(t *testing.T, node record.UUID, loss, names vfs.LossMode) *small {
	t.Helper()
	disk, err := vfs.NewSimulator(vfs.Config{Seed: 5, DataLoss: loss, NamespaceLoss: names})
	if err != nil {
		t.Fatal(err)
	}
	a := newHeldNode(t, nil).auth
	before := record.Launch{Node: node, Incarnation: id(98)} // as ownFrame has it
	s := &small{reported: newReported(t, a, disk, before), work: originStream(a, node, id(61)), empty: originStream(a, node, id(62))}
	if s.control, err = vfs.NewSimulator(vfs.Config{Seed: 6, DataLoss: loss, NamespaceLoss: names}); err != nil {
		t.Fatal(err)
	}
	for n := byte(1); n <= 3; n++ { // starts that wrote nothing: a record each
		s.starts = append(s.starts, record.Launch{Node: node, Incarnation: id(100 + n)})
	}
	s.limits = segment.OriginLimits{Instance: segment.Limits{Segments: 3}, Instances: 64} // so that the report rolls, too
	j := NewSharedJournals(disk, s.limits)
	if _, err := j.Journal(t.Context(), s.empty); err != nil {
		t.Fatal(err)
	}
	own, err := j.Journal(t.Context(), s.work)
	if err != nil {
		t.Fatal(err)
	}
	for n := uint64(1); n <= 4; n++ {
		if _, err := own.Append(t.Context(), ownFrame(t, s.work, n)); err != nil {
			t.Fatal(err)
		}
	}
	return s
}

// interrupted seals in a launch whose journal disk, or whose control directory, goes at the sync number at. done is
// false once no sync has that number.
func (s *small) interrupted(control bool, at int) (out SealedReport, done bool) {
	s.t.Helper()
	p := &power{at: at}
	r := s.launch(func(d *vfs.Simulator) segment.Backend {
		if (d == s.control) != control {
			return d
		}
		p.Simulator = d
		return p
	})
	r.current = s.empty.Journal // it goes on in a journal that is there, so that all of its frames have a name
	out, err := r.seal(s.t.Context())
	if err == nil {
		return out, false
	}
	if !errors.Is(err, errPowerGone) {
		s.t.Fatal(err)
	}
	return out, true
}

// Whatever the cut left, the next launch reports the whole disk without a mark, and its report outlives the next cut.
// Only where the file of a cut frame has bytes that nobody wrote, zeros of a hole in this model, hb5's rule takes it
// for damage: then there is no report, and a person looks.
func TestAReportCutAtEachSync(t *testing.T) {
	for _, m := range []struct {
		name        string
		loss, names vfs.LossMode
		kill        bool
	}{
		{"lose", vfs.Lose, vfs.Lose, false}, {"keep", vfs.Keep, vfs.Keep, false}, {"tear", vfs.Tear, vfs.Keep, false},
		{"names first", vfs.Lose, vfs.Keep, false}, {"kill", vfs.Lose, vfs.Lose, true},
	} {
		for _, control := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, control %v", m.name, control), func(t *testing.T) {
				at, damaged := 1, 0
				for ; ; at++ {
					s := newSmall(t, m.loss, m.names)
					if _, cut := s.interrupted(control, at); !cut {
						break
					}
					if !m.kill {
						s.crash()
					}
					if m.loss == vfs.Tear && s.damaged() {
						damaged++
						continue
					}
					s.whole(at)
				}
				if at < 4 || damaged > at/3 {
					t.Fatalf("%d syncs, %d of them damaged", at-1, damaged)
				}
			})
		}
	}
}

func (s *small) damaged() bool {
	s.t.Helper()
	_, err := s.launch(nil).seal(s.t.Context())
	if err != nil && (!errors.Is(err, ErrReportDisk) || !errors.Is(err, segment.ErrNotCutOff)) {
		s.t.Fatal(err)
	}
	return err != nil
}

func (s *small) whole(at int) {
	s.t.Helper()
	out := s.seals()
	if out.Set.Unknown() || out.Report.Disk.Mark != "" {
		s.t.Fatalf("sync %d: a mark: %q", at, out.Report.Disk.Mark)
	}
	if through, named := out.Set.Through(s.work); !named || through != 4 {
		s.t.Fatalf("sync %d: the work up to %d", at, through)
	}
	s.crash()
	again := s.seals()
	if !slices.Equal(again.Set.Refs, out.Set.Refs) {
		s.t.Fatalf("sync %d: a report that was told of is gone, and there is another one", at)
	}
}

// The same for what a node keeps of the report of another one: each frame is there once in the end.
func TestAForwardCutAtEachSync(t *testing.T) {
	other := newSmallOf(t, id(4), vfs.Lose, vfs.Lose).seals().Set
	for name, m := range map[string]struct {
		loss vfs.LossMode
		kill bool
	}{"lose": {vfs.Lose, false}, "keep": {vfs.Keep, false}, "tear": {vfs.Tear, false}, "kill": {vfs.Lose, true}} {
		t.Run(name, func(t *testing.T) {
			at, damaged := 1, 0
			for ; ; at++ {
				s := newSmall(t, m.loss, min(m.loss, vfs.Keep))
				own := s.seals().Set
				if !s.forwardCut(other, at) {
					break
				}
				if !m.kill {
					s.crash()
				}
				if m.loss == vfs.Tear && s.damaged() {
					damaged++
					continue
				}
				for range 2 {
					if _, err := s.launch(nil).forward(t.Context(), other.Frames); err != nil {
						t.Fatalf("sync %d: %v", at, err)
					}
					s.crash()
				}
				s.keeps([]survey.Set{own, other})
			}
			if at < 6 || damaged > at/3 {
				t.Fatalf("%d syncs, %d of them damaged", at-1, damaged)
			}
		})
	}
}

// forwardCut keeps other in a launch whose disk goes at sync number at, and tells whether it went.
func (s *small) forwardCut(other survey.Set, at int) bool {
	s.t.Helper()
	p := &power{at: at}
	r := s.launch(func(d *vfs.Simulator) segment.Backend {
		if d == s.control {
			return d
		}
		p.Simulator = d
		return p
	})
	_, err := r.forward(s.t.Context(), other.Frames)
	if err != nil && !errors.Is(err, errPowerGone) {
		s.t.Fatal(err)
	}
	return err != nil
}

// at is the file of frame n of stream.
func (s *small) at(stream record.OriginStream, n uint64) string {
	return segment.OriginDirectory(stream) + "/" + segment.FrameName(n)
}

// cutTo leaves the first n bytes of a file.
func (s *small) cutTo(name string, n int64) {
	s.t.Helper()
	f, err := s.disk.Open(s.t.Context(), name, os.O_RDWR, 0)
	if err != nil {
		s.t.Fatal(err)
	}
	if err := errors.Join(f.Truncate(s.t.Context(), n), f.Sync(s.t.Context()), f.Close()); err != nil {
		s.t.Fatal(err)
	}
}

// The beginning of a report frame at the end of a journal is no lost work, as long as the seal says so.
func TestACutReportFrameIsNoMark(t *testing.T) {
	for name, c := range map[string]struct {
		mark  bool
		spoil func(s *small)
	}{
		"with its seal":    {false, func(*small) {}},
		"without the seal": {true, func(s *small) { s.control = newSmall(s.t, vfs.Lose, vfs.Lose).control }},
		"work was cut off": {true, func(s *small) { s.cutTo(s.at(s.work, 4), 50) }},
	} {
		for _, length := range []int64{1, 60, 300} {
			t.Run(fmt.Sprint(name, length), func(t *testing.T) {
				s := newSmall(t, vfs.Lose, vfs.Lose)
				r := s.launch(nil)
				r.current = s.empty.Journal
				out, err := r.seal(t.Context())
				if err != nil {
					t.Fatal(err)
				}
				last := out.Set.Refs[len(out.Set.Refs)-1].Sequence
				if last < 2 || len(out.Set.Frames[last-1]) <= int(length) {
					t.Fatalf("%d frames", last)
				}
				s.cutTo(s.at(s.empty, last), length)
				c.spoil(s)
				next := s.seals()
				if next.Set.Unknown() != c.mark || (next.Report.Disk.Mark != "") != c.mark {
					t.Fatalf("mark %q", next.Report.Disk.Mark)
				}
				if again := s.seals(); !slices.Equal(again.Set.Refs, next.Set.Refs) || again.Set.Unknown() != c.mark {
					t.Fatal("a later launch says something else")
				}
			})
		}
	}
}

// Each trace of a lost own frame makes the report UNKNOWN, and a repair does not take that away.
func TestWhatMarksAReport(t *testing.T) {
	leaves := func(name string) func(*small) {
		return func(s *small) {
			dir := ""
			for _, part := range strings.Split(filepath.Dir(name), "/") {
				dir = strings.TrimPrefix(dir+"/"+part, "/")
				if err := s.disk.Mkdir(s.t.Context(), dir, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
					s.t.Fatal(err)
				}
			}
			f, err := s.disk.Open(s.t.Context(), name, os.O_CREATE|os.O_RDWR, 0o600)
			if err != nil {
				s.t.Fatal(err)
			}
			_ = f.Close()
		}
	}
	a := newHeldNode(t, nil).auth
	work, empty := originStream(a, id(2), id(61)), originStream(a, id(2), id(62))
	for name, spoil := range map[string]func(*small){
		"a cut end":                  func(s *small) { s.cutTo(s.at(work, 4), 50) },
		"an end that was set aside":  leaves(segment.TornEvidenceDirectory(work) + "/s1.partial"),
		"a suffix that was set back": leaves(segment.SuffixEvidenceDirectory(empty) + "/s1.frame"),
		"the note of a loss":         leaves(receiver.LostRoot + "/note"),
	} {
		t.Run(name, func(t *testing.T) {
			s := newSmall(t, vfs.Lose, vfs.Lose)
			spoil(s)
			out := s.seals()
			if !out.Set.Unknown() || out.Report.Disk.Mark == "" {
				t.Fatalf("no mark: %q", out.Report.Disk.Mark)
			}
			if again := s.seals(); !slices.Equal(again.Set.Refs, out.Set.Refs) {
				t.Fatal("a second report")
			}
		})
	}
}

// What is only not known now is no report. Nothing is written, and the next try can go well.
func TestADiskThatCannotBeReadIsNoReport(t *testing.T) {
	s := newSmall(t, vfs.Lose, vfs.Lose)
	broken := errors.New("a read error")
	bad := true
	r := s.launch(func(d *vfs.Simulator) segment.Backend {
		if d == s.control {
			return d
		}
		return &reviewT3Disk{Backend: d, look: func(name string) error {
			if bad && name == s.at(s.work, 2) {
				return broken
			}
			return nil
		}}
	})
	if _, err := r.seal(t.Context()); !errors.Is(err, ErrReportDisk) || !errors.Is(err, broken) {
		t.Fatal(err)
	}
	if got := len(s.frames()); got != 4 {
		t.Fatalf("%d frames", got)
	}
	bad = false
	if _, err := r.seal(t.Context()); err != nil {
		t.Fatal(err)
	}
}

// A journal that is damaged within is none that a cut left: no report, until a person has looked.
func TestADamagedJournalIsNoReport(t *testing.T) {
	s := newSmall(t, vfs.Lose, vfs.Lose)
	s.cutTo(s.at(s.work, 2), 50)
	if _, err := s.launch(nil).seal(t.Context()); !errors.Is(err, ErrReportDisk) {
		t.Fatal(err)
	}
}

// A disk without any own journal is one that lost it, or whose node never served. An empty report would say that
// there was nothing.
func TestNoOwnJournalIsNoReport(t *testing.T) {
	s := newSmall(t, vfs.Lose, vfs.Lose)
	var err error
	if s.disk, err = vfs.NewSimulator(vfs.Config{}); err != nil {
		t.Fatal(err)
	}
	for range 2 { // the first refusal leaves no journal that would let the second try pass
		if _, err := s.launch(nil).seal(t.Context()); !errors.Is(err, ErrNoOwnJournal) {
			t.Fatal(err)
		}
	}
}

// Behind its report a launch writes no work, in no journal of the authority, also one that it opens later.
func TestNoWorkBehindTheReport(t *testing.T) {
	s := newSmall(t, vfs.Lose, vfs.Lose)
	r := s.launch(nil)
	early, err := r.journals.Journal(t.Context(), s.empty)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.seal(t.Context()); err != nil {
		t.Fatal(err)
	}
	late, err := r.journals.Journal(t.Context(), s.work)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := early.Append(t.Context(), ownFrame(t, s.empty, 1)); !errors.Is(err, segment.ErrWorkEnded) {
		t.Fatal(err)
	}
	if _, err := late.Append(t.Context(), ownFrame(t, s.work, 5)); !errors.Is(err, segment.ErrWorkEnded) {
		t.Fatal(err)
	}
}

// Work behind the report, by a daemon that did not know of it, makes the report worth nothing.
func TestWorkBehindTheReportBreaksIt(t *testing.T) {
	s := newSmall(t, vfs.Lose, vfs.Lose)
	s.seals()
	own, err := NewSharedJournals(s.disk, s.limits).Journal(t.Context(), s.work)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := own.Append(t.Context(), ownFrame(t, s.work, 5)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.launch(nil).seal(t.Context()); !errors.Is(err, survey.ErrBroken) {
		t.Fatal(err)
	}
}
