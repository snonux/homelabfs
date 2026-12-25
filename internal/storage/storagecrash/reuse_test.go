package storagecrash

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/failpoint"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/index"
	"git.buetow.org/homelabfs/internal/storage"
)

// Storage step S5 (task k55 part 1; docs/design/Storage-core-S5-plan.md
// 6.3): the harness with storage.Config.Reuse on. Every start reuses the
// latest workspace (a fresh serving generation over the same roots); a
// refused reuse rebuilds from genesis in the next workspace number,
// leaving the refused one as it is. The reopen and the model comparison
// are the table's. The trusted-checkpoint mutant (recover.trust-index)
// has its own tests below.

func init() {
	delegated[failpoint.RecoverTrustIndex] = "TestTrustedCheckpointMutantsDie (the stale and corrupt checkpoint mutants)"
}

// reuseCases are the S5 points: C1 and C2 of every commit with reuse on
// (live), and each recovery step of a second start after a first one was
// killed with a journal suffix after its last committed record.
func reuseCases() []crashCase {
	const ops = 60
	var cs []crashCase
	for _, h := range []failpoint.Name{failpoint.StorageCommitFlushed, failpoint.StorageCommitTailCovered, failpoint.StorageCommitFloorChosen, failpoint.StorageCommitPages, failpoint.StorageApplyMerged} {
		for _, k := range []uint64{1, 6} {
			cs = append(cs, crashCase{Hook: h, Nth: k, Arm: armLive, Seed: 1, Ops: ops, Reuse: true})
		}
	}
	// A clean stop, then a kill in the reuse of the second start.
	cs = append(cs, crashCase{Hook: failpoint.RecoverIndexOpened, Nth: 1, Arm: armReplay, Seed: 1, Ops: ops, Reuse: true})
	for _, h := range []failpoint.Name{failpoint.RecoverIndexOpened, failpoint.RecoverIndexPass, failpoint.RecoverAnchored,
		failpoint.RecoverThroughChecked, failpoint.RecoverAuthorized, failpoint.RecoverSuffixMeasured,
		failpoint.RecoverRedoWrite, failpoint.RecoverRedoCommitted, failpoint.RecoverServing} {
		for _, cut := range []uint64{13, 41} {
			cs = append(cs, crashCase{Hook: h, Nth: 1, Arm: armRecover, CutNth: cut, Seed: 1, Ops: ops, Reuse: true})
		}
	}
	return cs
}

// s5Points are the points reached only with Reuse on.
var s5Points = []failpoint.Name{failpoint.StorageCommitFlushed, failpoint.StorageCommitTailCovered, failpoint.StorageCommitFloorChosen,
	failpoint.RecoverIndexOpened, failpoint.RecoverIndexPass, failpoint.RecoverAnchored, failpoint.RecoverThroughChecked,
	failpoint.RecoverAuthorized, failpoint.RecoverSuffixMeasured, failpoint.RecoverRedoWrite, failpoint.RecoverRedoCommitted,
	failpoint.RecoverServing}

// reuseOnly reports a point TestCrashSeeds leaves to TestCrashSeedsReuse.
func reuseOnly(name failpoint.Name) bool {
	for _, p := range append(append(s5Points, s6Points...), s6bPoints...) {
		if p == name {
			return true
		}
	}
	return false
}

// TestCrashSeedsReuse is TestCrashSeeds for the S5, S6 and S6b points with
// Reuse on: a random point, hit and workload per seed (HFS_CRASH_SEEDS,
// default 8; 0 under -short). Commit and trim points run live; recovery
// points kill the second start after a first kill at a random apply. The
// trim points, the S6b points and every third seed run with Trim on.
func TestCrashSeedsReuse(t *testing.T) {
	seeds := 8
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
		seed := uint64(500 + s)
		points := append(append(append([]failpoint.Name(nil), s5Points...), s6Points...), s6bPoints...)
		h := points[s%len(points)]
		c := crashCase{Hook: h, Nth: 1 + seed*7%20, Arm: armLive, Seed: seed, Ops: 40 + int(seed%40), Reuse: true}
		// S6: the trim points, and every third seed, run with Trim on
		// (a longer workload, so the floor rises before the kill).
		if s%len(points) >= len(s5Points) || s%3 == 2 {
			c.Trim, c.Ops = true, 80+int(seed%60)
			if c.Hook == failpoint.StorageTrimBeforeUnlink || c.Hook == failpoint.StorageTrimUnlinked || c.Hook == failpoint.StorageTrimDirSynced {
				c.Nth = 1 + seed%4
			}
		}
		if !strings.HasPrefix(string(h), "storage.") {
			c.Nth, c.Arm, c.CutNth = 1, armRecover, 5+seed*11%30
			if c.Trim {
				c.CutNth = 60 + seed*11%30
			}
		}
		// S6b: its points run with Trim on and a second kill in the redo
		// (armRecover: a first kill at an apply); the merge points after
		// a torn first kill at a payload write.
		if s%len(points) >= len(s5Points)+len(s6Points) {
			c.Trim, c.Ops = true, 80+int(seed%60)
			if !strings.HasPrefix(string(h), "storage.") {
				c.CutNth = 60 + seed*11%30
			}
			if h == failpoint.RecoverTornMerged || h == failpoint.RecoverUnverifiedReported {
				c.Arm, c.CutNth, c.EntryHook, c.EntryNth = armRedo2, 0, failpoint.StoragePayloadWritten, 1+seed%40
			}
		}
		cases = append(cases, c)
	}
	results := runAll(t, cases, false)
	reached := 0
	for name, r := range results {
		switch r.outcome {
		case outFailed:
			if errors.Is(r.err, errEntry) {
				// The seed's script leaves no such entry, in every run.
				t.Logf("%s: not reached: %v", name, r.err)
				continue
			}
			t.Errorf("%s: %v", name, r.err)
		case outNotReached:
		default:
			reached++
		}
	}
	t.Logf("%d of %d seeds reached their point", reached, len(cases))
}

// startReuse serves the volume from the latest workspace with Reuse on,
// creating workspace 1 for the first start.
func (n *node) startReuse() error {
	n.t.Helper()
	k := latestWorkspace(n.v.Base)
	ws := func(k uint64, create bool) fsservice.Workspace {
		name := fmt.Sprintf("ws-%d/", k)
		if create {
			if err := os.Mkdir(workspaceDir(n.v.Base, k), 0o700); err != nil {
				n.t.Fatal(err)
			}
			return fsservice.Workspace{ID: randomID(n.t), Data: n.mkroot(name + "data"), Journal: n.mkroot(name + "journal"), Progress: n.mkroot(name + "progress")}
		}
		dir := workspaceDir(n.v.Base, k)
		return fsservice.Workspace{ID: randomID(n.t), Data: n.open(filepath.Join(dir, "data")), Journal: n.open(filepath.Join(dir, "journal")), Progress: n.open(filepath.Join(dir, "progress"))}
	}
	if k == 0 {
		n.c.Workspace = ws(1, true)
	} else {
		n.c.Workspace = ws(k, false)
	}
	n.c.Storage.Reuse = true
	n.c.FreshWorkspace = func(context.Context) (fsservice.Workspace, error) {
		if n.onFresh != nil {
			n.onFresh()
		}
		// The rebuild serves this workspace's generation from now on.
		n.c.Workspace = ws(latestWorkspace(n.v.Base)+1, true)
		return n.c.Workspace, nil
	}
	if n.noFresh {
		n.c.FreshWorkspace = nil
	}
	reclaim, err := fsservice.NewLocalReclamation(profile)
	if err != nil {
		n.t.Fatal(err)
	}
	n.c.Reclamation = reclaim
	if n.prepare != nil {
		if err := n.prepare(workspaceDir(n.v.Base, max(k, 1))); err != nil {
			n.t.Fatal(err)
		}
	}
	s, err := fsservice.New(context.Background(), n.c)
	n.service = s
	return n.blame(err)
}

func randomID(t testing.TB) fsapi.UUID {
	var id fsapi.UUID
	if _, err := rand.Read(id[:]); err != nil {
		t.Fatal(err)
	}
	id[6] = id[6]&0x0f | 0x40
	id[8] = id[8]&0x3f | 0x80
	return id
}

// reopenReuse is reopen with Reuse on: the latest workspace is reused or,
// refused, rebuilt from genesis in a new one. Every earlier workspace is
// preserved (a non-empty data root still holds its format marker), and a
// refused one is not changed by the reopen.
func reopenReuse(t *testing.T, v volume, mutant bool) (*node, error) {
	return reopenReuseWith(t, v, mutant, "")
}

// reopenReuseWith is reopenReuse with a progress leftover planted in the
// kept workspace's progress root (task j65).
func reopenReuseWith(t *testing.T, v volume, mutant bool, progress string) (*node, error) {
	reg, ctl := failpoint.NewForTesting()
	if mutant {
		if _, err := ctl.Enable(failpoint.RecoverTrustIndex, failpoint.Rule{Action: failpoint.ReturnError, Err: errors.New("mutant: trust the kept checkpoint")}); err != nil {
			t.Fatal(err)
		}
	}
	n := attach(t, v, reg)
	n.v.Reuse = true
	kept := workspaceDir(v.Base, latestWorkspace(v.Base))
	if progress != "" {
		n.prepare = func(ws string) error { return plantProgress(ws, progress, leftoverID()) }
	}
	if err := n.start(0); err != nil {
		n.close()
		return nil, fmt.Errorf("reopen refused: %w", err)
	}
	if progress != "" {
		if err := checkPlanted(kept, progress, leftoverID()); err != nil {
			n.close()
			return nil, err
		}
	}
	k := latestWorkspace(v.Base)
	for j := uint64(1); j < k; j++ {
		data := filepath.Join(workspaceDir(v.Base, j), "data")
		entries, e := os.ReadDir(data)
		if e == nil && len(entries) > 0 {
			_, e = os.Stat(filepath.Join(data, "format.json"))
		}
		if e != nil {
			n.close()
			return nil, fmt.Errorf("refused workspace %d not preserved: %v", j, e)
		}
	}
	return n, nil
}

// cleanVolume runs a seeded workload with Reuse on in this process and
// stops cleanly: workspace 1 then holds a clean checkpoint.
func cleanVolume(t *testing.T, seed uint64) (volume, map[string][]byte) {
	t.Helper()
	v := format(t, t.TempDir())
	v.Reuse = true
	n := attach(t, v, nil)
	if err := n.start(0); err != nil {
		t.Fatal(err)
	}
	want := map[string][]byte{}
	for _, o := range script(seed, 40) {
		if err := n.run(o, func(string) {}, func() {}); err != nil {
			t.Fatal(err)
		}
		o.applyTo(want)
	}
	if err := n.stop(); err != nil {
		t.Fatal(err)
	}
	n.close()
	return v, want
}

// damageCases make a kept checkpoint stale or corrupt in place.
var damageCases = map[string]func(t *testing.T, v volume){
	// The checkpoint of another history of the same volume IDs (seed 2):
	// R3 finds its mark's chain digest differs from this journal.
	"stale foreign checkpoint": func(t *testing.T, v volume) {
		o, _ := cleanVolume(t, 2)
		raw, err := os.ReadFile(filepath.Join(workspaceDir(o.Base, 1), "data", "index.db"))
		if err != nil {
			t.Fatal(err)
		}
		if err = writeSparse(filepath.Join(workspaceDir(v.Base, 1), "data", "index.db"), raw); err != nil {
			t.Fatal(err)
		}
	},
	// One catalog record changed with a valid record CRC: the index pass
	// (D11) finds the set digest differs from the record's.
	"corrupt checkpoint": func(t *testing.T, v volume) {
		ix, err := index.OpenBolt(filepath.Join(workspaceDir(v.Base, 1), "data", "index.db"), index.BoltOptions{Layout: index.V2})
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = ix.Close() }()
		err = ix.Update(func(w index.Writer) error {
			var key, val []byte
			e := w.Scan(index.Objects, nil, nil, 1<<20, func(k, v []byte) error {
				o, err := index.DecodeObject(v)
				if err == nil && o.Attr.Kind == fsapi.Regular && o.Attr.Size > 0 && key == nil {
					o.Attr.Size--
					key, val = append([]byte(nil), k...), index.EncodeObject(o)
				}
				return err
			})
			if e == nil && key == nil {
				e = errors.New("no regular file with data")
			}
			if e != nil {
				return e
			}
			return w.Put(index.Objects, key, val)
		})
		if err != nil {
			t.Fatal(err)
		}
	},
}

// TestReuseRefusesStaleAndCorrupt: a stale or corrupt kept checkpoint is
// refused, the workspace preserved byte for byte in its index, and the
// rebuild from genesis serves exactly the acknowledged model.
func TestReuseRefusesStaleAndCorrupt(t *testing.T) {
	for name, damage := range damageCases {
		t.Run(name, func(t *testing.T) {
			v, want := cleanVolume(t, 1)
			damage(t, v)
			kept := filepath.Join(workspaceDir(v.Base, 1), "data", "index.db")
			before, _ := os.ReadFile(kept)
			n, err := reopenReuse(t, v, false)
			if err != nil {
				t.Fatal(err)
			}
			defer n.close()
			if s := n.service.Reuse(); s.Reused || s.Fallbacks != 1 || s.Refused == "" {
				t.Fatalf("reuse status %+v, want a refusal and a rebuild", s)
			}
			got, err := n.snapshot()
			if err != nil {
				t.Fatal(err)
			}
			if d := diff(got, want); d != "" {
				t.Fatalf("rebuild after the refusal: %s", d)
			}
			if after, _ := os.ReadFile(kept); string(after) != string(before) {
				t.Fatal("the refused workspace's index.db changed")
			}
			if latestWorkspace(v.Base) != 2 {
				t.Fatalf("rebuild not in a new workspace (latest %d)", latestWorkspace(v.Base))
			}
		})
	}
}

// TestTrustedCheckpointMutantsDie: the mutant that trusts the kept
// checkpoint (no R3, no index pass) must fail on both the stale and the
// corrupt checkpoint: it serves something other than the model or
// errors.
func TestTrustedCheckpointMutantsDie(t *testing.T) {
	for name, damage := range damageCases {
		t.Run(name, func(t *testing.T) {
			v, want := cleanVolume(t, 1)
			damage(t, v)
			n, err := reopenReuse(t, v, true)
			if err != nil {
				t.Logf("mutant killed at open: %v", err)
				return
			}
			defer n.close()
			if s := n.service.Reuse(); !s.Reused {
				t.Fatalf("mutant did not reuse: %+v", s)
			}
			got, err := n.snapshot()
			if err != nil {
				t.Logf("mutant killed at read: %v", err)
				return
			}
			if d := diff(got, want); d == "" {
				t.Fatal("the trusted-checkpoint mutant survived")
			} else {
				t.Logf("mutant killed: %s", d)
			}
		})
	}
}

// TestReuseRefusalFailsClosedWithoutFreshWorkspace: with no fresh
// workspace to rebuild in, a refused reuse fails the start (no service,
// no shorter history) and changes nothing.
func TestReuseRefusalFailsClosedWithoutFreshWorkspace(t *testing.T) {
	v, _ := cleanVolume(t, 1)
	kept := filepath.Join(workspaceDir(v.Base, 1), "data", "index.db")
	if err := os.Remove(kept); err != nil {
		t.Fatal(err)
	}
	n := attach(t, v, nil)
	defer n.close()
	dir := workspaceDir(v.Base, 1)
	n.c.Storage.Reuse = true
	n.c.Workspace = fsservice.Workspace{ID: randomID(t), Data: n.open(filepath.Join(dir, "data")), Journal: n.open(filepath.Join(dir, "journal")), Progress: n.open(filepath.Join(dir, "progress"))}
	s, err := fsservice.New(context.Background(), n.c)
	if !errors.Is(err, storage.ErrReuseRefused) || s != nil {
		t.Fatalf("New = %v, %v: want the refusal", s, err)
	}
	if latestWorkspace(v.Base) != 1 {
		t.Fatal("a workspace was created without FreshWorkspace")
	}
}
