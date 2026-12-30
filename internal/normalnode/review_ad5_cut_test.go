package normalnode

// The independent review of the cure for a cut end of an own journal (task ad5, T15; docs/reviews/REVIEW-ad5-t15.md, "The cut end").

import (
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/recovery/selection"
	"git.buetow.org/homelabfs/internal/recovery/survey"
	"git.buetow.org/homelabfs/internal/replication/receiver"
	"git.buetow.org/homelabfs/internal/vfs"
)

// denied is whether the pair of b and c finds that a disk says more of a journal than its own node has: S1 to S3 and the choice.
func denied(t *testing.T, b, c *small) (string, bool) {
	t.Helper()
	p := pairOfNodes(t, b.reported, c.reported)
	sets, err := p.exchange(b.reported, c.reported)
	if err != nil {
		return err.Error(), true
	}
	for _, s := range sets {
		if s.Unknown() {
			return "a mark", true
		}
	}
	for _, n := range []*small{b, c} {
		both, err := p.nodes[n.starts[0].Node].both(t.Context(), func(record.Launch) (record.ReportSaid, error) { return record.ReportSaid{}, nil })
		if err != nil {
			return err.Error(), true
		}
		d, err := survey.Decide(both.Attempt(b.auth, b.promise), both.Reports)
		if err != nil {
			return err.Error(), true
		}
		for _, x := range d.Blocks {
			if x.Reason == selection.ReasonContradiction || x.Reason == selection.ReasonDoubtfulDisk {
				return x.Detail, true
			}
		}
	}
	return "", false
}

// A node sends a frame only once its append returned. So the beginning of frame 4 at the end of a copy says that the origin had frame 4
// on its disk, as run_recovery_cut_copy.go takes it (atOrigin). Here the origin has a cut end at frame 4: its disk lost what it had synced.
// The takeover asks such an end too, in its place or set aside (finding 11). One without a kind counts here as well, as the journal
// was over before the report.
func TestReviewT15ACutCopyDeniesTheEnd(t *testing.T) {
	for _, x := range []struct {
		name  string
		bytes int // of frame 4 in the copy, -1 is all, -2 is no file
		aside bool
		want  bool
	}{{"no frame", -2, false, false}, {"a whole frame", -1, false, true}, {"a cut frame", 150, false, true}, {"a cut frame that a start set aside", 150, true, true},
		{"an empty file", 0, false, true}, {"an empty file that a start set aside", 0, true, true}} {
		t.Run(x.name, func(t *testing.T) {
			b, c := newCut(t, vfs.Lose, vfs.Lose, 60), newSmallOf(t, id(4), vfs.Lose, vfs.Lose)
			c.cuts = true
			c.copies(b.work, 3)
			raw := ownFrame(t, b.work, 4)
			if x.bytes != -2 {
				if x.bytes >= 0 {
					raw = raw[:x.bytes]
				}
				c.put(receiver.CopyDirectory(b.work)+"/"+segment.FrameName(4), raw)
			}
			if x.aside {
				if _, err := c.launch(nil).openCopies(t.Context()); err != nil {
					t.Fatal(err)
				}
				if _, err := c.disk.Stat(t.Context(), receiver.CopyDirectory(b.work)+"/"+segment.FrameName(4)); err == nil {
					t.Fatal("it is still there")
				}
			}
			if why, got := denied(t, b, c); got != x.want {
				t.Errorf("denied: %v (%s), want %v", got, why, x.want)
			}
		})
	}
}

// The seal of an instance is cut, and the frame behind it, which was synced once, is gone. The copy of the other node still tells.
func TestReviewT15ACutSealBeforeALostFrame(t *testing.T) {
	for _, n := range []uint64{3, 4} {
		b, c := newSmall(t, vfs.Lose, vfs.Lose), newSmallOf(t, id(4), vfs.Lose, vfs.Lose)
		b.cuts, c.cuts = true, true
		b.gone(b.at(b.work, 4))
		b.cutTo(segment.OriginDirectory(b.work)+"/x00000000000000000000.seal", 30)
		c.copies(b.work, n)
		out := b.seals()
		b.wantCut(out, 30)
		if why, got := denied(t, b, c); got != (n == 4) {
			t.Errorf("a copy of %d frames, denied: %v (%s)", n, got, why)
		}
	}
}

// The power goes in S2 at B, whose own journal has a cut end already, at each sync. A second attempt finds two or three ends, and both nodes
// still have one survey.
func TestReviewT15ASecondAttemptBehindACutForward(t *testing.T) {
	most, at := 0, 1
	for ; ; at++ {
		b, c := newCut(t, vfs.Lose, vfs.Keep, 60), newSmallOf(t, id(4), vfs.Lose, vfs.Keep)
		c.cuts = true
		c.cutTo(c.at(c.work, 4), 10)
		b.seals()
		if !b.forwardCut(c.seals().Set, at) {
			break
		}
		b.crash()
		b.nextAttempt()
		c.nextAttempt()
		p := pairOfNodes(t, b.reported, c.reported)
		sets, err := p.exchange(b.reported, c.reported)
		if err != nil {
			t.Fatalf("sync %d: %v", at, err)
		}
		if sets[0].Unknown() || sets[1].Unknown() || len(sets[1].Cuts()) != 1 {
			t.Fatalf("sync %d: %+v %+v", at, sets[0].Cuts(), sets[1].Cuts())
		}
		most = max(most, len(sets[0].Cuts()))
		p.givesUpA(b.auth)
		if _, err := p.agrees(b.reported, c.reported); err != nil {
			t.Fatalf("sync %d: %v", at, err)
		}
	}
	if at < 6 || most < 2 {
		t.Fatalf("%d syncs, at most %d ends", at-1, most)
	}
}

// All that a node ever wrote is the beginning of one frame. Each later launch, and each later attempt, says that again.
func TestReviewT15NothingButACutFirstFrame(t *testing.T) {
	s := newSmall(t, vfs.Lose, vfs.Lose)
	s.cuts = true
	for n := uint64(1); n <= 4; n++ {
		s.gone(s.at(s.work, n))
	}
	s.gone(segment.OriginDirectory(s.work) + "/x00000000000000000000.seal")
	s.put(s.at(s.empty, 1), ownFrame(t, s.empty, 1)[:20])
	for n := range byte(3) {
		out := s.seals()
		if cuts := out.Set.Cuts(); out.Set.Unknown() || len(cuts) != 1 || cuts[0].Stream != s.empty {
			t.Fatalf("mark %q, %+v", out.Report.Disk.Mark, cuts)
		}
		s.crash()
		if again := s.seals(); again.Set.Refs[0] != out.Set.Refs[0] {
			t.Fatal("a second report")
		}
		s.promise.Transition, s.promise.Epoch, s.promise.Term = id(210+n), s.promise.Epoch+1, s.promise.Term+1
	}
	s.gone(s.at(s.empty, 1))
	if out, err := s.launch(nil).seal(t.Context()); err == nil && !out.Set.Unknown() {
		t.Fatal("the end is gone, and no mark")
	}
}
