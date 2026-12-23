package storagecrash

import (
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"git.buetow.org/homelabfs/internal/failpoint"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/index"
)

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
	for i := range cs[len(cs)-2:] {
		cs[len(cs)-2+i].Unverified = "some" // A1, K1b: count >= 1
	}
	return append(cs, s6bEntryCases()...)
}

// s6bEntryCases are commit 7b's plain rows of plan section 4:
//   - E1: a live kill between a pwrite and its sums (torn), count >= 1;
//   - E5: a commit or apply step cut short with Trim on;
//   - E4: a Reclaim's unlink in the reap arm;
//   - J2: the kill right after J0 in the redo;
//   - F4, F5: a redo write cut after its pwrite or its sums, on the torn
//     entry (pass 1's bytes and old sums: counted again).
func s6bEntryCases() []crashCase {
	var cs []crashCase
	live := func(h failpoint.Name, nth uint64) crashCase {
		return crashCase{Hook: h, Nth: nth, Arm: armLive, Seed: 1, Ops: 120, Reuse: true, Trim: true}
	}
	for _, k := range []uint64{4, 31} {
		c := live(failpoint.StoragePayloadWritten, k)
		c.Seed, c.Ops, c.Unverified = 3, 140, "some"
		c.Lockstep = true // the kept record names a floor by then
		cs = append(cs, c)
	}
	for _, h := range []failpoint.Name{failpoint.StorageCommitPages, failpoint.StorageCommitMeta, failpoint.StorageCommitReread,
		failpoint.StorageLayerDropped, failpoint.StorageCut, failpoint.StorageOverlayBuilt, failpoint.StorageApplyMerged} {
		cs = append(cs, live(h, 1))
	}
	cs = append(cs, live(failpoint.ApplyBeforeApply, 13), live(failpoint.ApplyAfterApply, 13))
	reap := live(failpoint.StoragePayloadUnlinked, 1)
	reap.Arm = armReap
	cs = append(cs, reap)
	cs = append(cs, redoCase(armRedo2, failpoint.RecoverJournalSynced, 1, "", nil))
	f4 := tornEntry(redoCase(armRedo2, failpoint.StoragePayloadWritten, 1, "", nil))
	f4.Unverified = "some"
	// The torn entry's suffix redoes one write; #2 runs on the default
	// entry, whose suffix has two.
	// The torn entries' suffixes redo one write; #2 runs on the writes
	// tail, torn at its last write (two writes into one block).
	f4b := redoCase(armRedo2, failpoint.StoragePayloadWritten, 2, "", nil)
	f4b.EntryHook, f4b.EntryLabel, f4b.Workload, f4b.Unverified = failpoint.StoragePayloadWritten, "last", "writes", "some"
	cs = append(cs, f4, f4b)
	for _, h := range []failpoint.Name{failpoint.StoragePayloadWritten, failpoint.StorageSumUpdated} {
		c := tornEntry(redoCase(armRedo2, h, 1, "after-accept", nil)) // A2, A3
		c.Unverified = "some"
		cs = append(cs, c)
	}
	f5 := tornEntry(redoCase(armRedo2, failpoint.StorageSumUpdated, 1, "", nil))
	f5.Unverified = "some"
	cs = append(cs, f5)
	// E5 + E1, E5 + E3: a commit step cut short while the worker sits
	// between a torn op's payload change and its sums. The plan's
	// layer-dropped#1/held and /held-truncate rows cannot occur: apply
	// holds the store mutex from its overlay to its sums, and the
	// committer drops its layer under that mutex (runCommit), so no
	// commit reaches layer-dropped while an op is held. layer-dropped is
	// covered live (layer-dropped#1/live/reuse/trim) and the held
	// commit-reread is the last held state before the drop.
	for _, h := range []failpoint.Name{failpoint.StorageCommitPages, failpoint.StorageCommitMeta, failpoint.StorageCommitReread,
		failpoint.StorageCommitFloorChosen} {
		cs = append(cs, crashCase{Hook: h, Nth: 1, Arm: armHeld, Seed: 3, Ops: 140, Reuse: true, Trim: true, Unverified: "some", Lockstep: true})
	}
	for _, h := range []failpoint.Name{failpoint.StorageCommitMeta} {
		cs = append(cs, crashCase{Hook: h, Nth: 1, Arm: armHeldTruncate, Seed: 1, Ops: 120, Reuse: true, Trim: true, Unverified: "some", Lockstep: true})
	}
	return append(cs, s6bOpCases()...)
}

// s6bOpCases are the rows whose kill is armed right before one op
// (armOp) or that need a tail (tails):
//   - E3 up: the live cut point on a Truncate up;
//   - E6: a Create's frame durable and not applied, then a kill at the
//     redo's first apply;
//   - F3, F3a, F3b, P4 and R1 on the create-unapplied entry;
//   - T1, F5: the truncate tail killed at its cut (file at s, old sums);
//     the redo of the earlier partial write needs clause D (T3, after the
//     redone Truncate, is in s6bGapCases);
//   - T2, R3: the extend tail, its last write durable and unapplied;
//     pass 1 extends the file past L0 (checked after child 2 for R3); T1
//     and T2 kill in the redo of the Truncate they name (RedoOp);
//   - R5: the gap tail, killed after the redo's pwrite into the gap.
func s6bOpCases() []crashCase {
	up := crashCase{Hook: failpoint.StorageTruncateCut, Nth: 1, Label: "up", Arm: armLive, Seed: 1, Ops: 120, Reuse: true, Trim: true}
	e6 := crashCase{Hook: failpoint.ApplyBeforeApply, Nth: 1, Label: "create", Arm: armRecover, Seed: 1, Ops: 120, Reuse: true, Trim: true}
	cs := []crashCase{up, e6}
	created := func(h failpoint.Name, expect func(volume, int) error) crashCase {
		c := redoCase(armRedo2, h, 1, "", expect)
		c.EntryLabel, c.EntryHold = "create", 111 // the last Create is op 112
		return c
	}
	cs = append(cs, created(failpoint.StorageObjectPayload, nil), created(failpoint.StorageObjectDir, nil),
		created(failpoint.StorageObjectIdentity, nil), created(failpoint.RecoverL0Committed, bucketAt(1, 2)),
		created(failpoint.RecoverRedoWrite, bucketAt(1, 2)))
	tail := func(h failpoint.Name, label, workload string, entryHook failpoint.Name, entryLabel string) crashCase {
		c := redoCase(armRedo2, h, 1, label, nil)
		c.EntryHook, c.EntryLabel, c.Workload = entryHook, entryLabel, workload
		return c
	}
	t1 := tail(failpoint.StorageTruncateCut, "", "truncate", failpoint.StorageTruncateCut, "cut")
	t1.Unverified, t1.RedoOp = "D", &op{Kind: "truncate", Size: 1000}
	f5 := tail(failpoint.StorageSumUpdated, "", "truncate", failpoint.StorageTruncateCut, "cut")
	f5.Unverified = "D"
	r3 := tail(failpoint.RecoverRedoWrite, "last", "extend", failpoint.ApplyBeforeApply, "last")
	r3.ExpectEach = lpassAboveL0
	// Task db5, two kills: record P holds f030 empty; the suffix (held from
	// its Truncate up to 185, op 115 after the tail's two setup ops) also
	// holds a write past it, which the first run applied. Pass 1 redoes the
	// Truncate over the longer file and is killed between the cut and its
	// sums; the reopen must redo both.
	up2 := tail(failpoint.StorageTruncateCut, "ahead", "extend", failpoint.ApplyBeforeApply, "last")
	up2.EntryHold, up2.RedoOp = 2+115, &op{Kind: "truncate", Size: 185}
	t2 := tail(failpoint.StorageTruncateCut, "up", "extend", failpoint.ApplyBeforeApply, "last")
	t2.RedoOp = &op{Kind: "truncate", Size: 12000}
	// The reset before a redone write past the end (task db5).
	gap := tail(failpoint.StorageTruncateCut, "gap", "gap", failpoint.ApplyBeforeApply, "last")
	gap.RedoOp = &op{Kind: "write", Off: 6000}
	// Task db5, one kill: a torn write into a range a Truncate up of the
	// same suffix grew.
	grow := crashCase{Hook: failpoint.StoragePayloadWritten, Nth: 1, Label: "last", Arm: armLive, Seed: 1, Ops: 120, Reuse: true, Trim: true,
		Workload: "grow", Lockstep: true, Hold: 2 + 120}
	return append(cs, t1, f5, up2, grow, t2, gap, r3,
		tail(failpoint.StoragePayloadWritten, "", "gap", failpoint.ApplyBeforeApply, "last"))
}

// lpassAboveL0 requires, after child 2, a payload longer than its L0
// entry (R3: a redo write extended it; the next pass keeps the durable L0).
func lpassAboveL0(v volume, child int) error {
	if child != 2 {
		return nil
	}
	rec, _, err := redoBucket(indexPath(v, 0))
	if err != nil {
		return err
	}
	data := filepath.Join(workspaceDir(v.Base, latestWorkspace(v.Base)), "data")
	for k, e := range rec {
		if len(k) != 16 || len(e) != 9 || e[0] != 1 {
			continue
		}
		var a fsapi.UUID
		copy(a[:], k)
		id := a.String()
		info, err := os.Stat(filepath.Join(data, "objects", id[:2], id, "payload"))
		if err == nil && info.Size() > int64(binary.BigEndian.Uint64(e[1:])) {
			return nil
		}
	}
	return errors.New("no payload longer than its L0 entry")
}

// TestRedoAgainAtNextEpoch is K5 (payload-written#4/redo2/again): after
// the redo of epoch P commits P+1 and serves, a second workload is killed
// mid-rewrite. The next start runs pass 1 of the kept record's epoch
// (P+1 or, as here, a later normal commit): a new bucket whose header
// names that epoch, after the one Meta redo-unverified recorded; then the
// volume opens and reads back.
func TestRedoAgainAtNextEpoch(t *testing.T) {
	v := format(t, t.TempDir())
	v.Reuse, v.Trim = true, true
	entry := entryCase(redoCase(armRedo2, failpoint.ApplyBeforeApply, 1, "", nil))
	again := crashCase{Hook: failpoint.StoragePayloadWritten, Nth: 4, Arm: armLive, Seed: 3, Ops: 140, Reuse: true, Trim: true, Prefix: "again-", Lockstep: true}
	cut := crashCase{Hook: failpoint.RecoverL0Committed, Nth: 1, Arm: armRedo2, Seed: 1, Ops: 120, Reuse: true, Trim: true}
	for i, c := range []crashCase{entry, again, cut} {
		rep, err := runChild(t, v, c)
		if err != nil || !rep.killed {
			t.Fatalf("child %d (%s): killed %v, %v", i+1, c.name(), rep.killed, err)
		}
	}
	rec, present, err := redoBucket(indexPath(v, 0))
	if err != nil || !present {
		t.Fatalf("no bucket after pass 1 of P+1: %v", err)
	}
	var meta []byte
	err = readIndexCopy(indexPath(v, 0), index.V2, func(ix index.Index) error {
		return ix.View(func(r index.Reader) error {
			b, _, e := r.Get(index.Meta, index.RedoUnverifiedKey)
			meta = append([]byte(nil), b...)
			return e
		})
	})
	header := rec["\x00header"]
	if err != nil || len(meta) < 8 || len(header) < 12 {
		t.Fatalf("Meta %x, header %x: %v", meta, header, err)
	}
	g, err := readGuard(indexPath(v, 0))
	if err != nil {
		t.Fatal(err)
	}
	// The second workload commits more records after P+1 before its kill
	// (the harness cuts every few commands), so the new bucket binds the
	// kept record's epoch, later than the last redo's.
	got, last := binary.BigEndian.Uint64(header[4:]), binary.BigEndian.Uint64(meta)
	if got != g.record.Epoch || got <= last {
		t.Fatalf("the bucket header names epoch %d, want the kept record %d (after the last redo's %d)", got, g.record.Epoch, last)
	}
	n, err := reopenReuse(t, v, false)
	if err != nil {
		t.Fatal(err)
	}
	defer n.close()
	if _, err = n.snapshot(); err != nil {
		t.Fatalf("read back: %v", err)
	}
}
