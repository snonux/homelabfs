package guestbridge

import (
	"errors"
	"fmt"
)

// Closed reasons of a failed guest phase probe. They are the only values
// GuestProbeError's class can carry; anything else is recorded as OTHER.
const (
	// GuestProbeUnstable: the probe exited 1 after "unstable observation": the
	// boot ID, module inventory or admission_v1 changed between its double
	// reads (a boot ID or inventory change at once, admission_v1 only after
	// three attempts).
	GuestProbeUnstable = "UNSTABLE"
	// GuestProbeRefused: the probe exited 1 for any other refusal (for
	// example a kernel, module, manifest, bound or shape mismatch).
	GuestProbeRefused = "REFUSED"
	// GuestProbeSSH: ssh exited 255 (connection, authentication or a remote
	// exit by signal).
	GuestProbeSSH = "SSH"
	// GuestProbeTimeout: the probe's own bounded context expired.
	GuestProbeTimeout = "TIMEOUT"
	// GuestProbeExit: any other exit status or signal.
	GuestProbeExit = "EXIT"
	// GuestProbeStart: the pinned ssh executable could not be started.
	GuestProbeStart = "START"
)

var guestProbeReasons = map[string]bool{GuestProbeUnstable: true, GuestProbeRefused: true, GuestProbeSSH: true, GuestProbeTimeout: true, GuestProbeExit: true, GuestProbeStart: true}

// GuestProbeError is a failed guest phase probe (the controlled runtime's SSH
// observation). Its row class is GUEST_PROBE:<Reason>, or
// GUEST_PROBE:<Reason>:RETRY for the failure of the single retry; Status and
// Stderr reach only the error text, never a protected row.
type GuestProbeError struct {
	Reason string // one of the GuestProbe* reasons
	Status int    // the process exit status, or -1 when there is none
	Stderr string // a bounded, sanitized excerpt of the probe's stderr
	Err    error
	// Attempt is 2 when this is the failure of the controlled runtime's single
	// retry (task cy4); 0 or 1 is the first probe.
	Attempt int
}

// Class is the bounded, closed row class of this probe failure:
// GUEST_PROBE:<reason>, with the suffix :RETRY when it is the retry's failure.
func (e *GuestProbeError) Class() string {
	class := "GUEST_PROBE:OTHER"
	if guestProbeReasons[e.Reason] {
		class = "GUEST_PROBE:" + e.Reason
	}
	if e.Attempt > 1 {
		class += ":RETRY"
	}
	return class
}

func (e *GuestProbeError) Error() string {
	what := "failed"
	if e.Attempt > 1 {
		what = fmt.Sprintf("retry failed (attempt %d)", e.Attempt)
	}
	return fmt.Sprintf("installed guest observation %s (%s, exit status %d, stderr %q): %v", what, e.Class(), e.Status, e.Stderr, e.Err)
}

func (e *GuestProbeError) Unwrap() error { return e.Err }

// ErrorClass is the class a blocked cell or transport failure records for e
// (see blockedErrorClass).
func ErrorClass(e error) string { return blockedErrorClass(e) }

// guestProbeClass returns e's probe-failure class, if e wraps one.
func guestProbeClass(e error) (string, bool) {
	var probe *GuestProbeError
	if errors.As(e, &probe) {
		return probe.Class(), true
	}
	return "", false
}
