package storage

import (
	"math"
	"testing"
	"time"
)

// The time part of the applyWork bounds (task 3c5): tolerant of load, and
// still failing for work that grows with the catalog.

// TestApplyWorkTimeToleratesLoad: a host so loaded that every sample of the
// large catalog's first rounds is slow, one round more than always run, must
// not fail the time bound. With one round, as before 3c5, it did (194 us ->
// 1.74 ms at load 14 to 47).
func TestApplyWorkTimeToleratesLoad(t *testing.T) {
	// The bound is a multiple of the fastest small sample, so the load is one too:
	// on a slow machine 5 ms alone can be within it. gap is the shortest time from
	// one small sample to the next, and so no less than the fastest of them.
	var last time.Time
	gap := time.Duration(math.MaxInt64)
	w := applyWorkWith(t, Reclaim, 16, 2048, func(r *workRun) {
		if r.others == 16 {
			now := time.Now()
			if r.taken%workSamples != 0 {
				gap = min(gap, now.Sub(last))
			}
			last = now
		} else if r.taken < workMinRounds*workSamples {
			time.Sleep(5*time.Millisecond + 10*gap)
		}
	})
	reportWork(t, "reclaim", w)
	if w.rounds <= workMinRounds {
		t.Fatalf("%d rounds: the load was not seen", w.rounds)
	}
}

// growthRechecks is how often the growth mutant rechecks the catalog in one
// Apply. Once is over the bound too, by about 4 (22 us -> 1.05 ms); four
// times leaves room for a host whose load slows every small sample by 10.
const growthRechecks = 4

// TestApplyWorkTimeFailsForGrowth is the time bound's mutant: every Apply
// also rechecks the whole catalog, as Apply did before S4a, but over maps
// in memory, so it reads no index record and allocates no copy. Only the
// time can see it. The small catalog's whole first round is slow besides,
// as on a loaded host: that raises the bound, and one round used to accept
// the growth (task ic5, batch review 6 N8). applyWorkWith stops before
// workRounds only when the time is within its bound.
func TestApplyWorkTimeFailsForGrowth(t *testing.T) {
	kept := map[*workRun]*mapCatalog{}
	w := applyWorkWith(t, Reclaim, 16, 2048, func(r *workRun) {
		if kept[r] == nil {
			kept[r] = mapsOf(r.f.store) // in one sample: no median, no minimum
		}
		for range growthRechecks {
			if err := kept[r].validate(); err != nil {
				t.Error(err)
			}
		}
		if r.others == 16 && r.taken < workSamples {
			time.Sleep(time.Millisecond)
		}
	})
	t.Logf("fastest %v -> %v after %d rounds", w.smallTime, w.largeTime, w.rounds)
	if over := w.countsOver(); len(over) != 0 {
		t.Errorf("the mutant shows in the counts, so it does not test the time: %v", over)
	}
	if w.timeOver() == "" {
		t.Errorf("work that grows with the catalog passed the time bound: %v -> %v after %d of %d rounds", w.smallTime, w.largeTime, w.rounds, workRounds)
	}
}
