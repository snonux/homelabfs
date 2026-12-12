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
// same way. No retry when ctx has ended or its deadline cannot fit the pause
// plus one whole phaseProbeTimeout, so the retry never starts a probe that
// ctx would cut short (a probe cut by its caller reports TIMEOUT, and that
// commit would fence a healthy guest).
//
// Timing budget: a probe takes at most phaseProbeTimeout plus exec's
// one-second WaitDelay, so one refresh takes at most 2 x 11 s + 0.2 s =
// 22.2 s, under the guest's 30 s transport silence rule
// (viewcontrol.BlockedACKBound). The bridge's Prepare bounds all its guest
// probes by one shared 10 s context, which never leaves room for a retry, so
// a bridge cell keeps its single-probe budget; the retry applies to callers
// with a longer or no deadline.
func (a *Admission) phaseProbe(ctx context.Context) (time.Time, installedObservation, error) {
	started := a.clock()
	observed, err := a.runPhaseProbe(ctx)
	if err == nil || !probeDidNotObserve(err) || !retryFits(ctx, probeRetryPause+phaseProbeTimeout) {
		return started, observed, err
	}
	if a.retryPause(ctx, probeRetryPause) != nil || !retryFits(ctx, phaseProbeTimeout) {
		return started, observed, err
	}
	started = a.clock()
	observed, err = a.runPhaseProbe(ctx)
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
// least need.
func retryFits(ctx context.Context, need time.Duration) bool {
	if ctx.Err() != nil {
		return false
	}
	deadline, ok := ctx.Deadline()
	return !ok || time.Until(deadline) >= need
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
