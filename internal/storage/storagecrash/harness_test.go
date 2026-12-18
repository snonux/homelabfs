package storagecrash

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/failpoint"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
)

const childEnv = "HFS_STORAGECRASH_CHILD"

// arm says when the child enables the kill at its hook.
const (
	armLive   = "live"   // after the first start, during the workload
	armReplay = "replay" // after a clean stop, during the second start's replay
	armReap   = "reap"   // just before the release of the first reap
)

// crashCase is one SIGKILL at the Nth hit of Hook.
type crashCase struct {
	Hook failpoint.Name
	Nth  uint64
	Arm  string
	// SlowCommit sleeps at every commit-pages, so the worker reaches the
	// hard limit while a commit is pending.
	SlowCommit bool
	Seed       uint64
	Ops        int
}

func (c crashCase) name() string {
	s := fmt.Sprintf("%s#%d/%s", strings.TrimPrefix(string(c.Hook), "storage."), c.Nth, c.Arm)
	if c.Seed != 1 {
		s += fmt.Sprintf("/seed%d", c.Seed)
	}
	return s
}

// durable reports whether the in-flight command's frame is durable when
// the hook is reached on the worker: the apply boundaries and the store's
// own apply points all follow the journal fsync of that command.
func (c crashCase) durable() bool {
	switch c.Hook {
	case failpoint.ApplyBeforeApply, failpoint.ApplyAfterApply, failpoint.StorageOverlayBuilt,
		failpoint.StoragePayloadWritten, failpoint.StorageSumUpdated, failpoint.StorageApplyMerged:
		return c.Arm != armReap
	}
	return false
}

// rotation reports whether the kill can land inside a segment rotation:
// at the rotation stages, and at the committer's points, which run off the
// worker while it may be rotating (F1 and F2 are then possible outcomes).
func (c crashCase) rotation() bool {
	switch c.Hook {
	case failpoint.StorageCommitPages, failpoint.StorageCommitMeta, failpoint.StorageCommitReread, failpoint.StorageLayerDropped:
		return true
	}
	return strings.HasPrefix(string(c.Hook), "segment.")
}

type childSpec struct {
	Volume volume
	Case   crashCase
}

// Outcomes of one case.
const (
	outNotReached = "not reached"
	outNone       = "killed, nothing in flight"
	outApplied    = "killed, in-flight applied"
	outAbsent     = "killed, in-flight absent"
	outFailed     = "FAILED"
	// outRefusedOnce is finding F1: the first reopen after a kill in a
	// segment rotation is refused, the second serves and reads back right.
	outRefusedOnce = "killed in rotation, first reopen refused (F1), second ok"
	// outRefusedF2 is finding F2: an empty next segment refuses every
	// reopen. Expected only at segment.after-create (a ratchet: a fix
	// turns the case red until the table is updated).
	outRefusedF2 = "killed in rotation, every reopen refused (F2)"
)

type result struct {
	outcome string
	err     error
}

// TestCrashChild is the child process. It does nothing in a normal run.
func TestCrashChild(t *testing.T) {
	raw := os.Getenv(childEnv)
	if raw == "" {
		t.Skip("crash child: run only by the harness")
	}
	var spec childSpec
	if err := json.Unmarshal([]byte(raw), &spec); err != nil {
		t.Fatal(err)
	}
	pipe := os.NewFile(3, "report")
	var mu sync.Mutex
	report := func(line string) {
		mu.Lock()
		defer mu.Unlock()
		if _, err := pipe.WriteString(line + "\n"); err != nil {
			panic(err)
		}
	}
	c := spec.Case
	reg, ctl := failpoint.NewForTesting()
	if c.SlowCommit {
		if _, err := ctl.Enable(failpoint.StorageCommitPages, failpoint.Rule{Action: failpoint.Sleep, Duration: 20 * time.Millisecond}); err != nil {
			t.Fatal(err)
		}
	}
	kill := func() {
		report("K")
		_ = syscall.Kill(os.Getpid(), syscall.SIGKILL)
		select {}
	}
	// The segment writer's own stages (4.1 rotation row) are not failpoint
	// names: they come through segment.Options.Failpoint.
	var segmentArmed atomic.Bool
	var segmentHits atomic.Uint64
	n := attach(t, spec.Volume, reg)
	n.c.Segment.Failpoint = func(stage string) error {
		if segmentArmed.Load() && "segment."+stage == string(c.Hook) && segmentHits.Add(1) == c.Nth {
			kill()
		}
		return nil
	}
	armed := false
	arm := func() {
		if armed {
			return
		}
		armed = true
		if strings.HasPrefix(string(c.Hook), "segment.") {
			segmentArmed.Store(true)
			return
		}
		a, err := ctl.Enable(c.Hook, failpoint.Rule{Action: failpoint.Block, Nth: c.Nth})
		if err != nil {
			t.Fatal(err)
		}
		go func() {
			<-a.Triggered()
			kill()
		}()
	}
	if err := n.start(1); err != nil {
		t.Fatal(err)
	}
	if c.Arm == armLive {
		arm()
	}
	for i, o := range script(c.Seed, c.Ops) {
		at := strconv.Itoa(i)
		err := n.run(o, func(s string) { report(s + " " + at) }, func() {
			if c.Arm == armReap {
				arm()
			}
		})
		if err != nil {
			t.Fatalf("op %d (%v): %v", i, o, err)
		}
	}
	if c.Arm == armReplay {
		if err := n.stop(); err != nil {
			t.Fatal(err)
		}
		arm()
		if err := n.start(2); err != nil {
			t.Fatal(err)
		}
	}
	report("D")
	n.close()
}

// runChild runs one case in a child process and returns what it reported:
// the acknowledged commands, the one in flight (-1 for none) and whether it
// was killed at the hook.
func runChild(t *testing.T, v volume, c crashCase) (acked map[int]bool, inFlight int, killed bool, err error) {
	raw, err := json.Marshal(childSpec{Volume: v, Case: c})
	if err != nil {
		return nil, 0, false, err
	}
	r, w, err := os.Pipe()
	if err != nil {
		return nil, 0, false, err
	}
	defer func() { _ = r.Close() }()
	cmd := exec.Command(os.Args[0], "-test.run=^TestCrashChild$", "-test.count=1")
	cmd.Env = append(os.Environ(), childEnv+"="+string(raw))
	cmd.ExtraFiles = []*os.File{w}
	var out strings.Builder
	cmd.Stdout, cmd.Stderr = &out, &out
	if err = cmd.Start(); err != nil {
		_ = w.Close()
		return nil, 0, false, err
	}
	_ = w.Close()
	acked, inFlight = map[int]bool{}, -1
	done := false
	scan := bufio.NewScanner(r)
	for scan.Scan() {
		f := strings.Fields(scan.Text())
		switch f[0] {
		case "K":
			killed = true
		case "D":
			done = true
		case "S", "A":
			i, _ := strconv.Atoi(f[1])
			if f[0] == "S" {
				inFlight = i
			} else {
				acked[i], inFlight = true, -1
			}
		}
	}
	waitErr := cmd.Wait()
	var exit *exec.ExitError
	switch {
	case killed:
		if !errors.As(waitErr, &exit) || exit.Sys().(syscall.WaitStatus).Signal() != syscall.SIGKILL {
			return nil, 0, false, fmt.Errorf("child reached the hook but did not die by SIGKILL: %v\n%s", waitErr, out.String())
		}
	case done && waitErr == nil:
	default:
		return nil, 0, false, fmt.Errorf("child failed: %v\n%s", waitErr, out.String())
	}
	return acked, inFlight, killed, nil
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
// planted in the new data root; mutant keeps it there.
func reopen(t *testing.T, v volume, mutant bool) (*node, error) {
	reg, ctl := failpoint.NewForTesting()
	n := attach(t, v, reg)
	k := latestWorkspace(v.Base) + 1
	// The newest index.db of a crashed workspace (a child killed early in
	// its start has none yet).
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
		if stale == "" {
			planted <- errors.New("no crashed workspace has an index.db")
			plant.Release()
			return
		}
		raw, err := os.ReadFile(stale)
		if err == nil {
			err = os.WriteFile(filepath.Join(workspaceDir(v.Base, k), "data", "index.db"), raw, 0o600)
		}
		planted <- err
		plant.Release()
	}()
	if mutant {
		if _, err = ctl.Enable(failpoint.StorageIndexKeep, failpoint.Rule{Action: failpoint.ReturnError, Err: errors.New("mutant: keep the stale index")}); err != nil {
			t.Fatal(err)
		}
	}
	err = n.start(k)
	select {
	case e := <-planted:
		if e != nil {
			n.close()
			return nil, fmt.Errorf("plant stale index: %w", e)
		}
	default:
		n.close()
		return nil, fmt.Errorf("the index reset point was not reached at start: %w", err)
	}
	if err != nil {
		n.close()
		return nil, fmt.Errorf("reopen refused: %w", err)
	}
	// Every crashed workspace is preserved: its data root still holds its
	// format marker.
	for j := uint64(1); j < k; j++ {
		if _, e := os.Stat(filepath.Join(workspaceDir(v.Base, j), "data", "format.json")); e != nil {
			n.close()
			return nil, fmt.Errorf("crashed workspace %d not preserved: %v", j, e)
		}
	}
	return n, nil
}

func fileExists(p string) bool { _, err := os.Stat(p); return err == nil }

// sealedTail reports whether the journal's last frame is a SEAL: the
// child died in a rotation after the SEAL and before the next OPEN (with or
// without the rename of the sealed segment).
func sealedTail(t *testing.T, v volume) bool {
	n := attach(t, v, nil)
	defer n.close()
	var last any
	c := segment.NewCursor(n.c.Source, n.c.Stream, n.c.Segment.Recovery)
	err := c.Refresh(context.Background(), func() { last = nil }, func(e segment.Entry) error { last = e.Record.Payload; return nil })
	_, sealed := last.(record.SegmentSeal)
	return err == nil && sealed
}

// emptyOpenSegment reports whether the journal holds an empty open segment
// file (the next segment created, its OPEN not yet written).
func emptyOpenSegment(base string) bool {
	empty := false
	_ = filepath.WalkDir(filepath.Join(base, "source"), func(p string, d fs.DirEntry, err error) error {
		if err == nil && strings.HasSuffix(p, "-open.hfj") {
			if info, e := d.Info(); e == nil && info.Size() == 0 {
				empty = true
			}
		}
		return nil
	})
	return empty
}

// runCase runs one case end to end and returns its outcome.
func runCase(t *testing.T, c crashCase, mutant bool) result {
	v := format(t, t.TempDir())
	acked, inFlight, killed, err := runChild(t, v, c)
	if err != nil {
		return result{outFailed, err}
	}
	if !killed {
		return result{outcome: outNotReached}
	}
	ops := script(c.Seed, c.Ops)
	before := map[string][]byte{}
	for i, o := range ops {
		if i == inFlight {
			break
		}
		if !acked[i] {
			if inFlight < 0 {
				break
			}
			return result{outFailed, fmt.Errorf("op %d not acknowledged before the in-flight op %d", i, inFlight)}
		}
		o.applyTo(before)
	}
	refusedOnce := false
	sealed, empty := sealedTail(t, v), emptyOpenSegment(v.Base)
	n, err := reopen(t, v, mutant)
	if err != nil && empty && errors.Is(err, segment.ErrCorrupt) && strings.Contains(err.Error(), "missing/incomplete OPEN") {
		// Finding F2 (task a65): a kill after the next segment's file is
		// created and before its OPEN is written leaves an empty open
		// segment; recovery refuses it as corruption on every reopen
		// (fsservice admits no segment repair). The acknowledged frames
		// are all in the sealed segments; nothing reads them back.
		return result{outcome: outRefusedF2}
	}
	if err != nil && sealed && errors.Is(err, segment.ErrPrefixChanged) {
		// Finding F1 (task a65): after a kill between a segment's SEAL and
		// the next OPEN, the first reopen replays the sealed history, its
		// new writer then appends the next OPEN, and the tail check refuses
		// that frame. The volume fails closed and the next reopen serves.
		// Counted as its own outcome, not as a pass.
		refusedOnce = true
		n, err = reopen(t, v, mutant)
	}
	if err != nil {
		return result{outFailed, err}
	}
	defer n.close()
	got, err := n.snapshot()
	if err != nil {
		return result{outFailed, fmt.Errorf("read back: %w", err)}
	}
	if inFlight < 0 {
		if d := diff(got, before); d != "" {
			return result{outFailed, fmt.Errorf("after %d acknowledged ops: %s", len(acked), d)}
		}
		if err = n.stop(); err != nil {
			return result{outFailed, err}
		}
		if refusedOnce {
			return result{outcome: outRefusedOnce}
		}
		return result{outcome: outNone}
	}
	after := clone(before)
	ops[inFlight].applyTo(after)
	outcome := outAbsent
	if diff(got, after) == "" {
		outcome = outApplied
	} else if d := diff(got, before); d != "" {
		return result{outFailed, fmt.Errorf("in-flight op %d (%v) neither absent nor applied: %s", inFlight, ops[inFlight], d)}
	}
	if outcome == outAbsent && c.durable() {
		return result{outFailed, fmt.Errorf("in-flight op %d (%v) lost although its frame was durable at %s", inFlight, ops[inFlight], c.Hook)}
	}
	if err = n.stop(); err != nil {
		return result{outFailed, err}
	}
	if refusedOnce {
		outcome = outRefusedOnce
	}
	return result{outcome: outcome}
}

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
	add(failpoint.StorageIndexReset, armReplay, false, 1)
	add(failpoint.StorageCut, armReplay, false, 2)
	for _, p := range segmentPoints {
		add(p, armLive, false, 1, 3)
	}
	return cs
}

// segmentPoints are the segment writer's rotation stages (4.1): the SEAL is
// synced but the segment not renamed; sealed and renamed, no next segment;
// the next segment created but its OPEN not written.
var segmentPoints = []failpoint.Name{"segment.before-rename", "segment.before-create", "segment.after-create"}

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

// TestCrashCoverage is the hook x outcome table: SIGKILL of a child at every
// named point, reopen, compare with the acknowledged model. It fails if a
// registered point has no case, if a case does not reach its point, or if
// any reopen loses an acknowledged byte or shows one never sent.
func TestCrashCoverage(t *testing.T) {
	cases := tableCases()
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
	results := runAll(t, cases, false)
	type row struct {
		cases    int
		outcomes map[string]int
	}
	rows := map[failpoint.Name]*row{}
	for _, c := range cases {
		r := results[c.name()]
		if rows[c.Hook] == nil {
			rows[c.Hook] = &row{outcomes: map[string]int{}}
		}
		rows[c.Hook].cases++
		rows[c.Hook].outcomes[r.outcome]++
		switch {
		case (r.outcome == outRefusedF2 || r.outcome == outRefusedOnce) && !c.rotation():
			t.Errorf("%s: %s, but this point cannot be inside a rotation", c.name(), r.outcome)
		case c.Hook == "segment.after-create" && r.outcome != outRefusedF2:
			t.Errorf("%s: %s (err %v), want the known F2 refusal: if F2 is fixed, update the table and the plan", c.name(), r.outcome, r.err)
		case r.outcome == outFailed:
			t.Errorf("%s: %v", c.name(), r.err)
		case r.outcome == outNotReached:
			t.Errorf("%s: the child finished without reaching the point", c.name())
		}
	}
	var b strings.Builder
	fmt.Fprintf(&b, "\n| Point | Cases | %s | %s | %s | Other |\n|---|---|---|---|---|---|\n", outNone, outApplied, outAbsent)
	for _, name := range append(failpoint.StorageNames(), segmentPoints...) {
		if d := delegated[name]; d != "" {
			fmt.Fprintf(&b, "| %s | - | - | - | - | delegated: %s |\n", name, d)
			continue
		}
		r := rows[name]
		other := []string{}
		for o, k := range r.outcomes {
			if o != outNone && o != outApplied && o != outAbsent {
				other = append(other, fmt.Sprintf("%s: %d", o, k))
			}
		}
		sort.Strings(other)
		fmt.Fprintf(&b, "| %s | %d | %d | %d | %d | %s |\n", name, r.cases, r.outcomes[outNone], r.outcomes[outApplied], r.outcomes[outAbsent], strings.Join(other, ", "))
	}
	t.Log(b.String())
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

// TestCrashSeeds is the seeded random soak: a random point, hit and
// workload per seed. HFS_CRASH_SEEDS=N runs N seeds (default 8; 0 under
// -short). A seed that does not reach its point counts but does not fail.
func TestCrashSeeds(t *testing.T) {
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
	var live []failpoint.Name
	for _, name := range failpoint.StorageNames() {
		if delegated[name] == "" && name != failpoint.StorageHardLimitWait && name != failpoint.StorageIndexReset {
			live = append(live, name)
		}
	}
	var cases []crashCase
	for s := range seeds {
		seed := uint64(100 + s)
		arm := armLive
		if s%5 == 4 {
			arm = armReplay
		}
		cases = append(cases, crashCase{Hook: live[s%len(live)], Nth: 1 + seed*7%30, Arm: arm, Seed: seed, Ops: 40 + int(seed%40)})
	}
	results := runAll(t, cases, false)
	reached := 0
	for name, r := range results {
		switch r.outcome {
		case outFailed:
			t.Errorf("%s: %v", name, r.err)
		case outNotReached:
		default:
			reached++
		}
	}
	t.Logf("%d of %d seeds reached their point", reached, len(cases))
}
