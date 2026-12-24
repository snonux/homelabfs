package storagecrash

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/failpoint"
	"git.buetow.org/homelabfs/internal/storage"
)

// arm says when the child enables the kill at its hook.
const (
	armLive   = "live"   // after the first start, during the workload
	armReplay = "replay" // after a clean stop, during the second start's replay
	armReap   = "reap"   // just before the release of the first reap
	// armRestart: a first child is killed at segment.after-create (CutNth),
	// leaving an empty next segment; a second child starts the volume again
	// and is killed at the hook inside that start's recovery (task b65).
	armRestart = "restart"
	// armLeftover (task vb5): a first child is killed right before it
	// removes its CutNth reservation file; a second child starts the volume
	// again and is killed at the hook inside that start's removal.
	armLeftover = "leftover"
	// armRecover (task k55, S5): a first child with Reuse on is killed at
	// apply.before_apply (CutNth): that durable frame is not yet applied,
	// so the journal always has a suffix after the last committed record
	// (at after_apply a cut could commit the frame before the kill); a
	// second child reuses the workspace and is killed at the hook inside
	// its recovery (recover.*).
	armRecover = "recover"
	// armRestartAfterClean (task m65, S6b U6): the child runs the script
	// but its last restartTail commands, stops cleanly, enables the kill,
	// starts again (with Reuse: the same workspace) and runs the rest.
	armRestartAfterClean = "restart-after-clean"
	// armHeld and armHeldTruncate (S6b, plan section 4 "held"): the live
	// child holds the worker at storage.payload-written of a write (or
	// storage.truncate-cut of a cut) whose redo must mismatch, lets the
	// commit held before it run to the case's point and kills there
	// (holdWorker).
	armHeld         = "held"
	armHeldTruncate = "held-truncate"
	// armRedo2 (task m65, S6b): a first child with Reuse and Trim on is
	// killed at the case's entry point (entryCase), leaving a floored
	// record and a suffix; a second child reuses the workspace and is
	// killed at the case's point in its redo.
	armRedo2 = "redo2"
	// armRedo3: as armRedo2, but the second child is killed at
	// redo-write#last and a third child at the case's point (pass 2).
	armRedo3 = "redo3"
)

// redoArm reports the arms whose later children kill inside a reuse.
func redoArm(arm string) bool {
	return arm == armRecover || arm == armRedo2 || arm == armRedo3
}

// A redo2 or redo3 entry runs in lockstep with its committer and, with a
// Hold, holds the commits from that op on (task db5), so its kept record,
// floor and suffix are the same in every run. entryInterval is its commit
// interval: at intervalBytes every apply cuts, and two applies after a held
// commit reach the hard limit. entryFrames is the least suffix.
const (
	entryInterval = 4 * intervalBytes
	entryFrames   = 3
)

// errEntry marks an entry that does not fit its case (checkEntry). Only the
// seeded families pass it over: TestCrashSeedsReuse, whose entries are drawn
// from a seed, and TestCrashSeedsFreeCommitter.
var errEntry = errors.New("the entry does not fit the case")

// checkEntry requires of an entry what its case needs: a floored record, a
// suffix of entryFrames (one frame for the reap workload, whose entry kills
// at the tail's Reclaim), for a tail one with its need mark and without its
// avoid mark, and for a Serve case a floor that is due. The entry is
// deterministic, so a failure is a wrong constant and never a matter of
// another try.
func (c crashCase) checkEntry(t *testing.T, v volume) error {
	g, err := readGuard(indexPath(v, 0))
	if err != nil {
		return err
	}
	frames, want := suffixFrames(t, v), entryFrames
	if c.Workload == "reap" || c.Free {
		want = 1
	}
	switch tl := tails[c.Workload]; {
	case storage.MarkSequence(g.record.Floor) == 0:
		return fmt.Errorf("%w: record %d has no floor", errEntry, g.record.Epoch)
	case c.Serve && !floorDue(t, v):
		return fmt.Errorf("%w: record %d has no next_floor above its floor", errEntry, g.record.Epoch)
	case frames < want:
		return fmt.Errorf("%w: a suffix of %d frames, want at least %d", errEntry, frames, want)
	case tl.need != nil && (!suffixHolds(t, v, tl.need) || suffixHolds(t, v, tl.avoid)):
		return fmt.Errorf("%w: the suffix does not start between the tail's setup and its first op", errEntry)
	}
	return nil
}

// suffixHolds reports whether a frame of the suffix holds mark.
func suffixHolds(t *testing.T, v volume, mark []byte) bool {
	t.Helper()
	frames, rec := sourceFrames(t, v)
	through := storage.MarkSequence(rec.record.Through)
	for _, f := range frames {
		if f.seq > through && bytes.Contains(f.data, mark) {
			return true
		}
	}
	return false
}

// suffixFrames is the number of journal frames after the kept record.
func suffixFrames(t *testing.T, v volume) int {
	t.Helper()
	frames, rec := sourceFrames(t, v)
	through, n := storage.MarkSequence(rec.record.Through), 0
	for _, f := range frames {
		if f.seq > through {
			n++
		}
	}
	return n
}

// entryCase is the first child of a redo2 or redo3 case, by default killed
// before apply 104 with seed 1 and 120 commands: during op 34 (a create),
// its frame durable, with the commits held from op 32 on. The kept record
// is floored and the suffix holds writes to kept files with sums (three
// present L0 entries) and the create, and tears no block. A tail's entry
// holds from its first op of interest on.
func entryCase(c crashCase) crashCase {
	e := crashCase{Hook: failpoint.ApplyBeforeApply, Nth: 104, Arm: armLive, Seed: c.Seed, Ops: c.Ops, Reuse: true, Trim: true, Workload: c.Workload,
		Lockstep: true, Hold: c.EntryHold, Interval: entryInterval}
	if c.EntryHook != "" || c.EntryLabel != "" {
		e.Nth = 1
	} else if c.EntryNth == 0 {
		e.Hold = 32
	}
	if t := tails[c.Workload]; t.need != nil {
		e.Interval = tailInterval
		if c.EntryHold == 0 {
			e.Hold = len(t.setup) + c.Ops
		}
	}
	if c.Serve {
		e.Interval = tailInterval
	}
	if c.EntryHook != "" {
		e.Hook = c.EntryHook
	}
	if c.EntryNth != 0 {
		e.Nth = c.EntryNth
	}
	e.Label = c.EntryLabel
	if c.Free {
		e.Lockstep, e.Hold, e.Interval = false, 0, c.Interval
	}
	return e
}

// script is the case's workload.
func (c crashCase) script() []op {
	if c.Workload == "onebyte" {
		return oneByteScript(c.Ops)
	}
	if c.Workload == "wide" {
		return wideScript(c.Seed, c.Ops)
	}
	t := tails[c.Workload]
	return append(append(append([]op(nil), t.setup...), script(c.Seed, c.Ops)...), t.ops...)
}

// tails are the workloads' tails after the seeded script (plan section
// 4). A tail's setup (a create and a write at 0) runs before the seeded
// script, so it is committed long before the kill; its ops of interest
// run after it. A tail case runs with tailInterval, so the floor lags the
// kill, and its entry holds the commits from the first op of interest on:
// its suffix holds the need bytes (that op's data) and not the avoid bytes
// (the setup's; checkEntry):
//   - truncate (T1, F5, T3): a partial write into block 0, then a cut down
//     inside it, so the redo of the write meets the cut block (clause D);
//   - extend (T2, R3): a write past the end, then a Truncate up;
//   - gap (R5): a write past the end, leaving a gap above S_i;
//   - writes (F4): two partial writes into one block;
//   - grow (E1 after a Truncate up, task db5): a Truncate up, then two
//     partial writes into one block of the grown range.
var tails = map[string]tail{
	"reap":     {ops: reapTail},
	"truncate": setupThen("tr", bytes.Repeat([]byte("A"), 8192), op{Kind: "write", Name: "tr", Off: 100, Data: bytes.Repeat([]byte("B"), 50)}, op{Kind: "truncate", Name: "tr", Size: 1000}),
	"extend":   setupThen("ex", bytes.Repeat([]byte("E"), 5000), op{Kind: "write", Name: "ex", Off: 9000, Data: bytes.Repeat([]byte("F"), 100)}, op{Kind: "truncate", Name: "ex", Size: 12000}),
	"gap":      setupThen("gp", bytes.Repeat([]byte("G"), 100), op{Kind: "write", Name: "gp", Off: 6000, Data: bytes.Repeat([]byte("H"), 100)}),
	"writes":   setupThen("tw", bytes.Repeat([]byte("W"), 5000), op{Kind: "write", Name: "tw", Off: 100, Data: bytes.Repeat([]byte("X"), 50)}, op{Kind: "write", Name: "tw", Off: 3000, Data: bytes.Repeat([]byte("Y"), 50)}),
	"grow":     setupThen("gr", bytes.Repeat([]byte("J"), 100), op{Kind: "truncate", Name: "gr", Size: 9000}, op{Kind: "write", Name: "gr", Off: 5000, Data: bytes.Repeat([]byte("K"), 50)}, op{Kind: "write", Name: "gr", Off: 6000, Data: bytes.Repeat([]byte("L"), 50)}),
}

// tailInterval is a tail case's commit interval: 16 times intervalBytes.
const tailInterval = 16 * intervalBytes

// tail is a workload's tail: its setup before the seeded script, its ops
// after it, and its suffix marks.
type tail struct {
	setup, ops  []op
	need, avoid []byte
}

// setupThen is a tail: create name and write setup at 0 before the
// seeded script, then ops (the first write's data is the need mark).
func setupThen(name string, setup []byte, ops ...op) tail {
	pre := []op{{Kind: "create", Name: name}, {Kind: "write", Name: name, Data: setup}}
	need := ops[0].Data
	if need == nil {
		need = ops[1].Data
	}
	return tail{setup: pre, ops: ops, need: need, avoid: setup}
}

// armOp is the op a live child arms its kill right before (-1: none):
// label "create" the last Create, "cut" the last Truncate down, "up" the
// last Truncate up, "last" the last op (S6b commit 7b).
func armOp(label string, ops []op) int {
	if label == "last" {
		return len(ops) - 1
	}
	m := map[string][]byte{}
	at := -1
	for i, o := range ops {
		size := int64(len(m[o.Name]))
		switch {
		case label == "create" && o.Kind == "create",
			label == "cut" && o.Kind == "truncate" && o.Size < size,
			label == "up" && o.Kind == "truncate" && o.Size > size:
			at = i
		}
		o.applyTo(m)
	}
	return at
}

// reapTail is the reap workload's tail: the reaped file's write is the
// op right before its reap, so a suffix can hold both (a Write and the
// Reclaim that removes its payload).
var reapTail = []op{
	{Kind: "create", Name: "reaped"},
	{Kind: "write", Name: "reaped", Data: []byte("written right before the reap")},
	{Kind: "reap", Name: "reaped"},
}

// redoCase is a redo2 or redo3 case at the point, with the entry's
// workload.
func redoCase(arm string, hook failpoint.Name, nth uint64, label string, expect func(volume, int) error) crashCase {
	return crashCase{Hook: hook, Nth: nth, Label: label, Arm: arm, Seed: 1, Ops: 120, Reuse: true, Trim: true, ExpectEach: expect}
}

// restartTail is the number of commands armRestartAfterClean runs after
// its restart.
const restartTail = 20

// crashCase is one SIGKILL at the Nth hit of Hook.
type crashCase struct {
	Hook failpoint.Name
	Nth  uint64
	Arm  string
	// SlowCommit holds each commit at commit-meta until the worker has
	// reached the hard limit with it pending (holdCommit; a timed sleep at
	// commit-pages before task l65).
	SlowCommit bool
	// SlowWorker sleeps at every apply.before_apply: the worker of a loaded
	// host, slower than any commit (task l65's regression test only).
	SlowWorker time.Duration
	// ArmDelay holds up the goroutine of a SlowCommit kill (killInTurn), as
	// a loaded host may (task 4c5's tests only).
	ArmDelay time.Duration
	// InFlight kills at the first hit of Hook (Nth unused) reached while a
	// client's mutating command is sent and not acknowledged (task d65).
	InFlight bool
	Seed     uint64
	Ops      int
	// CutNth is the segment.after-create hit of armRestart's first child.
	CutNth uint64
	// Progress plants, in every reopen's progress root, what a kill at one
	// step of apply's progress publication leaves (plantProgress, task
	// g65). The service never publishes progress at S4.
	Progress string
	// Reuse runs the case with storage.Config.Reuse on (task k55, S5):
	// every start reuses the latest workspace (reuse_test.go).
	Reuse bool
	// Trim runs the case with storage.Config.Trim on as well (task k55
	// part 2, S6; trim_test.go). It needs Reuse.
	Trim bool
	// Label replaces the hit number in the case name (S6b: "close" arms
	// the kill only at the clean stop after the workload).
	Label string
	// S6a runs the child as an S6a binary (storage.guard-skip, task m65):
	// it neither reads nor writes the S6b guard.
	S6a bool
	// Prefix is put before every file name of the script, so a second
	// workload on the same volume makes new files.
	Prefix string
	// Expect, when set, runs on the volume after the kill and before any
	// reopen (S6b: what the guard holds, what an S6a layout does).
	Expect func(v volume) error `json:"-"`
	// ExpectEach, when set, runs after each child of a multi-child case
	// is killed, with the child's number (1 for the first).
	ExpectEach func(v volume, child int) error `json:"-"`
	// AfterRepair, when set, runs after the repair of a torn tail and before
	// the start that follows it (reopenKilled).
	AfterRepair func(v volume) error `json:"-"`
	// EntryHook, EntryNth and EntryLabel, when set, move a redo2 or redo3
	// entry kill (entryCase; the hook defaults to apply.before_apply).
	EntryHook  failpoint.Name
	EntryNth   uint64
	EntryLabel string
	// Workload "reap" appends reapTail to the script: a write and, right
	// after it, the reap of the same file (S6b commit 6, plan section 4
	// "reap workload").
	Workload string
	// Middle, when set, is redo3's middle child's hook (Nth 1) in place
	// of the last redo write.
	Middle failpoint.Name
	// Serve (K4): a redo2 case whose second child, once its redo committed
	// P+1 and it serves, runs the script's remaining commands and is killed
	// at the hook during them. crash sets From, the first of them.
	Serve bool
	From  int
	// Lockstep runs the child in step with its committer, and Hold, when
	// set, is the op from whose first frame on commits are held (lockstep):
	// the kept record, its floor and the suffix then depend on the script
	// only (task db5).
	Lockstep bool
	Hold     int
	// EntryHold is a redo2 or redo3 entry's Hold, for an entry moved by
	// EntryHook, EntryNth or EntryLabel; 0 there holds nothing, and the
	// suffix is what the last commit before the kill left.
	EntryHold int
	// Free runs a redo2 or redo3 entry with a free committer, at Interval:
	// what its suffix holds is up to the run (free_test.go).
	Free bool
	// RedoOp, when set, arms a redo2 case's kill inside the redo of that op
	// of the suffix only (redo_op_test.go); crash sets AtFrame, its frame.
	RedoOp  *op
	AtFrame uint64
	// Interval, when set, is this child's commit interval.
	Interval int64
	// Unverified, when set, checks the reopen's acceptance records (S6b
	// rule 4): "none" (count 0), "some" (count >= 1), "D" (a clause D
	// record among them) or "last" (the last redo reported from Meta).
	Unverified string
	// NoJournalSync drops the child's journal syncs (noSyncFS): for a long
	// history, whose syncs a SIGKILL does not need. The reopens keep theirs.
	NoJournalSync bool
	// Reopen, when set, is what the first reopen of a Reuse case must do:
	// one of the values below (checkReuse, task ic5). A refused reuse
	// serves the same bytes after a full replay, so no other check sees it.
	Reopen string
	// CutFrame, when set, cuts the CutAt-th journal frame of that kind
	// (cutKinds) after the arming in half, with ENOSPC (undo_append_test.go).
	CutFrame string
	CutAt    uint64
	// CutLess, when set, leaves all but that many bytes instead of half.
	CutLess int
}

// The values of crashCase.Reopen.
const (
	reopenReused  = "reused"
	reopenRebuilt = "rebuilt"
	// reopenLost: reused, or rebuilt because the kept index has no record
	// or one too far behind the journal.
	reopenLost = "reused, unless its commits were lost,"
)

func (c crashCase) name() string {
	hit := fmt.Sprint(c.Nth)
	if c.Label != "" {
		hit = c.Label
	}
	s := fmt.Sprintf("%s#%s/%s", strings.TrimPrefix(string(c.Hook), "storage."), hit, c.Arm)
	if c.InFlight {
		s += "/inflight"
	}
	if c.CutNth != 0 {
		s += fmt.Sprintf("/cut%d", c.CutNth)
	}
	if c.Seed != 1 {
		s += fmt.Sprintf("/seed%d", c.Seed)
	}
	if c.Progress != "" {
		s += "/progress-" + c.Progress
	}
	if c.Reuse {
		s += "/reuse"
	}
	if c.Trim {
		s += "/trim"
	}
	if c.EntryHook != "" || c.EntryNth != 0 || c.EntryLabel != "" {
		e := entryCase(c)
		hit := fmt.Sprint(e.Nth)
		if e.Label != "" {
			hit = e.Label
		}
		s += fmt.Sprintf("/entry-%s#%s", strings.TrimPrefix(strings.TrimPrefix(string(e.Hook), "storage."), "apply."), hit)
	}
	if c.Workload != "" {
		s += "/" + c.Workload
	}
	if c.Serve {
		s += "/serve"
	}
	if c.CutFrame != "" {
		s += fmt.Sprintf("/short-%s%d", c.CutFrame, c.CutAt)
	}
	if c.Middle != "" {
		s += "/after-" + strings.TrimPrefix(strings.TrimPrefix(string(c.Middle), "storage."), "recover.")
	}
	return s
}

// row is the coverage table row of the case: its point, or its progress
// leftover (task g65).
func (c crashCase) row() failpoint.Name {
	if c.Progress != "" {
		return failpoint.Name("progress." + c.Progress)
	}
	return c.Hook
}

// durable reports whether the in-flight command's frame is durable when
// the hook is reached on the worker: the apply boundaries and the store's
// own apply points all follow the journal fsync of that command.
func (c crashCase) durable() bool {
	if c.Serve {
		return false // a committer's point: it says nothing of the in-flight frame
	}
	if redoArm(c.Arm) {
		// The entry child's point decides whether its in-flight frame
		// was durable (armRecover's entry is apply.before_apply).
		return c.Arm == armRecover || entryCase(c).durable()
	}
	if c.Arm == armHeld || c.Arm == armHeldTruncate {
		return true // killed while the held op's frame is durable
	}
	if c.Arm == armLeftover {
		return true // the first kill followed the create's apply
	}
	switch c.Hook {
	case failpoint.ReservationBeforeRemove, failpoint.ReservationAfterRemove:
		return true // the script refuses no create, so each removal follows its apply
	case failpoint.ApplyBeforeApply, failpoint.ApplyAfterApply, failpoint.StorageOverlayBuilt,
		failpoint.StoragePayloadWritten, failpoint.StorageSumUpdated, failpoint.StorageApplyMerged,
		failpoint.StorageObjectDir, failpoint.StorageObjectIdentity, failpoint.StorageObjectPayload,
		failpoint.StoragePayloadUnlinked:
		return c.Arm != armReap
	}
	return false
}

// Outcomes of one case.
const (
	outNotReached = "not reached"
	outNone       = "killed, nothing in flight"
	outApplied    = "killed, in-flight applied"
	outAbsent     = "killed, in-flight absent"
	outFailed     = "FAILED"
)

type result struct {
	outcome string
	err     error
}

// latestWorkspace is the highest workspace number under base.
func latestWorkspace(base string) uint64 {
	var k uint64
	for {
		if _, err := os.Stat(workspaceDir(base, k+1)); err != nil {
			return k
		}
		k++
	}
}

// reopen serves the volume again through the real open path in a fresh
// workspace. At the index reset point the crashed workspace's index.db is
// planted in the new data root; mutant keeps it there. A progress step
// plants its leftover in the new progress root (task g65).
func reopen(t *testing.T, v volume, mutant bool, progress string) (*node, error) {
	if v.Reuse {
		return reopenReuseWith(t, v, mutant, progress)
	}
	reg, ctl := failpoint.NewForTesting()
	n := attach(t, v, reg)
	k := latestWorkspace(v.Base) + 1
	if progress != "" {
		n.prepare = func(ws string) error { return plantProgress(ws, progress, uid(1000+k-1)) }
	}
	planted := plantStale(t, ctl, v, k)
	if mutant {
		if _, err := ctl.Enable(failpoint.StorageIndexKeep, failpoint.Rule{Action: failpoint.ReturnError, Err: errors.New("mutant: keep the stale index")}); err != nil {
			t.Fatal(err)
		}
	}
	err := n.start(k)
	select {
	case e := <-planted:
		if e != nil {
			err = fmt.Errorf("plant stale index: %w", e)
		} else if err != nil {
			err = fmt.Errorf("reopen refused: %w", err)
		}
	default:
		err = fmt.Errorf("the index reset point was not reached at start: %w", err)
	}
	if err == nil {
		err = checkPreserved(v, k)
	}
	if err == nil && progress != "" {
		err = checkPlanted(workspaceDir(v.Base, k), progress, uid(1000+k-1))
	}
	if err != nil {
		n.close()
		return nil, err
	}
	return n, nil
}

// plantStale copies the newest index.db of a crashed workspace (a child
// killed early in its start has none yet) into workspace k's data root when
// the start reaches the index reset point.
func plantStale(t *testing.T, ctl *failpoint.Control, v volume, k uint64) <-chan error {
	stale := ""
	for j := k - 1; j > 0 && stale == ""; j-- {
		if p := filepath.Join(workspaceDir(v.Base, j), "data", "index.db"); fileExists(p) {
			stale = p
		}
	}
	plant, err := ctl.Enable(failpoint.StorageIndexReset, failpoint.Rule{Action: failpoint.Block, Nth: 1})
	if err != nil {
		t.Fatal(err)
	}
	planted := make(chan error, 1)
	go func() {
		<-plant.Triggered()
		defer plant.Release()
		if stale == "" {
			planted <- errors.New("no crashed workspace has an index.db")
			return
		}
		raw, err := os.ReadFile(stale)
		if err == nil {
			err = os.WriteFile(filepath.Join(workspaceDir(v.Base, k), "data", "index.db"), raw, 0o600)
		}
		planted <- err
	}()
	return planted
}

// checkPreserved: every crashed workspace below k is still there, its data
// root holding its format marker. A start killed in its first journal
// recovery (the armRestart cases) dies before it formats its data root,
// which must then still be there and empty.
func checkPreserved(v volume, k uint64) error {
	for j := uint64(1); j < k; j++ {
		data := filepath.Join(workspaceDir(v.Base, j), "data")
		entries, err := os.ReadDir(data)
		if err == nil && len(entries) > 0 {
			_, err = os.Stat(filepath.Join(data, "format.json"))
		}
		if err != nil {
			return fmt.Errorf("crashed workspace %d not preserved: %v", j, err)
		}
	}
	return nil
}

func fileExists(p string) bool { _, err := os.Stat(p); return err == nil }

// childrenOf are the case's children in order, the last one killed at the
// case's point.
func childrenOf(c crashCase) []crashCase {
	first := c
	if c.Arm == armRestart {
		first = crashCase{Hook: "segment.after-create", Nth: c.CutNth, Arm: armLive, Seed: c.Seed, Ops: c.Ops}
	}
	if c.Arm == armLeftover {
		first = crashCase{Hook: failpoint.ReservationBeforeRemove, Nth: c.CutNth, Arm: armLive, Seed: c.Seed, Ops: c.Ops}
	}
	if c.Arm == armRecover {
		first = crashCase{Hook: failpoint.ApplyBeforeApply, Nth: c.CutNth, Arm: armLive, Seed: c.Seed, Ops: c.Ops, Reuse: true, Trim: c.Trim, Lockstep: true}
		if c.Label == "create" {
			first.Nth, first.Label = 1, "create" // E6: a Create's frame durable, not applied
		}
	}
	if c.Arm == armRedo2 || c.Arm == armRedo3 {
		first = entryCase(c)
	}
	children := []crashCase{first}
	switch c.Arm {
	case armRestart, armLeftover, armRecover, armRedo2:
		children = append(children, c)
	case armRedo3:
		middle := crashCase{Hook: failpoint.RecoverRedoWrite, Label: "last", Arm: armRedo2, Seed: c.Seed, Ops: c.Ops, Reuse: true, Trim: true, Workload: c.Workload}
		if c.Middle != "" {
			middle.Hook, middle.Nth, middle.Label = c.Middle, 1, ""
		}
		children = append(children, middle, c)
	}
	return children
}

// crash runs the case's child (two for armRestart and armRecover: the
// second serves no command, so the model stays the first's) and returns
// the first's reports.
func crash(t *testing.T, v volume, c crashCase) (reports, error) {
	children := childrenOf(c)
	var rep reports
	for i, child := range children {
		serve := i > 0 && child.Serve
		if serve {
			if rep.inFlight < 0 || !entryCase(c).durable() {
				return rep, errors.New("a Serve case needs an entry killed with a durable frame in flight")
			}
			// The redo applies that frame: the model goes on after it.
			child.From = rep.inFlight + 1
			// In lockstep no P+3 overtakes the trim of P+2.
			child.Lockstep = true
		}
		var target redoTarget
		if i == len(children)-1 && c.RedoOp != nil {
			var err error
			if target, err = redoTargetOf(t, v, *c.RedoOp); err != nil {
				return rep, err
			}
			child.AtFrame = target.frame
		}
		r, err := runChild(t, v, child)
		switch {
		case i == 0:
			rep = r
		case serve:
			rep = rep.then(r)
		default:
			rep.killed, rep.output, rep.writing = r.killed, r.output, r.writing
		}
		if err != nil || !r.killed {
			return rep, err
		}
		if child.AtFrame != 0 {
			if err = target.reached(v); err != nil {
				return rep, err
			}
		}
		if i == 0 && (c.Arm == armRedo2 || c.Arm == armRedo3) {
			if err = c.checkEntry(t, v); err != nil {
				return rep, err
			}
		}
		if c.ExpectEach != nil {
			if err = c.ExpectEach(v, i+1); err != nil {
				return rep, fmt.Errorf("after child %d: %w", i+1, err)
			}
		}
	}
	return rep, nil
}

// then is the reports of a child that ran the script to a durable in-flight
// command, followed by next's, which went on after that command.
func (rep reports) then(next reports) reports {
	rep.acked[rep.inFlight] = true
	for i := range next.acked {
		rep.acked[i] = true
	}
	rep.inFlight, rep.killed, rep.done, rep.output, rep.writing = next.inFlight, next.killed, next.done, next.output, next.writing
	return rep
}

// ackedModel is the model of the commands acknowledged before the one in
// flight, with the number of creates among them.
func ackedModel(ops []op, rep reports) (map[string][]byte, int, error) {
	m := map[string][]byte{}
	creates := 0
	for i, o := range ops {
		if i == rep.inFlight {
			break
		}
		if !rep.acked[i] {
			if rep.inFlight < 0 {
				break
			}
			return nil, 0, fmt.Errorf("op %d not acknowledged before the in-flight op %d", i, rep.inFlight)
		}
		o.applyTo(m)
		if o.Kind == "create" {
			creates++
		}
	}
	return m, creates, nil
}

// runCase runs one case end to end and returns its outcome.
func runCase(t *testing.T, c crashCase, mutant bool) result {
	v := format(t, t.TempDir())
	v.Reuse, v.Trim = c.Reuse, c.Trim
	if tails[c.Workload].need != nil || c.Serve {
		v.Interval = tailInterval
	}
	if c.Free {
		v.Interval = c.Interval // one for all starts: it scales the redo bound (R5)
	}
	rep, err := crash(t, v, c)
	if err != nil {
		return result{outFailed, err}
	}
	if !rep.killed {
		return result{outcome: outNotReached, err: fmt.Errorf("child output:\n%s", rep.output)}
	}
	if c.Expect != nil {
		if err = c.Expect(v); err != nil {
			return result{outFailed, fmt.Errorf("after the kill: %w", err)}
		}
	}
	ops := c.script()
	before, creates, err := ackedModel(ops, rep)
	if err != nil {
		return result{outFailed, err}
	}
	// Task b65: a volume that confirmed saves always reopens, also after a
	// kill inside a segment rotation (a65 findings F1 and F2) or inside a
	// reservation write (d65's F3, handled by task f65): any refusal fails,
	// but for the torn tail of the journal write in flight, which is repaired.
	n, err := reopenKilled(t, v, c, rep, mutant)
	if err != nil {
		return result{outFailed, err}
	}
	if err = noReservations(v); err == nil {
		err = checkReuse(n, c.Reopen)
	}
	if err != nil {
		n.close()
		return result{outFailed, err}
	}
	got, outcome, err := judge(c, n, ops, rep.inFlight, before)
	if err == nil && outcome == outApplied && ops[rep.inFlight].Kind == "create" {
		creates++
	}
	if err == nil {
		err = checkUnverified(c, n)
	}
	if err == nil {
		err = checkReclaims(n, got, creates, false)
	}
	if err == nil && c.Arm == armReap {
		err = waitReclaimed(n, got, creates)
	}
	if err != nil {
		n.close()
		return result{outFailed, err}
	}
	if err = afterReopen(t, v, n, got, creates, c.Arm == armReap, mutant, c.Progress); err != nil {
		return result{outFailed, err}
	}
	return result{outcome: outcome}
}

// noReservations requires that no reservation file outlived a start or the
// creates after it (task vb5).
func noReservations(v volume) error {
	files, err := os.ReadDir(filepath.Join(v.Base, "reservations"))
	if err == nil && len(files) != 0 {
		err = fmt.Errorf("%d reservation files left, the first %s", len(files), files[0].Name())
	}
	return err
}

// judge reads the reopened volume back and compares it with the model:
// equal to it with nothing in flight, else the in-flight command all or
// nothing, and applied when its frame was durable at the point.
func judge(c crashCase, n *node, ops []op, inFlight int, before map[string][]byte) (map[string][]byte, string, error) {
	got, err := n.snapshot()
	if err != nil {
		return nil, "", fmt.Errorf("read back: %w", err)
	}
	if inFlight < 0 {
		if d := diff(got, before); d != "" {
			return nil, "", fmt.Errorf("after the acknowledged ops: %s", d)
		}
		return got, outNone, nil
	}
	after := clone(before)
	ops[inFlight].applyTo(after)
	if diff(got, after) == "" {
		return got, outApplied, nil
	}
	if d := diff(got, before); d != "" {
		return nil, "", fmt.Errorf("in-flight op %d (%v) neither absent nor applied: %s", inFlight, ops[inFlight], d)
	}
	if c.durable() {
		return nil, "", fmt.Errorf("in-flight op %d (%v) lost although its frame was durable at %s", inFlight, ops[inFlight], c.Hook)
	}
	return got, outAbsent, nil
}

// checkReclaims checks the reopened catalog's totals against the model (S4
// plan 4.1, reap row): every object the workload created and removed is
// counted exactly once, retired (its reclaim applied once) or an orphan
// still waiting for it; never both, never twice. With reclaimed, no orphan
// may be left: the reclaim has been applied.
func checkReclaims(n *node, model map[string][]byte, creates int, reclaimed bool) error {
	cat := n.service.Status().Catalog
	tot, removed := cat.Totals, creates-len(model)
	switch {
	case cat.Epoch == 0:
		return errors.New("reopen committed no checkpoint record")
	case tot.Retired+tot.Orphans != removed:
		return fmt.Errorf("%d retired + %d orphans, want the %d removed objects counted once", tot.Retired, tot.Orphans, removed)
	case tot.Objects != 1+len(model)+tot.Orphans:
		return fmt.Errorf("%d objects, want root + %d files + %d orphans", tot.Objects, len(model), tot.Orphans)
	case reclaimed && tot.Orphans != 0:
		return fmt.Errorf("%d orphans left: a reclaim was not applied", tot.Orphans)
	}
	return nil
}

// waitReclaimed waits until the reopened service's start sweep has applied
// the reclaim a reap kill left undone (it runs after the start), checking
// the totals at every look.
func waitReclaimed(n *node, model map[string][]byte, creates int) error {
	deadline := time.Now().Add(10 * time.Second)
	for {
		err := checkReclaims(n, model, creates, true)
		if err == nil || time.Now().After(deadline) || checkReclaims(n, model, creates, false) != nil {
			return err
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// afterReopen writes once more through the reopened service (which takes
// the writer through any rotation the kill interrupted), stops it cleanly,
// reopens a second time and reads everything back. It closes n.
func afterReopen(t *testing.T, v volume, n *node, got map[string][]byte, creates int, reclaimed, mutant bool, progress string) error {
	post := []op{{Kind: "create", Name: "after-reopen"}, {Kind: "write", Name: "after-reopen", Data: []byte("written after the reopen")}}
	want := clone(got)
	for _, o := range post {
		if err := n.run(o, func(string) {}, func() {}); err != nil {
			n.close()
			return fmt.Errorf("write after reopen (%v): %w", o, err)
		}
		o.applyTo(want)
	}
	err := n.stop()
	n.close()
	if err != nil {
		return err
	}
	m, err := reopen(t, v, mutant, progress)
	if err != nil {
		return fmt.Errorf("second reopen: %w", err)
	}
	defer m.close()
	if v.Reuse && !mutant {
		// After a clean stop nothing justifies a refusal (task ic5).
		if err = checkReuse(m, reopenReused); err != nil {
			return fmt.Errorf("second reopen: %w", err)
		}
	}
	again, err := m.snapshot()
	if err != nil {
		return fmt.Errorf("second read back: %w", err)
	}
	if err = noReservations(v); err != nil {
		return fmt.Errorf("second reopen: %w", err)
	}
	if d := diff(again, want); d != "" {
		return fmt.Errorf("second reopen: %s", d)
	}
	if err = checkReclaims(m, want, creates+1, reclaimed); err != nil {
		return fmt.Errorf("second reopen: %w", err)
	}
	return m.stop()
}

// checkReuse requires that the start reused the kept workspace, or refused
// it and rebuilt in a new one; "" requires nothing.
func checkReuse(n *node, want string) error {
	s := n.service.Reuse()
	ok := true
	switch want {
	case reopenReused:
		ok = s.Reused && s.Fallbacks == 0
	case reopenRebuilt:
		ok = !s.Reused && s.Fallbacks == 1
	case reopenLost:
		ok = s.Reused && s.Fallbacks == 0 || !s.Reused && s.Fallbacks == 1 &&
			(strings.Contains(s.Refused, "no checkpoint record") || strings.Contains(s.Refused, "exceeds the redo bound"))
	}
	if !ok {
		return fmt.Errorf("the start must have %s the kept workspace: %+v", want, s)
	}
	return nil
}

// checkUnverified is the verdict on the reopen's acceptance records.
func checkUnverified(c crashCase, n *node) error {
	if c.Unverified == "" {
		return nil
	}
	st := n.service.Reuse()
	ok := false
	switch c.Unverified {
	case "none":
		ok = st.RedoUnverified == 0
	case "some":
		ok = st.RedoUnverified >= 1
	case "last":
		ok = st.LastRedo.Epoch != 0 && st.LastRedo.Epoch == st.LastRedo.From+1
	case "D":
		for _, r := range st.RedoRecords {
			ok = ok || strings.HasSuffix(r, "clause=D")
		}
	}
	if !ok {
		return fmt.Errorf("unverified %q: count %d, records %v", c.Unverified, st.RedoUnverified, st.RedoRecords)
	}
	return nil
}

// tears reports, for each op of ops, whether a kill between its payload
// change and its sums leaves a block whose redo must mismatch: a write
// whose partly covered end block keeps nonzero old bytes, or a cut down
// inside a block whose cut-off bytes are nonzero (the model's view).
func tears(ops []op) []bool {
	const bs = 4096
	out := make([]bool, len(ops))
	nonzero := func(b []byte) bool { return bytes.ContainsFunc(b, func(r rune) bool { return r != 0 }) }
	m := map[string][]byte{}
	for i, o := range ops {
		old := m[o.Name]
		size := int64(len(old))
		switch o.Kind {
		case "write":
			end := o.Off + int64(len(o.Data))
			start := o.Off - o.Off%bs
			out[i] = o.Off%bs != 0 && start < size && nonzero(old[start:min(o.Off, size)]) ||
				end%bs != 0 && end < size && nonzero(old[end:min(end-end%bs+bs, size)])
		case "truncate":
			out[i] = o.Size < size && o.Size%bs != 0 && nonzero(old[o.Size:min(o.Size-o.Size%bs+bs, size)])
		}
		o.applyTo(m)
	}
	return out
}
