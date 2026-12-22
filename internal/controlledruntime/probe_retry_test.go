//go:build linux || freebsd

package controlledruntime

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/guestbridge"
)

// probeResult is one scripted phase probe outcome.
type probeResult struct {
	observed installedObservation
	err      error
}

// scriptedProbe installs a probe that returns results in order (a probe past
// the script fails the test) and a pause seam that records each pause without
// sleeping. It returns the probe and pause counters.
func scriptedProbe(t *testing.T, a *Admission, results ...probeResult) (probes, pauses *atomic.Int32) {
	t.Helper()
	probes, pauses = &atomic.Int32{}, &atomic.Int32{}
	a.probe = func(context.Context) (installedObservation, error) {
		n := int(probes.Add(1))
		if n > len(results) {
			t.Errorf("probe %d beyond the scripted %d", n, len(results))
			return installedObservation{}, fsapi.IO
		}
		return results[n-1].observed, results[n-1].err
	}
	a.pause = func(_ context.Context, d time.Duration) error {
		if d != probeRetryPause {
			t.Errorf("retry pause %v, want %v", d, probeRetryPause)
		}
		pauses.Add(1)
		return nil
	}
	return probes, pauses
}

func probeFailed(reason string) error {
	return &guestbridge.GuestProbeError{Reason: reason, Status: 255, Stderr: "Connection reset by peer", Err: errors.New("exit status 255")}
}

// A probe that failed without completing an observation (SSH, TIMEOUT, START,
// UNSTABLE) runs once more, and only that second, good observation commits.
func TestPhaseProbeRetryOnceThenCommits(t *testing.T) {
	r := newSourceRigProtocol(t, guestbridge.ControlledProtocol())
	a := r.admission
	for _, reason := range []string{guestbridge.GuestProbeSSH, guestbridge.GuestProbeTimeout, guestbridge.GuestProbeStart, guestbridge.GuestProbeUnstable} {
		good := a.installed
		probes, pauses := scriptedProbe(t, a, probeResult{err: probeFailed(reason)}, probeResult{observed: good})
		if err := a.Refresh(t.Context()); err != nil {
			t.Fatalf("%s then good: %v", reason, err)
		}
		if a.fenced || probes.Load() != 2 || pauses.Load() != 1 {
			t.Fatalf("%s then good: fenced %v after %d probes, %d pauses", reason, a.fenced, probes.Load(), pauses.Load())
		}
		// The recovered retry is recorded: the first failure's class and the
		// count of recovered retries reach the admission's OBSERVE evidence
		// (whose own refresh probes once more, successfully).
		goodProbe(a)
		e := captureAdmission(t.Context(), a)
		if e.LastProbeRetry != "GUEST_PROBE:"+reason {
			t.Fatalf("%s then good: evidence records last retry %q", reason, e.LastProbeRetry)
		}
	}
	goodProbe(a)
	if e := captureAdmission(t.Context(), a); e.ProbeRetries != 4 || e.Fenced {
		t.Fatalf("evidence records %d recovered retries, fenced %v", e.ProbeRetries, e.Fenced)
	}
}

// goodProbe makes every later probe of a return its installed observation.
func goodProbe(a *Admission) {
	good := a.installed
	a.probe = func(context.Context) (installedObservation, error) { return good, nil }
}

// A refresh that needed no retry records none, and the evidence keeps its
// old bytes (both fields are omitted).
func TestPhaseProbeNoRetryRecordsNothing(t *testing.T) {
	r := newSourceRigProtocol(t, guestbridge.ControlledProtocol())
	e := captureAdmission(t.Context(), r.admission)
	raw, err := json.Marshal(e)
	if err != nil || e.ProbeRetries != 0 || e.LastProbeRetry != "" || strings.Contains(string(raw), "probe_retr") {
		t.Fatalf("no-retry evidence %s (%v)", raw, err)
	}
}

// flakyObserverFixture is liveObserverFixture whose pinned ssh primitive
// exits 255 (ssh's own failure status) on its first failures runs, then
// prints o. runs reports how many times it ran.
func flakyObserverFixture(t *testing.T, o installedObservation, failures int) (GuestObserver, func() int) {
	t.Helper()
	dir := t.TempDir()
	file, count := filepath.Join(dir, "kernel-observation.json"), filepath.Join(dir, "runs")
	raw, err := canonicalJSON(o)
	require(t, err)
	require(t, os.WriteFile(file, raw, 0600))
	quotedFile, _ := json.Marshal(file)
	quotedCount, _ := json.Marshal(count)
	script := "#!" + fixturePython(t) + "\nimport sys,pathlib\nc=pathlib.Path(" + string(quotedCount) + ")\nn=len(c.read_text()) if c.exists() else 0\nc.write_text('x'*(n+1))\n" +
		"if n < " + strconv.Itoa(failures) + ":\n    sys.stderr.write('kex_exchange_identification: Connection reset by peer\\n')\n    sys.exit(255)\n" +
		"sys.stdout.write(pathlib.Path(" + string(quotedFile) + ").read_text())\n"
	ssh := filepath.Join(dir, "pinned-ssh-primitive")
	require(t, os.WriteFile(ssh, []byte(script), 0500))
	hosts, key := filepath.Join(dir, "known_hosts"), filepath.Join(dir, "identity")
	require(t, os.WriteFile(hosts, []byte("fixture host"), 0600))
	require(t, os.WriteFile(key, []byte("fixture key"), 0600))
	runs := func() int {
		data, _ := os.ReadFile(count)
		return len(data)
	}
	return GuestObserver{SSH: ssh, SSHHash: sha256.Sum256([]byte(script)), KnownHosts: hosts, KnownHostsHash: sha256.Sum256([]byte("fixture host")), Identity: key, Host: "guest.test", ManifestHash: sha256.Sum256([]byte("manifest"))}, runs
}

// The real observePhase/execProbe path: a pinned ssh that exits 255 once
// yields the production GuestProbeError (SSH), which the retry recognises, so
// the second, good run commits. Pins that runProbe does not wrap the error.
func TestPhaseProbeRetryRealSSHFailure(t *testing.T) {
	r := newSourceRigProtocol(t, guestbridge.ControlledProtocol())
	observer, runs := flakyObserverFixture(t, r.admission.installed, 1)
	r.admission.observer, r.admission.probe = observer, nil
	if err := r.admission.Refresh(t.Context()); err != nil || runs() != 2 || r.admission.fenced {
		t.Fatalf("real ssh 255 then good: %v after %d runs, fenced %v", err, runs(), r.admission.fenced)
	}
	if e := captureAdmission(t.Context(), r.admission); e.LastProbeRetry != "GUEST_PROBE:SSH" {
		t.Fatalf("evidence records last retry %q", e.LastProbeRetry)
	}

	r = newSourceRigProtocol(t, guestbridge.ControlledProtocol())
	observer, runs = flakyObserverFixture(t, r.admission.installed, 2)
	r.admission.observer, r.admission.probe = observer, nil
	err := r.admission.Refresh(t.Context())
	if guestbridge.ErrorClass(err) != "GUEST_PROBE:SSH:RETRY" || runs() != 2 || !r.admission.fenced || !strings.Contains(err.Error(), "Connection reset by peer") {
		t.Fatalf("real ssh 255 twice: %v after %d runs, fenced %v", err, runs(), r.admission.fenced)
	}
}

// Both probes failing fences with the second error, which names the retry;
// the next refresh is Unavailable without a third probe.
func TestPhaseProbeRetryFailsClosedWithSecondError(t *testing.T) {
	a := &Admission{}
	second := &guestbridge.GuestProbeError{Reason: guestbridge.GuestProbeTimeout, Status: -1, Stderr: "second", Err: context.DeadlineExceeded}
	probes, pauses := scriptedProbe(t, a, probeResult{err: probeFailed(guestbridge.GuestProbeSSH)}, probeResult{err: second})
	err := a.Refresh(t.Context())
	if err == nil || !a.fenced || probes.Load() != 2 || pauses.Load() != 1 {
		t.Fatalf("double failure: %v, fenced %v after %d probes, %d pauses", err, a.fenced, probes.Load(), pauses.Load())
	}
	for _, part := range []string{"retry", "attempt 2", "GUEST_PROBE:TIMEOUT:RETRY", `"second"`} {
		if !strings.Contains(err.Error(), part) {
			t.Fatalf("retry error %q lacks %q", err, part)
		}
	}
	if got := guestbridge.ErrorClass(err); got != "GUEST_PROBE:TIMEOUT:RETRY" {
		t.Fatalf("refused cell class %q", got)
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("retry error lost its cause: %v", err)
	}
	if second.Attempt != 0 {
		t.Fatal("the probe's own error was mutated")
	}
	if a.probeRetries != 0 || a.lastProbeRetry != "" {
		t.Fatalf("failed retry recorded as recovered: %d, %q", a.probeRetries, a.lastProbeRetry)
	}
	if err = a.Refresh(t.Context()); !errors.Is(err, fsapi.Unavailable) || probes.Load() != 2 {
		t.Fatalf("fenced admission refreshed again: %v after %d probes", err, probes.Load())
	}
}

// A second failure that is not a GuestProbeError still names the retry.
func TestPhaseProbeRetryWrapsOtherSecondError(t *testing.T) {
	a := &Admission{}
	scriptedProbe(t, a, probeResult{err: probeFailed(guestbridge.GuestProbeStart)}, probeResult{err: fsapi.Permission})
	err := a.Refresh(t.Context())
	if got := guestbridge.ErrorClass(err); got != "GUEST_PROBE:OTHER:RETRY" || !errors.Is(err, fsapi.Permission) || !strings.Contains(err.Error(), "retry") {
		t.Fatalf("second non-probe error %v, class %q", err, guestbridge.ErrorClass(err))
	}
}

// REFUSED, EXIT, an unknown reason and a non-probe error fence after one probe.
func TestPhaseProbeNoRetryFencesAtOnce(t *testing.T) {
	for _, first := range []error{probeFailed(guestbridge.GuestProbeRefused), probeFailed(guestbridge.GuestProbeExit), probeFailed("bogus"), fsapi.IO, fsapi.Permission} {
		a := &Admission{}
		probes, pauses := scriptedProbe(t, a, probeResult{err: first})
		err := a.Refresh(t.Context())
		if err != first || !a.fenced || probes.Load() != 1 || pauses.Load() != 0 {
			t.Fatalf("%v: got %v, fenced %v after %d probes, %d pauses", first, err, a.fenced, probes.Load(), pauses.Load())
		}
		if strings.Contains(guestbridge.ErrorClass(err), "RETRY") {
			t.Fatalf("%v: first failure class %q", first, guestbridge.ErrorClass(err))
		}
	}
}

// The retry's observation still passes the unchanged commit checks: a boot ID
// change is refused by accept (its scopes no longer match the boot), a kernel
// change by the identity comparison (Stale). Both fence for good.
func TestPhaseProbeRetryIdentityChangeFences(t *testing.T) {
	r := newSourceRigProtocol(t, guestbridge.ControlledProtocol())
	rebooted := r.admission.installed
	rebooted.BootID, rebooted.Admission.BootID = testUUID(201).String(), testUUID(201).String()
	probes, _ := scriptedProbe(t, r.admission, probeResult{err: probeFailed(guestbridge.GuestProbeSSH)}, probeResult{observed: rebooted})
	if err := r.admission.Refresh(t.Context()); !errors.Is(err, fsapi.Permission) || !r.admission.fenced || probes.Load() != 2 {
		t.Fatalf("rebooted retry: %v, fenced %v after %d probes", err, r.admission.fenced, probes.Load())
	}

	r = newSourceRigProtocol(t, guestbridge.ControlledProtocol())
	rebuilt := r.admission.installed
	rebuilt.KernelBuildID = strings.Repeat("cd", 20)
	probes, _ = scriptedProbe(t, r.admission, probeResult{err: probeFailed(guestbridge.GuestProbeTimeout)}, probeResult{observed: rebuilt})
	if err := r.admission.Refresh(t.Context()); !errors.Is(err, fsapi.Stale) || !r.admission.fenced || probes.Load() != 2 {
		t.Fatalf("rebuilt-kernel retry: %v, fenced %v after %d probes", err, r.admission.fenced, probes.Load())
	}
	if err := r.admission.Refresh(t.Context()); !errors.Is(err, fsapi.Unavailable) || probes.Load() != 2 {
		t.Fatalf("fenced admission refreshed again: %v after %d probes", err, probes.Load())
	}

	r = newSourceRigProtocol(t, guestbridge.ControlledProtocol())
	reloaded := r.admission.installed
	reloaded.Modules = map[string]string{"hfs_extra": strings.Repeat("ef", 20)}
	probes, _ = scriptedProbe(t, r.admission, probeResult{err: probeFailed(guestbridge.GuestProbeUnstable)}, probeResult{observed: reloaded})
	if err := r.admission.Refresh(t.Context()); !errors.Is(err, fsapi.Stale) || !r.admission.fenced || probes.Load() != 2 {
		t.Fatalf("changed-module retry: %v, fenced %v after %d probes", err, r.admission.fenced, probes.Load())
	}
}

// No retry when the caller's deadline cannot fit the pause plus the minimum
// retry budget, when ctx ended during the first probe, or when the pause is
// cut short.
func TestPhaseProbeRetryRespectsContext(t *testing.T) {
	short, cancel := context.WithTimeout(t.Context(), probeRetryPause+probeRetryMinimum-time.Millisecond)
	defer cancel()
	a := &Admission{}
	probes, pauses := scriptedProbe(t, a, probeResult{err: probeFailed(guestbridge.GuestProbeSSH)})
	if err := a.Refresh(short); err == nil || !a.fenced || probes.Load() != 1 || pauses.Load() != 0 {
		t.Fatalf("short deadline: %v, fenced %v after %d probes, %d pauses", err, a.fenced, probes.Load(), pauses.Load())
	}

	// Room to spare: well over one pause plus the minimum retry budget.
	roomy, cancelRoomy := context.WithTimeout(t.Context(), probeRetryPause+probeRetryMinimum+time.Minute)
	defer cancelRoomy()
	a = &Admission{}
	probes, _ = scriptedProbe(t, a, probeResult{err: probeFailed(guestbridge.GuestProbeSSH)}, probeResult{err: probeFailed(guestbridge.GuestProbeSSH)})
	_ = a.Refresh(roomy)
	if probes.Load() != 2 {
		t.Fatalf("roomy deadline ran %d probes", probes.Load())
	}

	ended, end := context.WithCancel(t.Context())
	a = &Admission{}
	probes, pauses = scriptedProbe(t, a, probeResult{err: probeFailed(guestbridge.GuestProbeTimeout)})
	inner := a.probe
	a.probe = func(ctx context.Context) (installedObservation, error) { end(); return inner(ctx) }
	if err := a.Refresh(ended); err == nil || !a.fenced || probes.Load() != 1 || pauses.Load() != 0 {
		t.Fatalf("ended ctx: %v, fenced %v after %d probes, %d pauses", err, a.fenced, probes.Load(), pauses.Load())
	}

	a = &Admission{}
	probes, _ = scriptedProbe(t, a, probeResult{err: probeFailed(guestbridge.GuestProbeSSH)})
	a.pause = func(context.Context, time.Duration) error { return context.Canceled }
	if err := a.Refresh(t.Context()); err == nil || !a.fenced || probes.Load() != 1 || strings.Contains(err.Error(), "retry") {
		t.Fatalf("cut pause: %v, fenced %v after %d probes", err, a.fenced, probes.Load())
	}
}

// The default pause sleeps and honours ctx.
func TestProbeRetryPauseDefault(t *testing.T) {
	a := &Admission{}
	start := time.Now()
	if err := a.retryPause(t.Context(), 20*time.Millisecond); err != nil || time.Since(start) < 20*time.Millisecond {
		t.Fatalf("pause returned %v after %v", err, time.Since(start))
	}
	done, cancel := context.WithCancel(t.Context())
	cancel()
	if err := a.retryPause(done, time.Hour); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled pause returned %v", err)
	}
}

// fakeWall installs a fake wall clock on a for the retry's deadline arithmetic
// and returns it with a function that advances it.
func fakeWall(a *Admission) (*time.Time, func(time.Duration)) {
	now := time.Now()
	a.wall = func() time.Time { return now }
	return &now, func(d time.Duration) { now = now.Add(d) }
}

// prepareLikeRetry runs one refresh on a Prepare-like 10 s ctx whose first
// probe fails SSH after firstTook of fake time; a retry probe returns second.
// It returns the probe count, whether every retry
// probe's deadline was no later than the parent's (and no later than one
// phaseProbeTimeout after its fake start) and the refresh error.
func prepareLikeRetry(t *testing.T, a *Admission, firstTook time.Duration, second probeResult) (int32, bool, error) {
	t.Helper()
	now, advance := fakeWall(a)
	ctx, cancel := context.WithDeadline(t.Context(), now.Add(phaseProbeTimeout))
	defer cancel()
	parent, _ := ctx.Deadline()
	var probes atomic.Int32
	bounded := true
	a.probe = func(probeCtx context.Context) (installedObservation, error) {
		if probes.Add(1) == 1 {
			advance(firstTook)
			return installedObservation{}, probeFailed(guestbridge.GuestProbeSSH)
		}
		deadline, ok := probeCtx.Deadline()
		if !ok || deadline.After(parent) || deadline.After(now.Add(phaseProbeTimeout)) {
			bounded = false
		}
		return second.observed, second.err
	}
	a.pause = func(context.Context, time.Duration) error { advance(probeRetryPause); return nil }
	err := a.Refresh(ctx)
	return probes.Load(), bounded, err
}

// R31-1's probe failed after about 2.3 s inside Prepare's shared 10 s bound:
// the retry runs in the remaining budget, its own deadline never past the
// parent's, and its good observation commits.
func TestPhaseProbeRetryFitsPrepareBudget(t *testing.T) {
	r := newSourceRigProtocol(t, guestbridge.ControlledProtocol())
	probes, bounded, err := prepareLikeRetry(t, r.admission, 2*time.Second, probeResult{observed: r.admission.installed})
	if err != nil || probes != 2 || !bounded || r.admission.fenced {
		t.Fatalf("2 s first failure: %v after %d probes, bounded %v, fenced %v", err, probes, bounded, r.admission.fenced)
	}
	// Boundary: exactly the pause plus the minimum remains, so it retries.
	probes, bounded, err = prepareLikeRetry(t, r.admission, phaseProbeTimeout-probeRetryPause-probeRetryMinimum, probeResult{observed: r.admission.installed})
	if err != nil || probes != 2 || !bounded {
		t.Fatalf("boundary first failure: %v after %d probes, bounded %v", err, probes, bounded)
	}
}

// A first failure after 6 s leaves under the pause plus the 5 s minimum: no
// retry, fenced with the first error.
func TestPhaseProbeRetrySkippedBelowMinimum(t *testing.T) {
	for _, took := range []time.Duration{6 * time.Second, phaseProbeTimeout - probeRetryPause - probeRetryMinimum + time.Millisecond} {
		a := &Admission{}
		probes, _, err := prepareLikeRetry(t, a, took, probeResult{err: fsapi.IO})
		if err == nil || probes != 1 || !a.fenced || strings.Contains(guestbridge.ErrorClass(err), "RETRY") {
			t.Fatalf("%v first failure: %v after %d probes, fenced %v", took, err, probes, a.fenced)
		}
	}
}

// A retry that runs out of its remaining budget reports TIMEOUT (execProbe's
// bounded context ended) and fences as TIMEOUT:RETRY.
func TestPhaseProbeRetryOutOfTimeFailsClosed(t *testing.T) {
	a := &Admission{}
	probes, bounded, err := prepareLikeRetry(t, a, 2*time.Second, probeResult{err: probeFailure(context.DeadlineExceeded, true, nil)})
	if probes != 2 || !bounded || !a.fenced || guestbridge.ErrorClass(err) != "GUEST_PROBE:TIMEOUT:RETRY" {
		t.Fatalf("retry out of time: %v (class %q) after %d probes, bounded %v, fenced %v", err, guestbridge.ErrorClass(err), probes, bounded, a.fenced)
	}
}

// Without a deadline the retry gets its own full phaseProbeTimeout.
func TestPhaseProbeRetryNoDeadlineGetsFullTimeout(t *testing.T) {
	a := &Admission{}
	now, _ := fakeWall(a)
	var probes atomic.Int32
	var retryDeadline time.Time
	a.probe = func(ctx context.Context) (installedObservation, error) {
		if probes.Add(1) == 2 {
			retryDeadline, _ = ctx.Deadline()
		}
		return installedObservation{}, probeFailed(guestbridge.GuestProbeSSH)
	}
	a.pause = func(context.Context, time.Duration) error { return nil }
	_ = a.Refresh(t.Context())
	if probes.Load() != 2 || !retryDeadline.Equal(now.Add(phaseProbeTimeout)) {
		t.Fatalf("no-deadline retry: %d probes, deadline %v, want %v", probes.Load(), retryDeadline, now.Add(phaseProbeTimeout))
	}
}

// TestAdmissionEvidenceCountsProbes: the OBSERVE evidence reports how many
// phase probes the admission ran, its own refresh included, and their
// total time (task c45); a retried refresh is one probe, and its time
// includes both attempts.
func TestAdmissionEvidenceCountsProbes(t *testing.T) {
	r := newSourceRigProtocol(t, guestbridge.ControlledProtocol())
	a := r.admission
	first := captureAdmission(t.Context(), a)
	good := a.installed
	scriptedProbe(t, a, probeResult{err: probeFailed(guestbridge.GuestProbeSSH)}, probeResult{observed: good})
	scripted := a.probe
	a.probe = func(ctx context.Context) (installedObservation, error) {
		time.Sleep(3 * time.Millisecond) // a known probe duration (review B2)
		return scripted(ctx)
	}
	require(t, a.Refresh(t.Context()))
	goodProbe(a)
	e := captureAdmission(t.Context(), a)
	raw, err := json.Marshal(e)
	require(t, err)
	// The retried refresh ran two 3 ms probe attempts, so the total grows by
	// at least 6 ms (the capture's own probe adds more).
	if first.Probes == 0 || e.Probes != first.Probes+2 || e.ProbeMicros-first.ProbeMicros < 6000 || !strings.Contains(string(raw), `"probes":`) || !strings.Contains(string(raw), `"probe_us":`) {
		t.Fatalf("probe counts: first %d (%d us), then %s", first.Probes, first.ProbeMicros, raw)
	}
}

// refreshQueued waits until a goroutine is parked in sync.Mutex.Lock called
// directly by refreshSince, whose only direct contended lock here is refreshMu.
// It reports false when none is parked within limit.
func refreshQueued(limit time.Duration) bool {
	stacks := make([]byte, 1<<20)
	for deadline := time.Now().Add(limit); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
		n := runtime.Stack(stacks, true)
		for _, stack := range strings.Split(string(stacks[:n]), "\n\n") {
			state, _, _ := strings.Cut(stack, "\n")
			if strings.Contains(state, "[sync.Mutex.Lock") && strings.Contains(stack, ".(*Admission).refreshSince(") {
				return true
			}
		}
	}
	return false
}

// TestRefreshRecordsRefreshLockWait: a refresh queued behind another
// holder of the admission's refresh lock records that wait, and its own
// probe, in the request's RequestTiming (task c45 review round 1). It waits
// until the refresh is queued, however late its goroutine starts (pb5).
func TestRefreshRecordsRefreshLockWait(t *testing.T) {
	r := newSourceRigProtocol(t, guestbridge.ControlledProtocol())
	a := r.admission
	goodProbe(a)
	ctx := guestbridge.WithRequestTiming(t.Context(), time.Now())
	a.refreshMu.Lock()
	done := make(chan error, 1)
	go func() { done <- a.Refresh(ctx) }()
	queued := refreshQueued(30 * time.Second)
	time.Sleep(5 * time.Millisecond) // the recorded wait began before this sleep
	a.refreshMu.Unlock()
	if !queued {
		t.Fatal("the refresh never queued for refreshMu")
	}
	require(t, <-done)
	if timing := guestbridge.RequestTimingOf(ctx); timing.RefreshWait < 5*time.Millisecond || timing.Probes != 1 {
		t.Fatalf("refresh wait %v, probes %d", timing.RefreshWait, timing.Probes)
	}
}
