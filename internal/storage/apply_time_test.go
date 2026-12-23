package storage

import (
	"testing"
	"time"
)

// The time part of the applyWork bounds (task 3c5): tolerant of load, and
// still failing for work that grows with the catalog.

// TestApplyWorkTimeToleratesLoad: a host so loaded that every sample of the
// large catalog's first two rounds is slow must not fail the time bound.
// With one round, as before, it did (194 us -> 1.74 ms at load 14 to 47).
func TestApplyWorkTimeToleratesLoad(t *testing.T) {
	w := applyWorkWith(t, Reclaim, 16, 2048, func(r *workRun) {
		if r.others == 2048 && r.taken < 2*workSamples {
			time.Sleep(5 * time.Millisecond)
		}
	})
	reportWork(t, "reclaim", w)
	if w.rounds < 3 {
		t.Fatalf("%d rounds: the load was not seen", w.rounds)
	}
}

// TestApplyWorkTimeFailsForGrowth is the time bound's mutant: every Apply
// also rechecks the whole catalog, as Apply did before S4a, but over maps
// in memory, so it reads no index record and allocates no copy. Only the
// time can see it, and it must be over its bound after every round.
func TestApplyWorkTimeFailsForGrowth(t *testing.T) {
	kept := map[*workRun]*mapCatalog{}
	w := applyWorkWith(t, Reclaim, 16, 2048, func(r *workRun) {
		if kept[r] == nil {
			kept[r] = mapsOf(r.f.store) // in one sample: no median, no minimum
		}
		if err := kept[r].validate(); err != nil {
			t.Error(err)
		}
	})
	t.Logf("fastest %v -> %v after %d rounds", w.smallTime, w.largeTime, w.rounds)
	if over := w.countsOver(); len(over) != 0 {
		t.Errorf("the mutant shows in the counts, so it does not test the time: %v", over)
	}
	if w.timeOver() == "" || w.rounds != workRounds {
		t.Errorf("work that grows with the catalog passed the time bound: %v -> %v after %d of %d rounds", w.smallTime, w.largeTime, w.rounds, workRounds)
	}
}
