package normalnode

// Independent review of T8a (docs/reviews/REVIEW-ad5-t8.md). A test whose name ends in F and a number shows that finding:
// it says what should hold and fails until the finding is cured. The others are attacks that found nothing.

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/replication/receiver"
	"git.buetow.org/homelabfs/internal/vfs"
)

func reviewT8Must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// reviewT8Overwrite puts raw at the offset of a file and syncs it.
func reviewT8Overwrite(t *testing.T, disk segment.Backend, name string, at int64, raw []byte) {
	t.Helper()
	f, err := disk.Open(t.Context(), name, os.O_RDWR, 0)
	reviewT8Must(t, err)
	_, err = f.WriteAt(t.Context(), raw, at)
	reviewT8Must(t, errors.Join(err, f.Sync(t.Context()), f.Close()))
}

// reviewT8Earlier gives a node that is not installed yet a journal of an earlier launch with four frames.
func reviewT8Earlier(t *testing.T) (*heldNode, *Node, *reviewT3Disk, record.OriginStream) {
	t.Helper()
	h, n := inRoleOn(t, roleC, newStoreDisk(t, vfs.Config{}))
	js := n.repl.roles.cfg.Journals.(*SharedJournals)
	disk := &reviewT3Disk{Backend: js.backend}
	n.journal = disk
	stream := originStream(h.auth, id(2), id(61))
	own, err := NewSharedJournals(js.backend, segment.OriginLimits{}).Journal(t.Context(), stream)
	reviewT8Must(t, err)
	for k := uint64(1); k <= 4; k++ {
		_, err := own.Append(t.Context(), ownFrame(t, stream, k))
		reviewT8Must(t, err)
	}
	// A frame that names a slot of the authority, as each node has that served: the look for earlier data passes by it.
	ofA := originStream(h.auth, h.auth.Sequencer.Node, id(63))
	grant := record.NormalRef{Stream: ofA, Sequence: 1, Creator: h.auth.Sequencer, Kind: record.NormalGrantKind, SHA256: record.Hash{1}}
	raw, err := record.EncodeNormal(record.NormalRecord{Stream: ofA, Sequence: 1, Operation: id(42), Creator: h.auth.Sequencer, Payload: record.MemoryAcceptance{Grant: grant,
		Slot: record.OrderedSlot{Authority: h.hash(), Sequencer: h.auth.Sequencer, Serial: 7}, Origin: stream, Recipient: h.auth.Sequencer, Phase: 1, Target: grant, Dependencies: []record.NormalRef{grant}}})
	reviewT8Must(t, err)
	dir := ""
	for _, part := range strings.Split(receiver.CopyDirectory(ofA), "/") {
		dir = strings.TrimPrefix(dir+"/"+part, "/")
		if err := js.backend.Mkdir(t.Context(), dir, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
			t.Fatal(err)
		}
	}
	f, err := js.backend.Open(t.Context(), dir+"/"+segment.FrameName(1), os.O_CREATE|os.O_RDWR, 0o600)
	reviewT8Must(t, err)
	_, err = f.WriteAt(t.Context(), raw, 0)
	reviewT8Must(t, errors.Join(err, f.Sync(t.Context()), f.Close()))
	alone(t, n)
	h.grants.say(nil)
	return h, n, disk, stream
}

// F1. One frame of an earlier launch's journal does not read. Without the new look such a node is installed (the first
// case hands it an empty answer, as the code before T8 did); its catch-up doubts its copies and releases nothing. With
// the look it is never installed again, though etcd says that nobody ever began an attempt.
func TestReviewT8ADamagedOldJournalHoldsTheNodeF1(t *testing.T) {
	for _, before := range []bool{true, false} {
		for name, damage := range map[string]func(*testing.T, *reviewT3Disk, string){
			"a bit": func(t *testing.T, d *reviewT3Disk, dir string) {
				reviewT8Overwrite(t, d.Backend, dir+segment.FrameName(2), 90, []byte{0xff, 0xff})
			},
			"zeros at the end of the last write": func(t *testing.T, d *reviewT3Disk, dir string) {
				reviewT8Overwrite(t, d.Backend, dir+segment.FrameName(4), 100, make([]byte, 60))
			},
		} {
			t.Run(fmt.Sprintf("%s, before T8 %v", name, before), func(t *testing.T) {
				h, n, disk, stream := reviewT8Earlier(t)
				damage(t, disk, segment.OriginDirectory(stream)+"/")
				if before {
					n.takeover.streams = map[record.Hash][]record.TransitionPromise{h.hash(): nil}
				}
				ok, err := n.InstallAuthority()
				if !ok {
					s := n.AdminNotInstalled()
					t.Errorf("not installed: %v\nthe status: %s, floor %s, needs %q", err, s.Reason, s.Floor, s.Needs)
				}
			})
		}
	}
}

// F1, its cost: how often each try to install, one in five seconds, reads a frame of the old journal, at a node that is
// held by the damaged one. The look for earlier data, which is as old as the node, reads it once.
func TestReviewT8EveryTryReadsTheJournalsAgainF1(t *testing.T) {
	_, n, disk, stream := reviewT8Earlier(t)
	reads, dir := 0, segment.OriginDirectory(stream)+"/"
	disk.look = func(s string) error {
		if s == dir+segment.FrameName(2) {
			reads++
		}
		return nil
	}
	reviewT8Overwrite(t, disk.Backend, dir+segment.FrameName(4), 100, make([]byte, 60))
	var each []int
	for range 4 {
		reads = 0
		_, _ = n.InstallAuthority()
		each = append(each, reads)
	}
	t.Logf("reads of frame 2 in each try: %v", each)
	if each[3] > 1 {
		t.Errorf("try 4 still reads the whole journal")
	}
}

// What the look costs a healthy node at its start.
func TestReviewT8AHealthyNodeStillStarts(t *testing.T) {
	_, n, disk, stream := reviewT8Earlier(t)
	reads := 0
	disk.look = func(s string) error {
		if s == segment.OriginDirectory(stream)+"/"+segment.FrameName(2) {
			reads++
		}
		return nil
	}
	if ok, err := n.InstallAuthority(); !ok {
		t.Fatal(err)
	}
	t.Logf("%d reads of frame 2, one of them by the look for earlier data", reads)
}

// F2. The disk is set back to before the report, and the control directory is not. The seal there says that the
// journal had four frames, three are left, and the next report says three without a mark.
func TestReviewT8ADiskSetBackBehindItsSealF2(t *testing.T) {
	s := newSmall(t, vfs.Lose, vfs.Lose)
	first := s.seals()
	if through, _ := first.Set.Through(s.work); through != 4 {
		t.Fatal(through)
	}
	old, err := vfs.NewSimulator(vfs.Config{})
	reviewT8Must(t, err)
	own, err := NewSharedJournals(old, s.limits).Journal(t.Context(), s.work)
	reviewT8Must(t, err)
	for k := uint64(1); k <= 3; k++ {
		_, err := own.Append(t.Context(), ownFrame(t, s.work, k))
		reviewT8Must(t, err)
	}
	s.disk = old
	out, err := s.launch(nil).seal(t.Context())
	if err != nil {
		return
	}
	if through, _ := out.Set.Through(s.work); through < 4 && !out.Set.Unknown() {
		t.Errorf("a second report for one attempt: work up to %d without a mark, and a seal here says 4", through)
	}
}

// reviewT8Cut leaves a launch that was cut within the first frame of its report in the journal s.empty.
func reviewT8Cut(t *testing.T) *small {
	t.Helper()
	s := newSmall(t, vfs.Lose, vfs.Lose)
	r := s.launch(nil)
	r.current = s.empty.Journal
	out, err := r.seal(t.Context())
	reviewT8Must(t, err)
	s.cutTo(s.at(s.empty, out.Set.Refs[len(out.Set.Refs)-1].Sequence), 60)
	return s
}

// F3. A crash cut the report of one attempt. The controller is over with it, and a later attempt asks. The seal that
// says what the cut frame was is that of the first attempt, and nobody reads it.
func TestReviewT8ACutReportMarksTheNextAttemptF3(t *testing.T) {
	s := reviewT8Cut(t)
	s.promise.Transition, s.promise.Epoch, s.promise.Term = id(210), s.promise.Epoch+1, s.promise.Term+1
	out := s.seals()
	if out.Set.Unknown() {
		t.Errorf("no work is lost, and the report of the next attempt is UNKNOWN for good: %s", out.Report.Disk.Mark)
	}
}

// reviewT8Aside does what journal-repair-tail does.
func reviewT8Aside(t *testing.T, s *small, stream record.OriginStream) {
	t.Helper()
	end, err := segment.FindOwnCutEnd(t.Context(), s.disk, stream, s.limits)
	if err != nil || end == nil {
		t.Fatal(end, err)
	}
	reviewT8Must(t, segment.SetOwnCutEndAside(t.Context(), s.disk, s.limits, *end, strings.TrimSuffix(end.Path, "partial")+"note.json", []byte("{}\n")))
}

// F4. The plan of such a node says "The command journal-repair-tail sets that end aside". Whoever does so makes a cut
// report frame a mark, and a whole report that another node may hold already worthless.
func TestReviewT8ARepairSpoilsTheReportF4(t *testing.T) {
	t.Run("a cut report", func(t *testing.T) {
		s := reviewT8Cut(t)
		reviewT8Aside(t, s, s.empty)
		if out := s.seals(); out.Set.Unknown() {
			t.Errorf("no work is lost: %s", out.Report.Disk.Mark)
		}
	})
	t.Run("a cut copy behind a whole report", func(t *testing.T) {
		other := newSmallOf(t, id(4), vfs.Lose, vfs.Lose).seals().Set
		s := newSmall(t, vfs.Lose, vfs.Lose)
		own := s.seals()
		r := s.launch(nil)
		kept, err := r.forward(t.Context(), other.Frames)
		reviewT8Must(t, err)
		s.cutTo(s.at(r.own(), kept.Refs[len(kept.Refs)-1].Sequence), 60)
		if _, err := s.launch(nil).seal(t.Context()); err != nil {
			t.Fatal("before the repair: ", err)
		}
		reviewT8Aside(t, s, r.own())
		if again, err := s.launch(nil).seal(t.Context()); err != nil || !slices.Equal(again.Set.Refs, own.Set.Refs) {
			t.Errorf("behind it: %v", err)
		}
	})
}

// Every change of the frames of a report other than none is refused: a frame left out, doubled, moved, or cut, a bit in
// each eighth byte, and a frame of another report in its place.
func TestReviewT8AnAlteredReportIsRefused(t *testing.T) {
	s := newSmallOf(t, id(4), vfs.Lose, vfs.Lose).seals().Set
	b := newSmall(t, vfs.Lose, vfs.Lose)
	b.seals()
	r := b.launch(nil)
	before := len(b.frames())
	refused := func(what string, frames [][]byte) {
		t.Helper()
		if _, err := r.forward(t.Context(), frames); err == nil {
			t.Fatalf("%s is kept", what)
		}
	}
	refused("nothing", nil)
	n := len(s.Frames)
	for i := range n {
		refused(fmt.Sprintf("without %d", i), slices.Delete(slices.Clone(s.Frames), i, i+1))
		refused(fmt.Sprintf("%d twice", i), slices.Insert(slices.Clone(s.Frames), i, s.Frames[i]))
		for k := range n {
			if k == i {
				continue
			}
			moved := slices.Clone(s.Frames)
			moved[i], moved[k] = moved[k], moved[i]
			refused("moved", moved)
		}
		bad := slices.Clone(s.Frames)
		bad[i] = bad[i][:len(bad[i])-1]
		refused("cut", bad)
	}
	for k := 0; k < len(s.Frames[n-1]); k += 8 {
		bad := slices.Clone(s.Frames)
		bad[n-1] = slices.Clone(bad[n-1])
		bad[n-1][k] ^= 1
		refused(fmt.Sprintf("a bit in byte %d", k), bad)
	}
	if after := len(b.frames()); after != before {
		t.Fatalf("a refusal wrote %d frames", after-before)
	}
	_, err := r.forward(t.Context(), s.Frames)
	reviewT8Must(t, err)
}

// What a killed writer had not synced is durable behind the report that names it, its own journal and a copy.
func TestReviewT8AReportedFrameOutlivesThePower(t *testing.T) {
	for _, loss := range []vfs.LossMode{vfs.Lose, vfs.Tear} {
		s := newSmall(t, loss, vfs.Lose)
		dir := segment.OriginDirectory(s.work)
		f, err := s.disk.Open(t.Context(), dir+"/"+segment.FrameName(5), os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o600)
		reviewT8Must(t, err)
		_, err = f.WriteAt(t.Context(), ownFrame(t, s.work, 5), 0)
		reviewT8Must(t, errors.Join(err, f.Close()))
		out := s.seals()
		if through, _ := out.Set.Through(s.work); through != 5 {
			t.Fatal(through)
		}
		s.crash()
		again := s.seals()
		if !slices.Equal(again.Set.Refs, out.Set.Refs) {
			t.Fatal("another report")
		}
	}
}

// The seal is damaged, and then the report on the disk is whole: what does a node say?
func TestReviewT8ADamagedSeal(t *testing.T) {
	s := newSmall(t, vfs.Lose, vfs.Lose)
	s.seals()
	seals := reportSeals{s.control, s.promise.Transition}
	names, err := namesIn(t.Context(), s.control, seals.dir())
	reviewT8Must(t, err)
	for _, name := range names {
		if strings.HasSuffix(name, sealSuffix) {
			reviewT8Overwrite(t, s.control, seals.dir()+"/"+name, 40, []byte{0xff, 0xff})
		}
	}
	if _, err := s.launch(nil).seal(t.Context()); !errors.Is(err, errSealDamaged) {
		t.Fatalf("%v", err)
	}
}

// Two launches one after the other, each cut at a sync, and then a third: one report without a mark, for every pair.
func TestReviewT8TwoCutsInARow(t *testing.T) {
	for first := 1; ; first++ {
		for second := 1; ; second++ {
			s := newSmall(t, vfs.Lose, vfs.Lose)
			if _, cut := s.interrupted(false, first); !cut {
				return
			}
			s.crash()
			p := &power{at: second}
			r := s.launch(func(d *vfs.Simulator) segment.Backend {
				if d == s.control {
					return d
				}
				p.Simulator = d
				return p
			})
			_, err := r.seal(t.Context())
			if err != nil && !errors.Is(err, errPowerGone) {
				t.Fatal(err)
			}
			s.crash()
			s.whole(100*first + second)
			if err == nil {
				break
			}
		}
	}
}

// What one frame of an old journal costs in a report, in its repeat, and in a report of another node that is kept twice.
func TestReviewT8WhatAReportReads(t *testing.T) {
	other := newSmallOf(t, id(4), vfs.Lose, vfs.Lose).seals().Set
	s := newSmall(t, vfs.Lose, vfs.Lose)
	reads, name := 0, s.at(s.work, 2)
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
	step := func(what string, do func() error) {
		reads, disk.writes = 0, nil
		reviewT8Must(t, do())
		syncs := 0
		for _, w := range disk.writes {
			if w == "open "+name {
				syncs++
			}
		}
		t.Logf("%s: frame 2 opened %d times, %d of them for a sync", what, reads, syncs)
	}
	step("the report", func() error { _, err := r.seal(t.Context()); return err })
	step("its repeat", func() error { _, err := r.seal(t.Context()); return err })
	step("another one kept", func() error { _, err := r.forward(t.Context(), other.Frames); return err })
	step("and again", func() error { _, err := r.forward(t.Context(), other.Frames); return err })
}
