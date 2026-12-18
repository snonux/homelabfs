package storagecrash

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"

	"git.buetow.org/homelabfs/internal/failpoint"
	"git.buetow.org/homelabfs/internal/fsapi"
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
	for _, p := range segmentPoints {
		add(p, armLive, false, 1, 3)
	}
	for _, p := range removePoints {
		for _, cut := range []uint64{1, 3} {
			cs = append(cs, crashCase{Hook: p, Nth: 1, Arm: armRestart, CutNth: cut, Seed: 1, Ops: ops})
		}
	}
	return cs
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
// a rotation or not; an outcome outside the known four fails too.
func verdict(c crashCase, r result, mustReach bool) error {
	switch r.outcome {
	case outFailed:
		return r.err
	case outNotReached:
		if mustReach {
			return errors.New("the child finished without reaching the point")
		}
		return nil
	case outNone:
		if c.InFlight {
			return errors.New("killed with no client command in flight")
		}
		return nil
	case outApplied, outAbsent:
		return nil
	case outTorn:
		if tornKnown != "" {
			return nil
		}
	}
	return fmt.Errorf("outcome %q is not allowed: a reopen must serve after every kill (task b65)", r.outcome)
}

// TestCrashCoverage is the hook x outcome table: SIGKILL of a child at every
// named point, reopen, compare with the acknowledged model. It fails if a
// registered point has no case, if a case does not reach its point, or if
// any reopen loses an acknowledged byte or shows one never sent.
func TestCrashCoverage(t *testing.T) {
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

// checkRegistered fails for a registered point with neither a case nor a
// delegate, and for a delegate whose test is gone.
func checkRegistered(t *testing.T, cases []crashCase) {
	covered := map[failpoint.Name]bool{}
	for _, c := range cases {
		covered[c.Hook] = true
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
}

// coverageTable is the Markdown hook x outcome table of one run.
func coverageTable(cases []crashCase, results map[string]result) string {
	count := map[failpoint.Name]int{}
	outcomes := map[failpoint.Name]map[string]int{}
	for _, c := range cases {
		if outcomes[c.Hook] == nil {
			outcomes[c.Hook] = map[string]int{}
		}
		count[c.Hook]++
		outcomes[c.Hook][results[c.name()].outcome]++
	}
	var b strings.Builder
	fmt.Fprintf(&b, "\n| Point | Cases | %s | %s | %s | Other |\n|---|---|---|---|---|---|\n", outNone, outApplied, outAbsent)
	for _, name := range append(append(failpoint.StorageNames(), segmentPoints...), removePoints...) {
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
		if c.Arm == armLive && (c.Hook == failpoint.StorageCommitMeta || c.Hook == failpoint.StorageLayerDropped || c.Hook == failpoint.ApplyAfterApply) {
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
		if r.outcome == outTorn {
			t.Logf("%s: %s", c.name(), r.outcome)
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
		if delegated[name] == "" && name != failpoint.StorageHardLimitWait && name != failpoint.StorageIndexReset {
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
// (such as a65's F1/F2 refusal outcomes) fails too.
func TestVerdict(t *testing.T) {
	refused := result{outFailed, errors.New("reopen refused: segment prefix changed")}
	stale := []string{"killed in rotation, first reopen refused (F1), second ok", "killed in rotation, every reopen refused (F2)", "bogus"}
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
	if err := verdict(crashCase{Hook: failpoint.StorageCommitMeta, Seed: 1}, result{outcome: outTorn}, true); (err == nil) != (tornKnown != "") {
		t.Errorf("the d65-F3 outcome judged %v while marked %q", err, tornKnown)
	}
	waiting := crashCase{Hook: failpoint.StorageHardLimitWait, Arm: armLive, InFlight: true, Seed: 1}
	if verdict(waiting, result{outcome: outNone}, true) == nil {
		t.Error("an in-flight case passed with nothing in flight")
	}
}

// TestTornReservationReopens pins known failure d65-F3 deterministically: a
// reservation file torn by a kill (empty, or cut inside its 104 bytes) next
// to a served volume. Its create never reached the journal, so the volume
// must still reopen. Today every reopen refuses it as INVALID: skipped as a
// known failure while tornKnown is set; once it reopens, the mark must go.
func TestTornReservationReopens(t *testing.T) {
	for _, size := range []int{0, 50} {
		t.Run(strconv.Itoa(size), func(t *testing.T) {
			t.Parallel()
			v := format(t, t.TempDir())
			n := attach(t, v, nil)
			if err := n.start(1); err != nil {
				t.Fatal(err)
			}
			if err := n.run(op{Kind: "create", Name: "kept"}, func(string) {}, func() {}); err != nil {
				t.Fatal(err)
			}
			err := n.stop()
			n.close()
			if err != nil {
				t.Fatal(err)
			}
			torn := filepath.Join(v.Base, "reservations", "allocation-"+uid(4242).String()+".hfr")
			if err = os.WriteFile(torn, make([]byte, size), 0o600); err != nil {
				t.Fatal(err)
			}
			tornReopen(t, v)
		})
	}
}

// tornReopen reopens a volume holding a torn reservation and judges it
// against the d65-F3 mark.
func tornReopen(t *testing.T, v volume) {
	m := attach(t, v, nil)
	defer m.close()
	err := m.start(latestWorkspace(v.Base) + 1)
	switch {
	case err != nil && tornKnown != "" && errors.Is(err, fsapi.Invalid):
		t.Skipf("known failure (%s): a torn reservation file refuses the reopen: %v", tornKnown, err)
	case err != nil:
		t.Fatalf("reopen with a torn reservation file: %v", err)
	case tornKnown != "":
		t.Fatalf("a torn reservation file reopens now: clear tornKnown (%s)", tornKnown)
	}
	got, err := m.snapshot()
	if err != nil || diff(got, map[string][]byte{"kept": {}}) != "" {
		t.Fatalf("read back %v: %v", got, err)
	}
}
