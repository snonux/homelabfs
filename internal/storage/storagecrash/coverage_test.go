package storagecrash

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/failpoint"
)

// tableCases are the named cases: every point the service reaches, each at
// an early and a later hit, with the workload of seed 1.
func tableCases() []crashCase {
	const ops = 60
	var cs []crashCase
	add := func(h failpoint.Name, arm string, slow bool, nth ...uint64) {
		for _, k := range nth {
			cs = append(cs, crashCase{Hook: h, Nth: k, Arm: arm, SlowCommit: slow, Seed: 1, Ops: ops})
		}
	}
	add(failpoint.ApplyBeforeApply, armLive, false, 3, 40)
	add(failpoint.ApplyAfterApply, armLive, false, 3, 40)
	add(failpoint.ApplyBeforeApply, armReplay, false, 2, 30)
	add(failpoint.ApplyAfterApply, armReplay, false, 2, 30)
	add(failpoint.ApplyBeforeApply, armReap, false, 1, 2) // the release frame, then the reclaim frame
	add(failpoint.StorageOverlayBuilt, armLive, false, 2, 25)
	add(failpoint.StoragePayloadWritten, armLive, false, 1, 9)
	add(failpoint.StorageSumUpdated, armLive, false, 1, 9)
	add(failpoint.StorageApplyMerged, armLive, false, 2, 25)
	add(failpoint.StorageCut, armLive, false, 1, 6)
	add(failpoint.StorageCommitPages, armLive, false, 1, 6)
	add(failpoint.StorageCommitMeta, armLive, false, 1, 6)
	add(failpoint.StorageCommitReread, armLive, false, 1, 6)
	add(failpoint.StorageLayerDropped, armLive, false, 1, 6)
	add(failpoint.StorageHardLimitWait, armLive, true, 1)
	// Plan 4.2: the worker waits at the hard limit with a client's mutating
	// command sent and not acknowledged (task d65).
	cs = append(cs, crashCase{Hook: failpoint.StorageHardLimitWait, Arm: armLive, SlowCommit: true, InFlight: true, Seed: 1, Ops: ops})
	add(failpoint.StorageIndexReset, armReplay, false, 1)
	add(failpoint.StorageCut, armReplay, false, 2)
	// Task vb5: the removal of a create's reservation file, live, and at a
	// start that finds the file a first kill left.
	for _, p := range []failpoint.Name{failpoint.ReservationBeforeRemove, failpoint.ReservationAfterRemove, failpoint.ReservationDirSynced} {
		add(p, armLive, false, 1, 9)
		cs = append(cs, crashCase{Hook: p, Nth: 1, Arm: armLeftover, CutNth: 3, Seed: 1, Ops: ops})
		cs = append(cs, crashCase{Hook: p, Nth: 9, Arm: armLive, Seed: 1, Ops: 120, Reuse: true, Trim: true})
	}
	for _, p := range segmentPoints {
		add(p, armLive, false, 1, 3)
	}
	for _, p := range removePoints {
		for _, cut := range []uint64{1, 3} {
			cs = append(cs, crashCase{Hook: p, Nth: 1, Arm: armRestart, CutNth: cut, Seed: 1, Ops: ops})
		}
	}
	cs = append(append(cs, fileCases(ops)...), reuseCases()...)
	return slices.Concat(cs, reuseFileCases(), trimCases(), s6bGuardCases(), s6bJ0Cases(), s6bL0Cases(), s6bRecreateCases(), s6bMergeCases(), s6bGapCases(), undoCases())
}

// fileCases are task g65's cases: every step of the files the store creates
// outside the journal (docs/design/Storage-crash-harness.md, file
// inventory). The format marker and its directories (hit 1 data, hit 2
// journal), the index file and the root object are made at every start, so
// they are armed in the second start's replay; objects and payload removals
// during the workload. Then each progress leftover, planted into every
// reopen's progress root.
func fileCases(ops int) []crashCase {
	var cs []crashCase
	add := func(h failpoint.Name, arm string, nth ...uint64) {
		for _, k := range nth {
			cs = append(cs, crashCase{Hook: h, Nth: k, Arm: arm, Seed: 1, Ops: ops})
		}
	}
	add(failpoint.StorageFormatMarker, armReplay, 1, 2)
	add(failpoint.StorageFormatDirs, armReplay, 1, 2)
	add(failpoint.StorageIndexCreated, armReplay, 1)
	for _, p := range []failpoint.Name{failpoint.StorageObjectDir, failpoint.StorageObjectIdentity, failpoint.StorageObjectPayload} {
		add(p, armReplay, 1)
		add(p, armLive, 1, 9)
	}
	add(failpoint.StoragePayloadUnlinked, armLive, 1, 3)
	add(failpoint.StoragePayloadUnlinked, armReap, 1)
	for _, p := range progressSteps {
		cs = append(cs, crashCase{Hook: failpoint.ApplyAfterApply, Nth: 3, Arm: armLive, Seed: 1, Ops: ops, Progress: p})
	}
	return cs
}

// startOnly are the points only a start reaches (its fresh workspace's
// format, index and root object); the seeded soak arms during the workload,
// so it leaves them to the table. The hard limit needs a slow commit.
var startOnly = map[failpoint.Name]bool{
	failpoint.StorageHardLimitWait: true, failpoint.StorageIndexReset: true,
	failpoint.StorageFormatMarker: true, failpoint.StorageFormatDirs: true, failpoint.StorageIndexCreated: true,
}

// segmentPoints are the segment writer's rotation stages (4.1): the SEAL is
// synced but the segment not renamed; sealed and renamed, no next segment;
// the next segment created but its OPEN not written.
var segmentPoints = []failpoint.Name{"segment.before-rename", "segment.before-create", "segment.after-create"}

// removePoints are recovery's stages when it removes the abandoned segment
// an after-create kill left (task b65): before and after the unlink.
var removePoints = []failpoint.Name{"segment.before-remove", "segment.after-remove"}

// delegated are the points the service never reaches, with the test that
// covers them: SuspendRestart's boundaries (no service path calls it at
// S4) and the mutant switch.
var delegated = map[failpoint.Name]string{
	failpoint.ApplyEffectsDurable: "apply.TestEveryApplyBoundaryCrash (in-process, simulator crash)",
	failpoint.ApplyImageDurable:   "apply.TestEveryApplyBoundaryCrash (in-process, simulator crash)",
	failpoint.ApplyBeforePublish:  "apply.TestEveryApplyBoundaryCrash (in-process, simulator crash)",
	failpoint.ApplyAfterRename:    "apply.TestEveryApplyBoundaryCrash (in-process, simulator crash)",
	failpoint.ApplyAppliedDurable: "apply.TestEveryApplyBoundaryCrash (in-process, simulator crash)",
	failpoint.StorageIndexKeep:    "TestStaleIndexMutantDies (the stale-index mutant)",
}

// runAll runs cases in parallel and returns their results by name.
func runAll(t *testing.T, cases []crashCase, mutant bool) map[string]result {
	results := map[string]result{}
	var mu sync.Mutex
	t.Run("cases", func(t *testing.T) {
		for _, c := range cases {
			t.Run(c.name(), func(t *testing.T) {
				t.Parallel()
				r := runCase(t, c, mutant)
				mu.Lock()
				results[c.name()] = r
				mu.Unlock()
			})
		}
	})
	return results
}

// verdict is the rule the table and the seeds share for one result. Since
// task b65 a reopen refusal (a65's F1/F2 kind) fails at every point, inside
// a rotation or not, and since task f65 also d65's F3 (a torn reservation
// file); an outcome outside the known four fails too.
func verdict(c crashCase, r result, mustReach bool) error {
	switch r.outcome {
	case outFailed:
		return r.err
	case outNotReached:
		if mustReach {
			return fmt.Errorf("the child finished without reaching the point: %v", r.err)
		}
		return nil
	case outNone:
		if c.InFlight {
			return errors.New("killed with no client command in flight")
		}
		return nil
	case outApplied, outAbsent:
		return nil
	}
	return fmt.Errorf("outcome %q is not allowed: a reopen must serve after every kill (task b65)", r.outcome)
}

// TestCrashCoverage is the hook x outcome table: SIGKILL of a child at every
// named point, reopen, compare with the acknowledged model. It fails if a
// registered point has no case, if a case does not reach its point, or if
// any reopen loses an acknowledged byte or shows one never sent.
func TestCrashCoverage(t *testing.T) {
	t.Parallel() // beside TestRestartBoundedByHistory
	cases := tableCases()
	checkRegistered(t, cases)
	results := runAll(t, cases, false)
	for _, c := range cases {
		if err := verdict(c, results[c.name()], true); err != nil {
			t.Errorf("%s: %v", c.name(), err)
		}
	}
	t.Log(coverageTable(cases, results))
}

// TestHardLimitUnderLoad is task l65's regression test: the hard-limit
// cases must reach their point also when the worker is slower than any
// commit, as on a loaded host. With a timed slow commit they did not: the
// commit finished before the layer reached twice its trigger.
func TestHardLimitUnderLoad(t *testing.T) {
	var cases []crashCase
	for _, c := range tableCases() {
		if c.Hook == failpoint.StorageHardLimitWait {
			c.SlowWorker = 30 * time.Millisecond
			cases = append(cases, c)
		}
	}
	if len(cases) != 2 {
		t.Fatalf("%d hard-limit cases, want 2", len(cases))
	}
	// The negative: a workload too short for its hit still ends, the held
	// commit let go at every hit passed and at the end, and fails the
	// table's rule as not reached.
	short := cases[0]
	short.Nth = 1000
	results := runAll(t, append(cases, short), false)
	for _, c := range cases {
		if err := verdict(c, results[c.name()], true); err != nil {
			t.Errorf("%s: %v", c.name(), err)
		}
	}
	if r := results[short.name()]; r.outcome != outNotReached || verdict(short, r, true) == nil {
		t.Errorf("%s: outcome %q (%v), want not reached and a failed verdict", short.name(), r.outcome, r.err)
	}
}

// checkRegistered fails for a registered point with neither a case nor a
// delegate, and for a delegate whose test is gone.
func checkRegistered(t *testing.T, cases []crashCase) {
	covered := map[failpoint.Name]bool{}
	for _, c := range cases {
		covered[c.row()] = true
	}
	for _, p := range progressSteps {
		if !covered[failpoint.Name("progress."+p)] {
			t.Errorf("progress step %s has no case", p)
		}
	}
	for _, name := range failpoint.StorageNames() {
		if !covered[name] && delegated[name] == "" {
			t.Errorf("crash point %s has no case: add one to tableCases or delegated", name)
		}
	}
	src, err := os.ReadFile(filepath.Join("..", "..", "apply", "crash_test.go"))
	if err != nil || !strings.Contains(string(src), "func TestEveryApplyBoundaryCrash(") {
		t.Errorf("delegated test apply.TestEveryApplyBoundaryCrash is gone: %v", err)
	}
	// Task f65: the harness cannot tear a reservation write with SIGKILL on
	// demand, so the removal of a torn file is covered there.
	src, err = os.ReadFile(filepath.Join("..", "..", "fsservice", "torn_reservation_test.go"))
	if err != nil || !strings.Contains(string(src), "func TestTornReservationRemovalStages(") {
		t.Errorf("delegated test fsservice.TestTornReservationRemovalStages is gone: %v", err)
	}
}

// coverageTable is the Markdown hook x outcome table of one run.
func coverageTable(cases []crashCase, results map[string]result) string {
	count := map[failpoint.Name]int{}
	outcomes := map[failpoint.Name]map[string]int{}
	for _, c := range cases {
		if outcomes[c.row()] == nil {
			outcomes[c.row()] = map[string]int{}
		}
		count[c.row()]++
		outcomes[c.row()][results[c.name()].outcome]++
	}
	var b strings.Builder
	fmt.Fprintf(&b, "\n| Point | Cases | %s | %s | %s | Other |\n|---|---|---|---|---|---|\n", outNone, outApplied, outAbsent)
	names := slices.Concat(failpoint.StorageNames(), segmentPoints, removePoints, undoPoints)
	for _, p := range progressSteps {
		names = append(names, failpoint.Name("progress."+p))
	}
	for _, name := range names {
		if d := delegated[name]; d != "" {
			fmt.Fprintf(&b, "| %s | - | - | - | - | delegated: %s |\n", name, d)
			continue
		}
		o := outcomes[name]
		other := []string{}
		for k, n := range o {
			if k != outNone && k != outApplied && k != outAbsent {
				other = append(other, fmt.Sprintf("%s: %d", k, n))
			}
		}
		sort.Strings(other)
		fmt.Fprintf(&b, "| %s | %d | %d | %d | %d | %s |\n", name, count[name], o[outNone], o[outApplied], o[outAbsent], strings.Join(other, ", "))
	}
	return b.String()
}

// TestStaleIndexMutantDies keeps the planted stale index at start (the
// mutant: no index rebuild). At least one point must then fail.
func TestStaleIndexMutantDies(t *testing.T) {
	var cases []crashCase
	for _, c := range tableCases() {
		if c.Arm == armLive && c.Progress == "" && (c.Hook == failpoint.StorageCommitMeta || c.Hook == failpoint.StorageLayerDropped || c.Hook == failpoint.ApplyAfterApply) {
			cases = append(cases, c)
		}
	}
	results := runAll(t, cases, true)
	killed := 0
	for name, r := range results {
		if r.outcome == outFailed {
			killed++
			t.Logf("mutant killed by %s: %v", name, r.err)
		}
	}
	if killed == 0 {
		t.Fatalf("the stale-index mutant survived all %d cases", len(cases))
	}
	t.Logf("the stale-index mutant failed %d of %d cases", killed, len(cases))
}

// defaultSeeds is the normal suite's seed count (S4 plan 4.4: 200 seeds).
const defaultSeeds = 200

// TestCrashSeeds is the seeded random soak: a random point, hit and
// workload per seed. HFS_CRASH_SEEDS=N runs N seeds (default 200; 0 under
// -short). A seed that does not reach its point counts but does not fail;
// any other result is judged by verdict, as in the table.
func TestCrashSeeds(t *testing.T) {
	t.Parallel() // beside TestRestartBoundedByHistory
	seeds := defaultSeeds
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
	cases := seedCases(seeds)
	results := runAll(t, cases, false)
	reached := 0
	for _, c := range cases {
		r := results[c.name()]
		if err := verdict(c, r, false); err != nil {
			t.Errorf("%s: %v", c.name(), err)
		} else if r.outcome != outNotReached {
			reached++
		}
	}
	t.Logf("%d of %d seeds reached their point", reached, len(cases))
}

// seedCases are the seeds' cases: every registered point the service
// reaches without a special arm, and the segment rotation stages (at their
// first few hits, as a short workload rotates only a few times).
func seedCases(seeds int) []crashCase {
	var points []failpoint.Name
	for _, name := range failpoint.StorageNames() {
		if delegated[name] == "" && !startOnly[name] && !reuseOnly(name) {
			points = append(points, name)
		}
	}
	points = append(points, segmentPoints...)
	var cases []crashCase
	for s := range seeds {
		seed := uint64(100 + s)
		c := crashCase{Hook: points[s%len(points)], Nth: 1 + seed*7%30, Arm: armLive, Seed: seed, Ops: 40 + int(seed%40)}
		if strings.HasPrefix(string(c.Hook), "segment.") {
			c.Nth = 1 + seed%3
		} else if s%5 == 4 {
			c.Arm = armReplay
		}
		cases = append(cases, c)
	}
	return cases
}

// TestVerdict pins the shared rule: since task b65 a reopen refusal fails at
// every point, rotation or not, and an outcome outside the four known ones
// (such as a65's F1/F2 refusal outcomes and d65's F3 one, fixed by f65)
// fails too.
func TestVerdict(t *testing.T) {
	refused := result{outFailed, errors.New("reopen refused: segment prefix changed")}
	stale := []string{"killed in rotation, first reopen refused (F1), second ok", "killed in rotation, every reopen refused (F2)",
		"killed in a reservation write, reopen refused (known failure d65-F3)", "bogus"}
	for _, h := range []failpoint.Name{failpoint.ApplyBeforeApply, failpoint.StorageCommitMeta, "segment.before-create", "segment.after-create"} {
		c := crashCase{Hook: h, Nth: 1, Arm: armLive, Seed: 1}
		for _, reach := range []bool{false, true} {
			if verdict(c, refused, reach) == nil {
				t.Errorf("%s: a reopen refusal passed", c.name())
			}
			for _, o := range stale {
				if verdict(c, result{outcome: o}, reach) == nil {
					t.Errorf("%s: outcome %q passed", c.name(), o)
				}
			}
			for _, o := range []string{outNone, outApplied, outAbsent} {
				if err := verdict(c, result{outcome: o}, reach); err != nil {
					t.Errorf("%s: outcome %q: %v", c.name(), o, err)
				}
			}
		}
		if verdict(c, result{outcome: outNotReached}, false) != nil || verdict(c, result{outcome: outNotReached}, true) == nil {
			t.Errorf("%s: not reached judged wrong", c.name())
		}
	}
	waiting := crashCase{Hook: failpoint.StorageHardLimitWait, Arm: armLive, InFlight: true, Seed: 1}
	if verdict(waiting, result{outcome: outNone}, true) == nil {
		t.Error("an in-flight case passed with nothing in flight")
	}
}
