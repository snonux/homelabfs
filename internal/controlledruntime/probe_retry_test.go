//go:build linux || freebsd

package controlledruntime

import (
	"context"
	"errors"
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
}

// No retry when the caller's deadline cannot fit a whole probe after the
// pause, when ctx ended during the first probe, or when the pause is cut short.
func TestPhaseProbeRetryRespectsContext(t *testing.T) {
	short, cancel := context.WithTimeout(t.Context(), phaseProbeTimeout)
	defer cancel()
	a := &Admission{}
	probes, pauses := scriptedProbe(t, a, probeResult{err: probeFailed(guestbridge.GuestProbeSSH)})
	if err := a.Refresh(short); err == nil || !a.fenced || probes.Load() != 1 || pauses.Load() != 0 {
		t.Fatalf("short deadline: %v, fenced %v after %d probes, %d pauses", err, a.fenced, probes.Load(), pauses.Load())
	}

	// Just enough: one pause plus one full probe timeout remains.
	roomy, cancelRoomy := context.WithTimeout(t.Context(), probeRetryPause+phaseProbeTimeout+time.Minute)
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
