package simtest

import (
	"context"
	"fmt"
	"testing"

	"git.buetow.org/homelabfs/internal/replication/receiver"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Cancel an install at each of its points. The same receiver goes on with a second call,
// or the machine loses its power and the disk opens again: both reach the checkpoint and
// take the suffix. The steps leave points out for the time; all of them were run once.
func TestReviewPart4CancelAtEveryPoint(t *testing.T) {
	t.Parallel()
	points := 0
	try := func(k int, crash bool, mode vfs.LossMode) (more bool) {
		f := newResyncFixture(t, 7850, mode)
		p := f.behind()
		_, good := f.holders(p, -1)
		ctx, cancel := context.WithCancel(f.ctx)
		defer cancel()
		seen, at := 0, ""
		rs := f.resync(p, good)
		rs.Failpoint = func(point string) error {
			if seen++; seen == k {
				at = point
				cancel()
			}
			return nil
		}
		_, err := f.r.AdvanceResync(ctx, rs)
		if at == "" {
			return false
		}
		points++
		name := fmt.Sprintf("%s crash %v mode %v", at, crash, mode)
		if crash {
			f.disk.Crash()
			f.open()
		}
		if ph, again := f.r.AdvanceResync(f.ctx, f.resync(p, good)); again != nil || ph != receiver.PhaseReplaying {
			t.Fatalf("%s (%v): %s, %v", name, err, ph, again)
		}
		for _, cut := range p.m.Sources {
			if st := f.r.Status(cut.Stream); st.Through < cut.Through {
				t.Fatalf("%s: through %d of %d", name, st.Through, cut.Through)
			}
		}
		f.replay(p)
		return true
	}
	for _, how := range []struct {
		crash bool
		mode  vfs.LossMode
		first int
	}{{false, vfs.Lose, 1}, {true, vfs.Lose, 4}, {true, vfs.Keep, 7}} {
		for k := how.first; try(k, how.crash, how.mode); k += 9 {
		}
	}
	if points < 9 {
		t.Fatalf("only %d points", points)
	}
}
