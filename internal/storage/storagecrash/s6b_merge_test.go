package storagecrash

import "git.buetow.org/homelabfs/internal/failpoint"

// tornEntry sets c's first child to the torn kill of
// TestTrimKillMidRewriteReopens: payload-written#4, seed 3, 140 commands
// (a pwrite durable, its sums not), so the redo meets a mismatching block.
func tornEntry(c crashCase) crashCase {
	c.EntryHook, c.EntryNth, c.Seed, c.Ops = failpoint.StoragePayloadWritten, 4, 3, 140
	return c
}

// s6bMergeCases are commit 7's cases (plan section 4): E3, the live cut
// between f.Truncate and the cut block's write (hits 1 and 3, both seeds:
// shrinking and extending Truncates); A1, a kill after the redo accepted a
// torn block and before its whole-block write; K1b, a kill after the
// unverified count was reported and before the layer is flushed.
func s6bMergeCases() []crashCase {
	var cs []crashCase
	for _, seed := range []uint64{1, 3} {
		for _, k := range []uint64{1, 3} {
			cs = append(cs, crashCase{Hook: failpoint.StorageTruncateCut, Nth: k, Arm: armLive, Seed: seed, Ops: 140, Reuse: true, Trim: true})
		}
	}
	cs = append(cs, tornEntry(redoCase(armRedo2, failpoint.RecoverTornMerged, 1, "", nil)))
	cs = append(cs, tornEntry(redoCase(armRedo2, failpoint.RecoverUnverifiedReported, 1, "", nil)))
	return cs
}
