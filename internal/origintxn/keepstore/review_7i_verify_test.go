package keepstore

import (
	"errors"
	"sync"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/vfs"
)

// A look at the starts beside a node that proves, notes and drops them. What the look finds is a start that is sound, or one that went
// meanwhile, and never damage.
func TestReview7iALookBesideNewStarts(t *testing.T) {
	all := longChain(t)
	for round := range uint64(6) {
		s := openStarts(t, disk(t, round+1, vfs.Lose), StartLimits{})
		keepAll(t, s, all[0])
		done := make(chan struct{})
		var wg sync.WaitGroup
		wg.Go(func() {
			defer close(done)
			for i, start := range all {
				var err error
				if i > 0 {
					err = s.Keep(t.Context(), start.Start, start.images)
				}
				if err := errors.Join(err, s.Agree(t.Context(), start.Digest), s.DropOld(t.Context())); err != nil {
					t.Error(err)
				}
			}
		})
		var c PartsCheck
		looks, gone := 0, 0
		look := func(must bool) {
			for _, hash := range []record.Hash{all[0].Checkpoint.Manifest.Authority, all[4].Checkpoint.Manifest.Authority} {
				kept, agreed, err := s.From(hash)
				if err != nil {
					t.Error(err)
				}
				for i, k := range kept {
					ok, err := s.Verify(t.Context(), k.Digest, &c)
					if err != nil || !ok && must {
						t.Errorf("start %d of %d, agreed %v: %v, %v", i, len(kept), agreed, ok, err)
					}
					if !ok {
						gone++
					}
				}
			}
			looks++
		}
		for over := false; !over; {
			select {
			case <-done:
				over = true
			default:
			}
			look(over)
		}
		wg.Wait()
		t.Logf("%d looks, %d starts went meanwhile", looks, gone)
	}
}
