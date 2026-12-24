package normalnode

import (
	"fmt"
	"math/rand/v2"
	"sync/atomic"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/segment"
)

// Review of task sc5: what the loan does to three nodes over journals that end with
// each restart, as the daemon's do, and to nodes at rest.

// At rest nobody writes: no checkpoint calls for another one, with trims or without.
// Before the loan the budget would have ended such a storm; now 150,000 could pass.
func TestReviewNoCheckpointsAtRest(t *testing.T) {
	for _, trims := range []bool{false, true} {
		t.Run(fmt.Sprint("trims ", trims), func(t *testing.T) {
			t.Parallel()
			m := newTimedModel(t, segment.OriginLimits{Instance: segment.Limits{Segments: 16, Bytes: 1 << 20}, Instances: 1024}, true)
			settle := func(seconds int) (frames uint64) {
				for range seconds {
					m.second()
					for _, n := range m.nodes {
						if trims {
							before := n.trims
							if m.trim(n); n.trims != before {
								clear(m.cursors)
							}
						}
					}
				}
				for _, n := range m.nodes {
					frames += nextSeq(n.src)
				}
				return frames
			}
			for i := range 60 {
				m.write(m.nodes[i%3])
				settle(1)
			}
			before := settle(60)
			if after := settle(400); after != before {
				t.Fatalf("%d frames at rest became %d", before, after)
			}
			if why := m.unconfirmed(); why != "" {
				t.Fatal(why)
			}
		})
	}
}

// Random work with the loan, where a restart begins a new journal, two nodes may not
// reach each other, and one is away for long. When all are back every stream takes new
// work, and every node confirms all of it.
func TestReviewLoanOverNewJournals(t *testing.T) {
	var usedUp, begun atomic.Int64
	t.Run("seeds", func(t *testing.T) {
		for seed := range uint64(16) {
			t.Run(fmt.Sprint(seed), func(t *testing.T) {
				t.Parallel()
				used, journals := loanOverNewJournals(t, seed)
				usedUp.Add(int64(used))
				begun.Add(int64(journals))
			})
		}
	})
	if usedUp.Load() == 0 || begun.Load() < 10 {
		t.Fatalf("a loan used up after %d steps, %d journals: this shows little", usedUp.Load(), begun.Load())
	}
	t.Logf("a loan used up after %d steps, %d new journals", usedUp.Load(), begun.Load())
}

func loanOverNewJournals(t *testing.T, seed uint64) (used, journals int) {
	r := rand.New(rand.NewPCG(seed, 23))
	limits := segment.OriginLimits{Instance: segment.Limits{Segments: 8 + int(seed%4)*4, Bytes: 1 << 20}, Instances: 64}
	m := (&fullModel{t: t, limits: limits, loan: true}).start()
	quiet, gone := m.nodes[seed%3], m.nodes[(seed+1)%3]
	for step := range 1200 {
		gone.away = step%400 < 300
		switch k := r.IntN(100); {
		case k < 3:
			m.cut = [2]*fullNode{m.nodes[r.IntN(3)], m.nodes[r.IntN(3)]}
		case k < 6:
			m.cut = [2]*fullNode{}
		case k == 99 && step%400 > 50 && len(quiet.earlier)+len(gone.earlier) < 6:
			m.newJournal([]*fullNode{quiet, gone}[r.IntN(2)])
			journals++
		default:
			m.randomStep(r, quiet)
		}
		if m.loanUsedUp() {
			used++
		}
		if step%400 != 399 {
			continue
		}
		m.cut = [2]*fullNode{}
		m.drain(fmt.Sprintf("seed %d, step %d", seed, step))
		for range 8 {
			m.round()
		}
		if why := m.unconfirmed(); why != "" {
			t.Fatalf("seed %d, step %d: %s", seed, step, why)
		}
	}
	return used, journals
}
