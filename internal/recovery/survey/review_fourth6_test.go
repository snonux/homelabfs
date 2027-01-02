package survey

import (
	"os"
	"slices"
	"strconv"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/recovery/selection"
)

// The review of slice 6 (docs/design/Fourth-node.md): an A that stays gives B or C up beside O, and brings the journals of the two to its disk only as far
// as it can: all, a random part of each, or nothing. In each history the attempt waits or has each write that a client was told of, and never another
// outcome than the one that A selected. RV6_SEED is the first seed, RV6_TIME how long it goes on.
func TestReviewFourth6PartOfTheFill(t *testing.T) {
	t.Parallel()
	from, _ := strconv.ParseUint(os.Getenv("RV6_SEED"), 10, 64)
	long, err := time.ParseDuration(os.Getenv("RV6_TIME"))
	if err != nil {
		long = 2 * time.Second
	}
	runs, waits, acked := 0, 0, 0
	for seed, end := from+5000, time.Now().Add(long); time.Now().Before(end); seed++ {
		for _, gone := range []int{nB, nC} {
			for last := nB; last < nodes; last++ {
				steps := 1 + int(seed%5)
				h := goneWorldOf(t, seed, gone, last, steps, true, false)
				part := 0
				// the disks of O and of gone are away now, so the copies of A can only lose: this is what came by itself
				if part = h.r.IntN(3); part > 0 {
					h = goneWorldOf(t, seed, gone, last, steps, true, true)
				}
				if part == 2 {
					for _, n := range []int{gone, nO} {
						c := &h.nodes[nA].copies[n]
						*c = (*c)[:h.r.IntN(len(*c)+1)]
					}
				}
				a, reports := h.givesUp(gone)
				d, err := decides(t, a, reports)
				runs++
				if err != nil || !d.Ready() {
					if waits++; part == 1 {
						t.Fatalf("without node %d, seed %d, last %d: it waits with a whole fill: %v %+v", gone, seed, last, err, d.Blocks)
					}
					continue
				}
				for i, w := range h.writes {
					at := slices.IndexFunc(d.Cut, func(s selection.Slot) bool { return s.Serial == w.serial })
					commit := at >= 0 && d.Cut[at].Outcome == selection.OutcomeCommit
					chosen := i < len(h.writes)-1 || steps >= 4
					if w.acked {
						acked++
					}
					if w.acked && !commit || chosen && commit != w.commit {
						t.Fatalf("without node %d, seed %d, last %d, part %d: slot %d: committed %v, told %v, selected as %v", gone, seed, last, part, w.serial, commit, w.acked, w.commit)
					}
				}
			}
		}
	}
	t.Logf("%d histories, %d wait, %d writes acknowledged", runs, waits, acked)
}
