package storagecrash

import (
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

// The redo2 and redo3 entry needs a suffix of entryFrames frames after
// the kept record. The background committer decides how far the record
// reaches when the entry is killed, so under load a suffix can be
// shorter: crash then returns errEntryShort and runCase formats a fresh
// volume, at most entryTries times (the last error fails the case).
const (
	entryFrames = 3
	entryTries  = 8
)

var errEntryShort = errors.New("redo entry left a suffix shorter than the case needs")

// entryFrames is the suffix a case's entry must leave: entryFrames, or one
// frame for the reap workload (its entry kills at the tail's Reclaim).
func (c crashCase) entryFrames() int {
	if c.Workload == "reap" {
		return 1
	}
	return entryFrames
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

// entryCase is the first child of a redo2 or redo3 case: killed before
// command 104 applies, its frame durable, with seed 1 and 120 commands (a
// floored record, a suffix of three frames, one present L0 entry and no
// torn block, the same in repeated runs; a probe of seeds 1-4 and kill
// points 40-119 chose it, where commit-pages#30 with SlowCommit varied
// between one and five frames). Commit 7 adds payload-written entries.
func entryCase(c crashCase) crashCase {
	e := crashCase{Hook: failpoint.ApplyBeforeApply, Nth: 104, Arm: armLive, Seed: c.Seed, Ops: c.Ops, Reuse: true, Trim: true, Workload: c.Workload}
	if c.EntryHook != "" || c.EntryLabel != "" {
		e.Nth = 1
	}
	if c.EntryHook != "" {
		e.Hook = c.EntryHook
	}
	if c.EntryNth != 0 {
		e.Nth = c.EntryNth
	}
	e.Label = c.EntryLabel
	return e
}

// script is the case's workload.
func (c crashCase) script() []op {
	ops := script(c.Seed, c.Ops)
	if c.Workload == "reap" {
		ops = append(ops, reapTail...)
	}
	return ops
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
	// SlowCommit sleeps at every commit-pages, so the worker reaches the
	// hard limit while a commit is pending.
	SlowCommit bool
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
}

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
	if redoArm(c.Arm) {
		// The entry child's point decides whether its in-flight frame
		// was durable (armRecover's entry is apply.before_apply).
		return c.Arm == armRecover || entryCase(c).durable()
	}
	switch c.Hook {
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
		return reopenReuse(t, v, mutant)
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

// crash runs the case's child (two for armRestart and armRecover: the
// second serves no command, so the model stays the first's) and returns
// the first's reports.
func crash(t *testing.T, v volume, c crashCase) (reports, error) {
	first := c
	if c.Arm == armRestart {
		first = crashCase{Hook: "segment.after-create", Nth: c.CutNth, Arm: armLive, Seed: c.Seed, Ops: c.Ops}
	}
	if c.Arm == armRecover {
		first = crashCase{Hook: failpoint.ApplyBeforeApply, Nth: c.CutNth, Arm: armLive, Seed: c.Seed, Ops: c.Ops, Reuse: true, Trim: c.Trim}
	}
	if c.Arm == armRedo2 || c.Arm == armRedo3 {
		first = entryCase(c)
	}
	children := []crashCase{first}
	switch c.Arm {
	case armRestart, armRecover, armRedo2:
		children = append(children, c)
	case armRedo3:
		middle := crashCase{Hook: failpoint.RecoverRedoWrite, Label: "last", Arm: armRedo2, Seed: c.Seed, Ops: c.Ops, Reuse: true, Trim: true, Workload: c.Workload}
		if c.Middle != "" {
			middle.Hook, middle.Nth, middle.Label = c.Middle, 1, ""
		}
		children = append(children, middle, c)
	}
	var rep reports
	for i, child := range children {
		r, err := runChild(t, v, child)
		if i == 0 {
			rep = r
		} else {
			rep.killed = r.killed
		}
		if err != nil || !r.killed {
			return rep, err
		}
		if i == 0 && (c.Arm == armRedo2 || c.Arm == armRedo3) && suffixFrames(t, v) < c.entryFrames() {
			return rep, errEntryShort
		}
		if c.ExpectEach != nil {
			if err = c.ExpectEach(v, i+1); err != nil {
				return rep, fmt.Errorf("after child %d: %w", i+1, err)
			}
		}
	}
	return rep, nil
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
	var v volume
	var rep reports
	var err error
	for try := 0; try < entryTries; try++ {
		v = format(t, t.TempDir())
		v.Reuse, v.Trim = c.Reuse, c.Trim
		if rep, err = crash(t, v, c); !errors.Is(err, errEntryShort) {
			break
		}
	}
	if err != nil {
		return result{outFailed, err}
	}
	if !rep.killed {
		return result{outcome: outNotReached}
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
	// reservation write (d65's F3, handled by task f65): any refusal fails.
	n, err := reopen(t, v, mutant, c.Progress)
	if err != nil {
		return result{outFailed, err}
	}
	got, outcome, err := judge(c, n, ops, rep.inFlight, before)
	if err == nil && outcome == outApplied && ops[rep.inFlight].Kind == "create" {
		creates++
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
	again, err := m.snapshot()
	if err != nil {
		return fmt.Errorf("second read back: %w", err)
	}
	if d := diff(again, want); d != "" {
		return fmt.Errorf("second reopen: %s", d)
	}
	if err = checkReclaims(m, want, creates+1, reclaimed); err != nil {
		return fmt.Errorf("second reopen: %w", err)
	}
	return m.stop()
}
