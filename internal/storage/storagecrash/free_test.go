package storagecrash

import (
	"errors"
	"math/rand/v2"
	"os"
	"strconv"
	"testing"

	"git.buetow.org/homelabfs/internal/failpoint"
)

// freePoints are the points of TestCrashSeedsFreeCommitter, each with the
// highest hit it draws: every kind of step of a floored redo.
var freePoints = []struct {
	hook failpoint.Name
	hits int
}{
	{failpoint.StorageTruncateCut, 2},
	{failpoint.StoragePayloadWritten, 2},
	{failpoint.StorageSumUpdated, 2},
	{failpoint.RecoverRedoWrite, 3},
	{failpoint.RecoverTornMerged, 1},
	{failpoint.RecoverL0Committed, 1},
	{failpoint.RecoverUnverifiedReported, 1},
	{failpoint.StorageCommitPages, 1},
	{failpoint.RecoverRedoCommitted, 1},
	{failpoint.RecoverServing, 1},
}

// freeCase is the case of one seed: a redo2 or redo3 kill whose entry is
// killed at a random apply of the wide script, with the committer free.
func freeCase(seed uint64) crashCase {
	rng := rand.New(rand.NewPCG(seed, 0xdb5))
	p := freePoints[seed%uint64(len(freePoints))]
	c := crashCase{Hook: p.hook, Nth: 1 + uint64(rng.IntN(p.hits)), Arm: armRedo2, Seed: seed, Ops: 120, Reuse: true, Trim: true,
		Workload: "wide", Free: true, Interval: intervalBytes << rng.IntN(4), EntryNth: 100 + uint64(rng.IntN(200))}
	if rng.IntN(2) == 1 {
		c.Arm = armRedo3
	}
	if rng.IntN(2) == 1 {
		c.EntryHook, c.EntryNth = failpoint.StoragePayloadWritten, 15+uint64(rng.IntN(30)) // a torn block
	}
	return c
}

// Seeds of TestCrashSeedsFreeCommitter, and the share of them that must
// reach the kill in the redo: one in freeShare.
const (
	freeSeeds = 60
	freeShare = 4
)

// TestCrashSeedsFreeCommitter (m65 review round 4, N1) is the one redo2 and
// redo3 family whose entries do not run in lockstep: applies overlap
// commits, and the kept record, floor and suffix are what the run gave. The
// refused reopen of task db5 (round 3, B2) was first seen that way. A seed
// may miss its point, because its suffix is too short or holds no such step,
// but not too many may (freeShare), or the family tests nothing.
// HFS_CRASH_SEEDS sets the number of seeds; 0 under -short.
func TestCrashSeedsFreeCommitter(t *testing.T) {
	seeds := freeSeeds
	if testing.Short() {
		seeds = 0
	}
	if v := os.Getenv("HFS_CRASH_SEEDS"); v != "" {
		var err error
		if seeds, err = strconv.Atoi(v); err != nil {
			t.Fatalf("HFS_CRASH_SEEDS=%q: %v", v, err)
		}
	}
	if seeds == 0 {
		t.Skip("no seeds")
	}
	var cases []crashCase
	for s := range seeds {
		cases = append(cases, freeCase(uint64(900+s)))
	}
	reached, entries := 0, 0
	for name, r := range runAll(t, cases, false) {
		switch {
		case r.outcome == outFailed && errors.Is(r.err, errEntry):
			t.Logf("%s: not reached: %v", name, r.err)
			entries++
		case r.outcome == outFailed:
			t.Errorf("%s: %v", name, r.err)
		case r.outcome != outNotReached:
			reached++
		}
	}
	t.Logf("%d of %d seeds reached their point, %d had no fitting entry", reached, seeds, entries)
	if reached < seeds/freeShare {
		t.Errorf("only %d of %d seeds reached their point, want at least %d", reached, seeds, seeds/freeShare)
	}
}
