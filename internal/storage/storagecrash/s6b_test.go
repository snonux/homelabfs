package storagecrash

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/failpoint"
	"git.buetow.org/homelabfs/internal/index"
	"git.buetow.org/homelabfs/internal/storage"
)

// Storage step S6b (task m65; docs/design/Storage-core-S6b-plan.md): the
// guard of a floored volume (commit 1) and the cases of plan section 4
// that come with it: U1-U8.

func init() {
	delegated[failpoint.StorageGuardSkip] = "TestS6bPlants (plant/s6a-suffix-after-clean-stop: the S6a switch) and TestUpgradeFromS6aRedoRefused"
}

// s6bPoints are the S6b points reached only with Reuse (and a floor).
var s6bPoints = []failpoint.Name{failpoint.StorageGuardPut, failpoint.StorageCloseCommitted, failpoint.RecoverJournalSynced,
	failpoint.RecoverL0Scanned, failpoint.RecoverL0Pages, failpoint.RecoverL0Committed, failpoint.RecoverL0Reread, failpoint.RecoverL0Reused, failpoint.RecoverPayloadRecreated,
	failpoint.RecoverTornMerged, failpoint.RecoverUnverifiedReported}

// s6aLayout is the index layout of an S6a binary: V2 without optional
// buckets.
var s6aLayout = &index.Layout{Major: index.V2.Major, Minor: index.V2.Minor, Buckets: index.V2.Buckets}

// indexPath is the index.db of workspace k (0: the latest).
func indexPath(v volume, k uint64) string {
	if k == 0 {
		k = latestWorkspace(v.Base)
	}
	return filepath.Join(workspaceDir(v.Base, k), "data", "index.db")
}

// guardFound is what an index file holds of the guard and its record.
type guardFound struct {
	open, epochKey        bool
	openEpoch, epochValue uint64
	record                index.Checkpoint
	redo                  bool
}

func (g guardFound) String() string {
	return fmt.Sprintf("s6b-open %v (%d), s6b-epoch %v (%d), record %d floor %d", g.open, g.openEpoch, g.epochKey, g.epochValue, g.record.Epoch, storage.MarkSequence(g.record.Floor))
}

// readIndexCopy opens a copy of an index file with layout and runs fn on
// it, so neither a held lock nor the open changes the original.
func readIndexCopy(path string, layout *index.Layout, fn func(index.Index) error) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	dir, err := os.MkdirTemp("", "s6b-index-")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	cp := filepath.Join(dir, "index.db")
	if err = os.WriteFile(cp, raw, 0o600); err != nil {
		return err
	}
	ix, err := index.OpenBolt(cp, index.BoltOptions{Layout: layout, Existing: true})
	if err != nil {
		return err
	}
	defer func() { _ = ix.Close() }()
	return fn(ix)
}

// readGuard reads the guard of an index file (on a copy).
func readGuard(path string) (g guardFound, err error) {
	err = readIndexCopy(path, index.V2, func(ix index.Index) error {
		return ix.View(func(r index.Reader) error {
			v, ok, e := r.Get(index.S6bOpen, []byte("epoch"))
			if e != nil {
				return e
			}
			if ok {
				g.open, g.openEpoch = true, binary.BigEndian.Uint64(v)
			}
			if v, ok, e = r.Get(index.Meta, index.S6bEpochKey); e != nil {
				return e
			} else if ok {
				g.epochKey, g.epochValue = true, binary.BigEndian.Uint64(v)
			}
			raw, ok, e := r.Get(index.Meta, index.StateKey)
			if e != nil || !ok {
				return errors.Join(e, errors.New("no checkpoint record"))
			}
			g.record, e = index.DecodeCheckpoint(raw)
			if e != nil {
				return e
			}
			return r.Scan(index.Redo, nil, nil, 1, func(_, _ []byte) error { g.redo = true; return nil })
		})
	})
	return g, err
}

// guardOn requires both keys of the guard naming the kept floored record.
func guardOn(path string) error {
	g, err := readGuard(path)
	if err != nil {
		return err
	}
	if storage.MarkSequence(g.record.Floor) == 0 || !g.open || !g.epochKey || g.openEpoch != g.record.Epoch || g.epochValue != g.record.Epoch {
		return fmt.Errorf("guard not on a floored record: %v", g)
	}
	return nil
}

// guardOff requires neither key of the guard.
func guardOff(path string) error {
	g, err := readGuard(path)
	if err != nil {
		return err
	}
	if g.open || g.epochKey {
		return fmt.Errorf("guard left after a clean stop: %v", g)
	}
	return nil
}

// s6aRefuses requires the S6a layout to refuse the index (ErrVersion).
func s6aRefuses(path string) error {
	err := readIndexCopy(path, s6aLayout, func(index.Index) error { return nil })
	if !errors.Is(err, index.ErrVersion) {
		return fmt.Errorf("the S6a layout opened the index: %v", err)
	}
	return nil
}

// s6aOpens requires the S6a layout to open the index.
func s6aOpens(path string) error {
	if err := readIndexCopy(path, s6aLayout, func(index.Index) error { return nil }); err != nil {
		return fmt.Errorf("the S6a layout refused the index after a clean stop: %w", err)
	}
	return nil
}

// fileTree is every file under dir with its bytes.
func fileTree(t testing.TB, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		raw, err := os.ReadFile(p)
		out[p] = string(raw)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func sameTree(a, b map[string]string) error {
	for p, raw := range a {
		if got, ok := b[p]; !ok {
			return fmt.Errorf("%s removed", p)
		} else if got != raw {
			return fmt.Errorf("%s changed", p)
		}
	}
	for p := range b {
		if _, ok := a[p]; !ok {
			return fmt.Errorf("%s added", p)
		}
	}
	return nil
}

// s6bGuardCases are the harness cases of commit 1 (plan section 4, U4-U6b).
func s6bGuardCases() []crashCase {
	const ops = 120
	latest := func(check func(string) error) func(volume) error {
		return func(v volume) error { return check(indexPath(v, 0)) }
	}
	both := func(checks ...func(string) error) func(volume) error {
		return func(v volume) error {
			for _, c := range checks {
				if err := c(indexPath(v, 0)); err != nil {
					return err
				}
			}
			return nil
		}
	}
	return []crashCase{
		// U6: a kill at the guard put of a restart after a clean stop.
		{Hook: failpoint.StorageGuardPut, Nth: 1, Arm: armRestartAfterClean, Seed: 1, Ops: ops, Reuse: true, Trim: true, Expect: both(guardOn, s6aRefuses)},
		// U6, U6b: a restart after a clean stop, killed at its first apply.
		{Hook: failpoint.ApplyBeforeApply, Nth: 1, Arm: armRestartAfterClean, Seed: 1, Ops: ops, Reuse: true, Trim: true, Expect: both(guardOn, s6aRefuses)},
		// U4: after the clean-stop commit with an empty suffix.
		{Hook: failpoint.StorageCloseCommitted, Nth: 1, Arm: armLive, Seed: 1, Ops: ops, Reuse: true, Trim: true, Expect: both(guardOff, s6aOpens)},
		// U5: a kill inside the clean-stop commit keeps the old meta.
		{Hook: failpoint.StorageCommitPages, Label: "close", Nth: 1, Arm: armLive, Seed: 1, Ops: ops, Reuse: true, Trim: true, Expect: latest(guardOn)},
	}
}

// TestLayoutOptionalRedoBucket (S6b commit 1, plan section 4 "Format"):
// the optional buckets redo and s6b-open of HFSIDX 2.0.
func TestLayoutOptionalRedoBucket(t *testing.T) {
	v, _ := trimmedVolume(t, 1, 120)
	path := indexPath(v, 1)
	// 1 and 3: a clean stop leaves neither bucket, and both layouts open.
	if err := readIndexCopy(path, index.V2, func(index.Index) error { return nil }); err != nil {
		t.Fatalf("S6b refused a 2.0 index without optional buckets: %v", err)
	}
	if err := s6aOpens(path); err != nil {
		t.Fatal(err)
	}
	if err := guardOff(path); err != nil {
		t.Fatal(err)
	}
	// 2 and 4: either bucket, or a Meta key, makes S6a refuse and changes
	// no digest of the recount.
	for _, bucket := range []string{index.Redo, index.S6bOpen} {
		err := readIndexCopy(path, index.V2, func(ix index.Index) error {
			var before, after index.Digests
			if err := ix.View(func(r index.Reader) (e error) { before, e = index.Recount(r, index.V2); return }); err != nil {
				return err
			}
			if err := ix.Update(func(w index.Writer) error {
				return errors.Join(w.Put(bucket, []byte("k"), []byte("v")), w.Put(index.Meta, index.S6bEpochKey, []byte("12345678")), w.Put(index.Meta, index.RedoUnverifiedKey, []byte("x")))
			}); err != nil {
				return err
			}
			if err := ix.View(func(r index.Reader) (e error) { after, e = index.Recount(r, index.V2); return }); err != nil {
				return err
			}
			if before != after {
				return errors.New("the recount changed with an optional bucket")
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		probe := filepath.Join(t.TempDir(), "index.db")
		raw, _ := os.ReadFile(path)
		if err := os.WriteFile(probe, raw, 0o600); err != nil {
			t.Fatal(err)
		}
		ix, err := index.OpenBolt(probe, index.BoltOptions{Layout: index.V2, Existing: true})
		if err != nil {
			t.Fatal(err)
		}
		if err = ix.Update(func(w index.Writer) error { return w.Put(bucket, []byte("k"), []byte("v")) }); err != nil {
			t.Fatal(err)
		}
		_ = ix.Close()
		if err = s6aRefuses(probe); err != nil {
			t.Fatalf("%s: %v", bucket, err)
		}
		if _, err = index.OpenBolt(probe, index.BoltOptions{Layout: s6aLayout}); !errors.Is(err, index.ErrVersion) {
			t.Fatalf("%s: S6a create-open = %v", bucket, err)
		}
		if err = readIndexCopy(probe, index.V2, func(index.Index) error { return nil }); err != nil {
			t.Fatalf("%s: S6b refused its own bucket: %v", bucket, err)
		}
		// 3: once DeleteBucket removed it, S6a opens again.
		ix, err = index.OpenBolt(probe, index.BoltOptions{Layout: index.V2, Existing: true})
		if err != nil {
			t.Fatal(err)
		}
		if err = ix.Update(func(w index.Writer) error { return w.DeleteBucket(bucket) }); err != nil {
			t.Fatal(err)
		}
		if err = ix.Update(func(w index.Writer) error { return w.DeleteBucket(index.Sum) }); !errors.Is(err, index.ErrBucket) {
			t.Fatalf("DeleteBucket of a required bucket = %v", err)
		}
		_ = ix.Close()
		if err = s6aOpens(probe); err != nil {
			t.Fatalf("%s: %v", bucket, err)
		}
	}
	// 5: the guard put at a floored start, the guard with every floored
	// commit, and its deletion by the clean stop.
	n := attach(t, v, nil)
	defer n.close()
	n.v.Reuse = true
	if err := n.start(0); err != nil {
		t.Fatal(err)
	}
	if err := guardOn(path); err != nil {
		t.Fatalf("after the start: %v", err)
	}
	started, _ := readGuard(path)
	for i, o := range script(2, 30) {
		o.Name = "five-" + o.Name
		if o.To != "" {
			o.To = "five-" + o.To
		}
		if err := n.run(o, func(string) {}, func() {}); err != nil {
			t.Fatalf("op %d: %v", i, err)
		}
	}
	if err := guardOn(path); err != nil {
		t.Fatalf("after floored commits: %v", err)
	}
	if g, _ := readGuard(path); g.record.Epoch <= started.record.Epoch {
		t.Fatalf("no commit after the start: %v", g)
	}
	if err := n.stop(); err != nil {
		t.Fatal(err)
	}
	if err := guardOff(path); err != nil {
		t.Fatal(err)
	}
	// 6: on the model index, puts to an optional bucket survive the
	// commit, DeleteBucket removes them, and Rollback restores them.
	m := index.NewModelLayout(true, index.V2)
	if err := m.Update(func(w index.Writer) error { return w.Put(index.Redo, []byte("a"), []byte("1")) }); err != nil {
		t.Fatal(err)
	}
	get := func() (bool, error) {
		var ok bool
		err := m.View(func(r index.Reader) (e error) { _, ok, e = r.Get(index.Redo, []byte("a")); return })
		return ok, err
	}
	if ok, err := get(); !ok || err != nil || !m.HasBucket(index.Redo) {
		t.Fatalf("model dropped a put to an optional bucket: %v %v", ok, err)
	}
	if err := m.Update(func(w index.Writer) error { return w.DeleteBucket(index.Redo) }); err != nil {
		t.Fatal(err)
	}
	if ok, err := get(); ok || err != nil || m.HasBucket(index.Redo) {
		t.Fatalf("model kept a deleted optional bucket: %v %v", ok, err)
	}
	m.Rollback(1)
	if ok, err := get(); !ok || err != nil {
		t.Fatalf("rollback lost the optional bucket: %v %v", ok, err)
	}
	// 7 (commit 5): \x03count is compared with the acceptance records, so
	// a deleted record (count above the records) or a stray count refuses.
	for _, count := range []uint64{1, 7} {
		rv, _ := redoPass1(t)
		editIndex(t, rv, func(w index.Writer) error {
			return w.Put(index.Redo, []byte("\x03count"), binary.BigEndian.AppendUint64(nil, count))
		})
		startRefused(t, rv, "redo acceptance records lost")
	}
}

// killedTrim runs a Trim volume's child to a kill at the case's point and
// requires a floor in the kept record.
func killedTrim(t *testing.T, c crashCase) volume {
	t.Helper()
	v := format(t, t.TempDir())
	v.Reuse, v.Trim = true, true
	if tails[c.Workload].need != nil {
		v.Interval = tailInterval // as runCase
	}
	rep, err := crash(t, v, c)
	if err != nil || !rep.killed {
		t.Fatalf("%s: killed %v, %v", c.name(), rep.killed, err)
	}
	g, err := readGuard(indexPath(v, 0))
	if err != nil || storage.MarkSequence(g.record.Floor) == 0 {
		t.Fatalf("%s: no floored record (%v, %v)", c.name(), g, err)
	}
	return v
}

// startRefused starts the volume with S6b and requires a refusal whose
// reason contains want, no new workspace and every file of the volume
// unchanged.
func startRefused(t *testing.T, v volume, want string) {
	t.Helper()
	before := fileTree(t, v.Base)
	k := latestWorkspace(v.Base)
	n := attach(t, v, nil)
	defer n.close()
	n.v.Reuse = true
	err := n.start(0)
	if err == nil || n.service != nil {
		t.Fatalf("opened, want a refusal (%s)", want)
	}
	if !errors.Is(err, storage.ErrReuseRefused) || !strings.Contains(err.Error(), want) {
		t.Fatalf("refused for another reason: %v (want %q)", err, want)
	}
	n.close()
	if got := latestWorkspace(v.Base); got != k {
		t.Fatalf("workspaces %d -> %d", k, got)
	}
	if err = sameTree(before, fileTree(t, v.Base)); err != nil {
		t.Fatalf("a refused start changed a file: %v", err)
	}
	t.Logf("refused: %v", err)
}

// startOpens starts the volume with S6b and requires it to serve; it
// returns the node (the caller closes it).
func startOpens(t *testing.T, v volume) *node {
	t.Helper()
	n := attach(t, v, nil)
	n.v.Reuse = true
	if err := n.start(0); err != nil {
		n.close()
		t.Fatalf("refused: %v", err)
	}
	return n
}

// editIndex changes the latest workspace's index.db in place.
func editIndex(t *testing.T, v volume, fn func(index.Writer) error) {
	t.Helper()
	ix, err := index.OpenBolt(indexPath(v, 0), index.BoltOptions{Layout: index.V2, Existing: true})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ix.Close() }()
	if err = ix.Update(fn); err != nil {
		t.Fatal(err)
	}
}

// midRun is a kill under S6b with a journal suffix after a floored record.
var midRun = crashCase{Hook: failpoint.ApplyBeforeApply, Nth: 110, Arm: armLive, Seed: 1, Ops: 120, Reuse: true, Trim: true, Lockstep: true}

// TestS6bPlants are the plant cases of commit 1 (plan section 4): after a
// child's kill the parent changes the workspace and requires the outcome.
func TestS6bPlants(t *testing.T) {
	t.Run("plant/upgrade-from-s6a", func(t *testing.T) {
		t.Parallel()
		v := killedTrim(t, midRun)
		editIndex(t, v, func(w index.Writer) error {
			return errors.Join(w.DeleteBucket(index.S6bOpen), w.Delete(index.Meta, index.S6bEpochKey))
		})
		startRefused(t, v, "U1")
	})
	t.Run("plant/guard-half", func(t *testing.T) {
		t.Parallel()
		for _, drop := range []string{"s6b-open", "s6b-epoch"} {
			v := killedTrim(t, midRun)
			editIndex(t, v, func(w index.Writer) error {
				if drop == "s6b-open" {
					return w.DeleteBucket(index.S6bOpen)
				}
				return w.Delete(index.Meta, index.S6bEpochKey)
			})
			startRefused(t, v, "guard corrupt")
		}
	})
	t.Run("plant/upgrade-from-s6a-clean", func(t *testing.T) {
		t.Parallel()
		v, want := trimmedVolume(t, 1, 120)
		if err := guardOff(indexPath(v, 0)); err != nil {
			t.Fatal(err)
		}
		n := startOpens(t, v)
		defer n.close()
		if err := guardOn(indexPath(v, 0)); err != nil {
			t.Fatalf("the guard put did not write both keys: %v", err)
		}
		if got, err := n.snapshot(); err != nil || diff(got, want) != "" {
			t.Fatalf("%v %s", err, diff(got, want))
		}
	})
	t.Run("plant/downgrade-after-crash", func(t *testing.T) {
		t.Parallel()
		redo := crashCase{Hook: failpoint.RecoverServing, Nth: 1, Arm: armRecover, CutNth: 110, Seed: 1, Ops: 120, Reuse: true, Trim: true}
		for _, c := range []crashCase{midRun, redo} {
			v := killedTrim(t, c)
			before := fileTree(t, v.Base)
			if err := s6aRefuses(indexPath(v, 0)); err != nil {
				t.Fatalf("%s: %v", c.name(), err)
			}
			ix, err := index.OpenBolt(indexPath(v, 0), index.BoltOptions{Layout: s6aLayout, Existing: true})
			if !errors.Is(err, index.ErrVersion) {
				if ix != nil {
					_ = ix.Close()
				}
				t.Fatalf("%s: S6a opened the index in place: %v", c.name(), err)
			}
			if err = sameTree(before, fileTree(t, v.Base)); err != nil {
				t.Fatalf("%s: %v", c.name(), err)
			}
		}
	})
	t.Run("plant/downgrade-after-clean-stop", func(t *testing.T) {
		t.Parallel()
		v, _ := trimmedVolume(t, 1, 120)
		if err := s6aOpens(indexPath(v, 0)); err != nil {
			t.Fatal(err)
		}
		n := startOpens(t, v) // then upgrade-from-s6a-clean applies
		n.close()
	})
	t.Run("plant/s6a-suffix-after-clean-stop", func(t *testing.T) {
		t.Parallel()
		// Variant 1: an S6a binary writes a suffix after a clean S6b stop
		// and is killed before any commit.
		v, _ := trimmedVolume(t, 1, 120)
		s6a := crashCase{Hook: failpoint.ApplyBeforeApply, Nth: 1, Arm: armLive, Seed: 7, Ops: 5, Reuse: true, Trim: true, S6a: true, Prefix: "s6a-"}
		if rep, err := runChild(t, v, s6a); err != nil || !rep.killed {
			t.Fatalf("S6a child: killed %v, %v", rep.killed, err)
		}
		if err := guardOff(indexPath(v, 0)); err != nil {
			t.Fatal(err)
		}
		startRefused(t, v, "U1")
		// Variant 2: a second S6a start runs part of the redo of P and is
		// killed; S6b still refuses.
		redo := crashCase{Hook: failpoint.RecoverRedoWrite, Nth: 1, Arm: armRecover, Seed: 7, Ops: 5, Reuse: true, Trim: true, S6a: true}
		if rep, err := runChild(t, v, redo); err != nil || !rep.killed {
			t.Fatalf("S6a redo child: killed %v, %v", rep.killed, err)
		}
		startRefused(t, v, "U1")
	})
}

// TestUpgradeFromS6aRedoRefused (U1, in-process): an older binary wrote
// floored record P (no guard); an S6a-mode store runs part of the redo of
// its suffix and stops in it (an error at its first redo apply). S6b
// then refuses the start before anything is written.
func TestUpgradeFromS6aRedoRefused(t *testing.T) {
	v := killedTrim(t, midRun)
	editIndex(t, v, func(w index.Writer) error {
		return errors.Join(w.DeleteBucket(index.S6bOpen), w.Delete(index.Meta, index.S6bEpochKey))
	})
	reg, ctl := failpoint.NewForTesting()
	if _, err := ctl.Enable(failpoint.StorageGuardSkip, failpoint.Rule{Action: failpoint.ReturnError, Err: errors.New("S6a")}); err != nil {
		t.Fatal(err)
	}
	if _, err := ctl.Enable(failpoint.ApplyBeforeApply, failpoint.Rule{Action: failpoint.ReturnError, Nth: 1, Err: errors.New("S6a redo stopped")}); err != nil {
		t.Fatal(err)
	}
	n := attach(t, v, reg)
	n.v.Reuse = true
	if err := n.start(0); err == nil {
		n.close()
		t.Fatal("the S6a redo was not stopped")
	}
	n.close()
	if err := guardOff(indexPath(v, 0)); err != nil {
		t.Fatal(err)
	}
	startRefused(t, v, "U1")
}

// TestGuardPutPowerCut (U8, in-process): a power cut inside the guard put
// leaves bbolt's old meta, so no guard, and no frame was appended before
// the put (the journal is unchanged at storage.guard-put). The cut is the
// index file put back as it was before the start; the volume then opens
// as after U6, and the guard put writes both keys.
func TestGuardPutPowerCut(t *testing.T) {
	v, want := trimmedVolume(t, 1, 120)
	frames := fileTree(t, filepath.Join(v.Base, "source"))
	path := indexPath(v, 0)
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	reg, ctl := failpoint.NewForTesting()
	a, err := ctl.Enable(failpoint.StorageGuardPut, failpoint.Rule{Action: failpoint.Block, Nth: 1})
	if err != nil {
		t.Fatal(err)
	}
	n := attach(t, v, reg)
	n.v.Reuse = true
	done := make(chan error, 1)
	go func() { done <- n.start(0) }()
	<-a.Triggered()
	if err = sameTree(frames, fileTree(t, filepath.Join(v.Base, "source"))); err != nil {
		t.Fatalf("the journal changed before the guard put: %v", err)
	}
	if err = guardOn(path); err != nil {
		t.Fatalf("at storage.guard-put: %v", err)
	}
	a.Release()
	if err = <-done; err != nil {
		t.Fatal(err)
	}
	n.close()
	if err = os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if err = guardOff(path); err != nil {
		t.Fatal(err)
	}
	m := startOpens(t, v)
	defer m.close()
	if err = guardOn(path); err != nil {
		t.Fatal(err)
	}
	if got, err := m.snapshot(); err != nil || diff(got, want) != "" {
		t.Fatalf("%v %s", err, diff(got, want))
	}
}
