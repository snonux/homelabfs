package storagecrash

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"git.buetow.org/homelabfs/internal/failpoint"
	"git.buetow.org/homelabfs/internal/fsapi"
)

// Task j65: the file inventory against storage steps S5 and S6. With Reuse
// on, the files outside the journal outlive a start and the next one reads
// them (format.json, index.db, the payloads, the progress root), so every
// step that makes or removes one has a case with Reuse on too. fileCases
// (task g65) are the same steps with a fresh workspace at every start.

// armFirst enables the kill before the volume's first start, which formats
// its workspace: the next start finds a kept, partly formatted one.
const armFirst = "first"

// rebuildCut is the first child's kill in a rebuild case: far enough that
// the rebuild replays payload writes and commits before its own kills.
const rebuildCut = 41

// reuseFileCases are the file steps with Reuse on: in the first start, in a
// rebuild from genesis after a refused reuse, and in the workload, there
// also with Trim on after trims. Each names what its first reopen must do
// (Reopen, task ic5): a kill before the workspace holds a record leaves
// nothing to reuse, and after one the reuse must work, or a fault that costs
// every start a full replay would pass. A case that must reuse runs in
// lockstep with its committer: a kill inside a free commit can lose an
// interval that changed a block in part, which refuses the reuse by design.
// A rebuild killed while it replays has replayed only a part of the
// journal, so its reopen may be refused for the length of the rest
// (reopenLost), and for nothing else.
func reuseFileCases() []crashCase {
	const ops, trimOps = 60, 120
	var cs []crashCase
	for _, p := range startFiles {
		for nth := uint64(1); nth <= p.hits; nth++ {
			cs = append(cs, crashCase{Hook: p.hook, Nth: nth, Arm: armFirst, Seed: 1, Ops: ops, Reuse: true, Reopen: reopenRebuilt},
				rebuildCase(p.hook, nth, ops, reopenRebuilt))
		}
	}
	cs = append(cs, rebuildCase(failpoint.StorageObjectPayload, 1, ops, reopenRebuilt), rebuildCase(failpoint.StoragePayloadUnlinked, 1, ops, reopenLost),
		rebuildCase(failpoint.ApplyBeforeApply, 30, ops, reopenLost), rebuildCase(failpoint.StorageCommitMeta, 2, ops, reopenLost))
	reused := func(h failpoint.Name, nth uint64, arm string) crashCase {
		return crashCase{Hook: h, Nth: nth, Arm: arm, Seed: 1, Ops: ops, Reuse: true, Lockstep: true, Reopen: reopenReused}
	}
	for _, h := range []failpoint.Name{failpoint.StorageObjectDir, failpoint.StorageObjectIdentity, failpoint.StorageObjectPayload} {
		trimmed := reused(h, 20, armLive)
		trimmed.Ops, trimmed.Trim = trimOps, true
		cs = append(cs, reused(h, 9, armLive), trimmed)
	}
	cs = append(cs, reused(failpoint.StoragePayloadUnlinked, 1, armLive), reused(failpoint.StoragePayloadUnlinked, 3, armLive),
		reused(failpoint.StoragePayloadUnlinked, 1, armReap))
	for _, p := range progressSteps {
		c := reused(failpoint.ApplyAfterApply, 3, armLive)
		c.Progress = p
		cs = append(cs, c)
	}
	return cs
}

// startFiles are the file steps of every start in a fresh workspace, with
// their hits before the first replayed command: format.json and the
// directories of the data and the journal root, the index file, and the
// root object.
var startFiles = []struct {
	hook failpoint.Name
	hits uint64
}{{failpoint.StorageFormatMarker, 2}, {failpoint.StorageFormatDirs, 2}, {failpoint.StorageIndexReset, 1}, {failpoint.StorageIndexCreated, 1},
	{failpoint.StorageObjectDir, 1}, {failpoint.StorageObjectIdentity, 1}}

// rebuildCase kills a rebuild from genesis at the hook's nth hit. The first
// child is killed with a journal suffix (armRecover); its index.db is then
// removed, so the second child refuses the kept workspace and rebuilds in
// the next one, where it is killed. reopen is what the reopen after that
// does with the rebuild's workspace (Reopen).
func rebuildCase(hook failpoint.Name, nth uint64, ops int, reopen string) crashCase {
	return crashCase{Hook: hook, Nth: nth, Label: fmt.Sprintf("rebuild%d", nth), Arm: armRecover, CutNth: rebuildCut, Seed: 1, Ops: ops, Reuse: true,
		Reopen: reopen,
		ExpectEach: func(v volume, child int) error {
			if child == 1 {
				return os.Remove(indexPath(v, 1))
			}
			if k := latestWorkspace(v.Base); k != 2 {
				return fmt.Errorf("killed with workspace %d the latest, want the rebuild's 2", k)
			}
			return nil
		}}
}

// leftoverID names the earlier workspace a progress leftover comes from
// with Reuse on, where every start has a random ID.
func leftoverID() fsapi.UUID { return uid(999) }

// TestProgressPlantReachesReuse is TestProgressPlantReachesOpen for a reuse
// (apply.Recover reads APPLIED too): a damaged APPLIED in the kept progress
// root refuses the reuse, and the rebuild serves the model.
func TestProgressPlantReachesReuse(t *testing.T) {
	v, want := cleanVolume(t, 1)
	n, err := reopenReuseWith(t, v, false, "applied-garbage")
	if err != nil {
		t.Fatal(err)
	}
	defer n.close()
	if s := n.service.Reuse(); s.Reused || s.Fallbacks != 1 {
		t.Fatalf("reuse status %+v, want the damaged APPLIED refused", s)
	}
	got, err := n.snapshot()
	if err != nil || diff(got, want) != "" {
		t.Fatalf("rebuild after the refusal: %v %s", err, diff(got, want))
	}
}

// TestPartialFormatIsRefused: a kept workspace whose format was cut (each
// state the first start's format can leave) is never reused and never
// changed; the start rebuilds in a new one.
func TestPartialFormatIsRefused(t *testing.T) {
	for _, p := range startFiles {
		c := crashCase{Hook: p.hook, Nth: p.hits, Arm: armFirst, Seed: 1, Ops: 10, Reuse: true}
		t.Run(c.name(), func(t *testing.T) {
			v := format(t, t.TempDir())
			v.Reuse = true
			if rep, err := crash(t, v, c); err != nil || !rep.killed {
				t.Fatalf("killed %v, %v", rep.killed, err)
			}
			kept := workspaceDir(v.Base, 1)
			before := listFiles(t, kept)
			n, err := reopenReuse(t, v, false)
			if err != nil {
				t.Fatal(err)
			}
			defer n.close()
			if s := n.service.Reuse(); s.Reused || s.Fallbacks != 1 || latestWorkspace(v.Base) != 2 {
				t.Fatalf("reuse status %+v, latest workspace %d: want a refusal and a rebuild in 2", s, latestWorkspace(v.Base))
			}
			if after := listFiles(t, kept); after != before {
				t.Fatalf("the refused workspace changed:\n%s\nwas\n%s", after, before)
			}
		})
	}
}

// listFiles lists every path under dir with its type and size.
func listFiles(t *testing.T, dir string) string {
	t.Helper()
	out := ""
	err := filepath.Walk(dir, func(p string, i os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		size := i.Size()
		if i.IsDir() {
			size = 0
		}
		out += fmt.Sprintf("%s %v %d\n", p, i.Mode(), size)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}
