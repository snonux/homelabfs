package normalnode

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/checkpoint/startproof"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Nodes that have only a beginning of each stream, cut at random, and all of it in another order,
// make at each slot the start of the node that has everything, or wait by name.
func TestReview6dALaggingNodeMakesTheSameStartOrWaits(t *testing.T) {
	w := newPowerWorld(t, 653, vfs.Lose)
	look5cOn(w)
	if !w.begin() || !w.work(1) {
		t.Fatal("dark")
	}
	w.asksOfC("five")
	if !w.work(2) {
		t.Fatal("dark")
	}
	w.asksOfC("six")
	p := w.provers(newTakeoverDisks(w))
	hash, err := record.NormalAuthorityHash(w.authority)
	if err != nil {
		t.Fatal(err)
	}
	in, _, err := p[0].evidence(t.Context(), w.authority, hash, record.Hash{}, 0)
	if err != nil {
		t.Fatal(err)
	}
	tally := map[string]int{}
	rng := rand.New(rand.NewPCG(6, 4)) //nolint:gosec // seeded
	for k := uint64(1); k <= newestSlot(in.Evidence.Journals, hash); k++ {
		want, _, err := startproof.Make(t.Context(), in, k)
		if err != nil && !errors.Is(err, startproof.ErrNoPlace) {
			t.Fatalf("slot %d: %v", k, err)
		}
		for range 12 {
			less := in
			less.Evidence.Journals = slices.Clone(in.Evidence.Journals)
			for i, j := range less.Evidence.Journals {
				through := map[record.OriginStream]uint64{}
				for _, raw := range j.Frames {
					ref, _ := record.NormalReference(raw)
					through[ref.Stream] = max(through[ref.Stream], ref.Sequence)
				}
				for s, n := range through {
					if rng.IntN(2) == 0 {
						through[s] = uint64(rng.IntN(int(n) + 1)) //nolint:gosec // small
					}
				}
				frames := slices.DeleteFunc(slices.Clone(j.Frames), func(raw []byte) bool {
					ref, _ := record.NormalReference(raw)
					return ref.Sequence > through[ref.Stream]
				})
				rng.Shuffle(len(frames), func(a, b int) { frames[a], frames[b] = frames[b], frames[a] })
				less.Evidence.Journals[i].Frames = frames
			}
			rng.Shuffle(len(less.Evidence.Journals), func(a, b int) {
				x := less.Evidence.Journals
				x[a], x[b] = x[b], x[a]
			})
			got, _, errL := startproof.Make(t.Context(), less, k)
			switch {
			case errL == nil && err == nil && got.Digest == want.Digest:
				tally["same"]++
			case errL == nil:
				t.Errorf("slot %d: a node that lags makes another start than the one with everything (%v)", k, err)
			case errors.Is(errL, startproof.ErrNoPlace):
				tally["no place"]++
				if err == nil {
					t.Errorf("slot %d: no place at a node that lags: %v", k, errL)
				}
			case errors.Is(errL, fsapi.Unavailable):
				tally["waits"]++
			default:
				t.Errorf("slot %d: %v", k, errL)
			}
		}
	}
	t.Log(tally)
}

// Finding L1. The authority has only ordinary writes at first, more than one start may
// span, and then a transaction. Up to there no slot gave a start, and make never looked behind them:
// it said ErrNoPlace for as long as the authority ran.
func TestReview6dOrdinaryWritesBeforeTheFirstTransaction(t *testing.T) {
	w := newPowerWorld(t, 654, vfs.Lose)
	look5cOn(w)
	if !w.begin() {
		t.Fatal("dark")
	}
	p := w.provers(newTakeoverDisks(w))[0]
	p.slots = 6
	for i := range p.slots + 2 {
		w.asksOfC(fmt.Sprintf("n%d", i))
	}
	if !w.work(1) {
		t.Fatal("dark")
	}
	if _, _, err := p.makeNext(t.Context(), w.authority); err != nil {
		t.Errorf("no start for good: %v", err)
	}
	p.slots = 0
	if _, _, err := p.makeNext(t.Context(), w.authority); err != nil {
		t.Fatalf("with room for all slots: %v", err)
	}
}

// Finding L2. A frame right behind the last start is gone from the disk, so that no
// slot behind it can ever be proven here. make said only that there is no place yet.
func TestReview6dMakeSaysThatAFrameIsMissing(t *testing.T) {
	w := newPowerWorld(t, 655, vfs.Lose)
	look5cOn(w)
	if !w.begin() || !w.work(1) {
		t.Fatal("dark")
	}
	p := w.provers(newTakeoverDisks(w))[0]
	first, _, err := p.makeNext(t.Context(), w.authority)
	if err != nil || !w.work(2) {
		t.Fatal(err)
	}
	full, gone := p.frames, 0
	p.frames = func(ctx context.Context, a record.NormalAuthority, start *origintxn.Start, through uint64) (streamFrames, error) {
		all, err := full(ctx, a, start, through)
		own := all.journals
		for i := range own {
			own[i].Frames = slices.DeleteFunc(own[i].Frames, func(raw []byte) bool {
				r, err := record.DecodeNormal(raw)
				if err != nil {
					t.Fatal(err)
				}
				h, ok := record.PhaseGrant(r.Payload)
				if ok = ok && h.Slot.Serial == first.Serial+2; ok {
					gone++
				}
				return ok
			})
		}
		return all, err
	}
	if m, short, err := p.makeNext(t.Context(), w.authority); gone != 1 || !errors.Is(short, fsapi.Unavailable) || !strings.Contains(short.Error(), fmt.Sprintf("slot %d:", first.Serial+2)) {
		t.Errorf("%d frames are gone, the next start is at slot %d: %v, %v", gone, m.Serial, short, err)
	}
}
