//go:build linux || freebsd

package controlledruntime

import (
	"context"
	"time"

	"git.buetow.org/homelabfs/internal/guestbridge"
)

const (
	// phaseProbeTimeout is the guest probe's own bound (execProbe).
	phaseProbeTimeout = 10 * time.Second
	// probeRetryPause is the pause before the single retry of a probe that did
	// not complete an observation (task cy4).
	probeRetryPause = 200 * time.Millisecond
	// probeRetryMinimum is the least of ctx's remaining deadline a retry
	// starts with; the retry probe is bounded by what remains (task cy4).
	probeRetryMinimum = 5 * time.Second
	// probeRetryAttempt is the retry's attempt number in its GuestProbeError.
	probeRetryAttempt = 2
)

// phaseProbe runs the guest phase probe for one refresh and returns the result
// commit must judge, with the start time of the probe that produced it. The
// caller holds refreshMu and no admission lock.
//
// Retry rule (task cy4, zq3-r31 R31-1): a first failure whose
// GuestProbeError reason says no observation was completed (SSH, TIMEOUT,
// START, UNSTABLE) runs the probe exactly once more, after probeRetryPause.
// Every other failure (REFUSED, EXIT, OTHER, any error that is not a
// GuestProbeError) and every completed observation go to commit at once,
// so an identity change, a high-water regression or a native change fences
// exactly as before; so does a retried observation, which commit checks the
// same way. No retry once ctx has ended, or when its deadline leaves less
// than the pause plus probeRetryMinimum (5 s). The retry probe is bounded by
// min(phaseProbeTimeout, ctx's remaining deadline); one that runs out of time
// fails TIMEOUT and fences as GUEST_PROBE:TIMEOUT:RETRY.
//
// Timing budget: the retry spends only what is left of the caller's own
// deadline, so a refresh never outlives it by more than exec's one-second
// WaitDelay. Under the bridge's Prepare (one shared 10 s context for all its
// guest probes) a refresh still takes at most 10 s + 1 s, well under the
// guest's 30 s transport silence rule (viewcontrol.BlockedACKBound), and a
// VIEW_ACK retries when its first failure left at least 5.2 s (R31-1's failed
// after about 2.3 s). Without a deadline the retry gets its own full
// phaseProbeTimeout: at most 2 x 11 s + 0.2 s = 22.2 s per refresh.
func (a *Admission) phaseProbe(ctx context.Context) (time.Time, installedObservation, error) {
	started := a.clock()
	observed, err := a.runPhaseProbe(ctx)
	if err == nil || !probeDidNotObserve(err) || !a.retryFits(ctx, probeRetryPause+probeRetryMinimum) {
		return started, observed, err
	}
	if a.retryPause(ctx, probeRetryPause) != nil || !a.retryFits(ctx, probeRetryMinimum) {
		return started, observed, err
	}
	retry, cancel := context.WithDeadline(ctx, a.wallNow().Add(phaseProbeTimeout))
	defer cancel()
	started = a.clock()
	observed, err = a.runPhaseProbe(retry)
	return started, observed, retryFailure(err)
}

// probeDidNotObserve reports whether err is a probe failure that completed no
// observation: ssh failed, the probe timed out or did not start, or its double
// reads stayed unstable.
func probeDidNotObserve(err error) bool {
	probe, ok := err.(*guestbridge.GuestProbeError)
	if !ok {
		return false
	}
	switch probe.Reason {
	case guestbridge.GuestProbeSSH, guestbridge.GuestProbeTimeout, guestbridge.GuestProbeStart, guestbridge.GuestProbeUnstable:
		return true
	}
	return false
}

// retryFits reports whether ctx is live and its deadline, if any, leaves at
// least need on the wall clock.
func (a *Admission) retryFits(ctx context.Context, need time.Duration) bool {
	if ctx.Err() != nil {
		return false
	}
	deadline, ok := ctx.Deadline()
	return !ok || deadline.Sub(a.wallNow()) >= need
}

// wallNow is the wall clock ctx deadlines are compared against.
func (a *Admission) wallNow() time.Time {
	if a.wall != nil {
		return a.wall()
	}
	return time.Now()
}

// retryFailure marks the retry's error as the retry's, keeping the closed
// class set: a GuestProbeError is copied with Attempt 2 (the probe's own value
// is not changed); any other error is wrapped in a GuestProbeError of reason
// OTHER, whose Unwrap keeps errors.Is working.
func retryFailure(err error) error {
	if err == nil {
		return nil
	}
	if probe, ok := err.(*guestbridge.GuestProbeError); ok {
		retried := *probe
		retried.Attempt = probeRetryAttempt
		return &retried
	}
	return &guestbridge.GuestProbeError{Status: -1, Attempt: probeRetryAttempt, Err: err}
}

// retryPause waits d before a probe retry, or returns ctx's error once ctx ends.
func (a *Admission) retryPause(ctx context.Context, d time.Duration) error {
	if a.pause != nil {
		return a.pause(ctx, d)
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
