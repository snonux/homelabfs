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
// Timing budget: a probe takes at most phaseProbeTimeout plus exec's
// one-second WaitDelay (11 s), and the retry spends only what is left of
// its caller's deadline, so a refresh never outlives that deadline by more
// than the WaitDelay. Without a deadline (or with one of 16.2 s or more:
// bootstrap, Restart.refresh, lifecycle OBSERVE 30 s, restart 90 s) a
// refresh takes at most 11 s + 0.2 s + 11 s = 22.2 s.
//
// A bridge Prepare bounds all its guest probes by one shared 10 s context.
// With refreshMu free its refresh takes at most 10 s + 1 s, and its VIEW_ACK
// retries when the first failure left at least 5.2 s (R31-1's failed after
// about 2.3 s). Waiting for refreshMu is not cancellable, so a Prepare queued
// behind a long-deadline refresh can wait up to about 22.2 s (before cy4 at
// most 11 s) and then returns its ctx's error without probing. That stays
// under the guest's 30 s transport silence rule (viewcontrol.BlockedACKBound)
// with about 7.8 s to spare because every long-deadline refresh is bounded
// by 22.2 s whatever its deadline, the lifecycle runs OBSERVE and restart
// under its own mutex (one such refresh at a time), and a Go mutex hands
// itself to a waiter queued for over 1 ms, so the queued Prepare is next.
//
// retried is the first failure's class when the result is the retry's, and
// empty otherwise; refreshSince records it once the retry commits.
func (a *Admission) phaseProbe(ctx context.Context) (started time.Time, observed installedObservation, retried string, err error) {
	started = a.clock()
	observed, err = a.runPhaseProbe(ctx)
	if err == nil || !probeDidNotObserve(err) || !a.retryFits(ctx, probeRetryPause+probeRetryMinimum) {
		return started, observed, "", err
	}
	if a.retryPause(ctx, probeRetryPause) != nil || !a.retryFits(ctx, probeRetryMinimum) {
		return started, observed, "", err
	}
	retried = guestbridge.ErrorClass(err)
	retry, cancel := context.WithDeadline(ctx, a.wallNow().Add(phaseProbeTimeout))
	defer cancel()
	started = a.clock()
	observed, err = a.runPhaseProbe(retry)
	return started, observed, retried, retryFailure(err)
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
