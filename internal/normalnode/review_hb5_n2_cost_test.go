package normalnode

import (
	"testing"

	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/storage"
)

func reviewN2Projected(t *testing.T, before storage.Snapshot, c logicalview.Claim) storage.Image {
	t.Helper()
	after, err := storage.Project(t.Context(), before, c.Stage.Operations, storage.Limits{}, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	return after.Image
}

type reviewN2Counter struct {
	*finishedSlot
	read int
}

func (c *reviewN2Counter) After(ref record.NormalRef, match func(record.NormalRecord) bool) ([]byte, bool) {
	return c.finishedSlot.After(ref, func(r record.NormalRecord) bool { c.read++; return match(r) })
}

// The search for the seal reads A's frames between grant and receipt a fixed
// number of times, however many there are.
func TestReviewHb5N2CostOfTheSeal(t *testing.T) {
	v := successorWorld(t, 7707)
	next, _ := reviewN2Launches(v)
	var reads []int
	for _, filler := range []int{100, 200, 400} {
		h := openWrite(t, v, 2, false)
		for range filler {
			h.accept(1, h.grant)
		}
		h.succeeds(next)
		for range filler {
			h.accept(1, h.grant)
		}
		h.chooses(next, 2)
		h.selects()
		h.results(next)
		c := &reviewN2Counter{finishedSlot: h}
		snapshot, _, err := EmptyBaseline{Limits: storeLimits, MaxBytes: 1 << 20, Shared: true}.BaselineFor(t.Context(), h.authority)
		if err != nil {
			t.Fatal(err)
		}
		hash := h.first().Baseline
		suffix, err := fsservice.GenesisSuffix(hash, h.cut, 8, h)
		if err != nil {
			t.Fatal(err)
		}
		check, err := fsservice.CheckGenesisPublications(h.authority, hash, c)
		if err != nil {
			t.Fatal(err)
		}
		img := snapshot.Image
		for i := range 2 {
			claim, err := suffix.Next(t.Context(), i, img)
			if err != nil {
				t.Fatal(err)
			}
			if err := check(t.Context(), img, claim); err != nil {
				t.Fatal(i, err)
			}
			if i == 0 {
				img = reviewN2Projected(t, snapshot, claim)
			}
		}
		reads = append(reads, c.read)
		if c.read > 6*2*filler+100 {
			t.Errorf("%d reads for %d frames", c.read, 2*filler)
		}
	}
	t.Log(reads)
}
