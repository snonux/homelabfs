//go:build linux || freebsd

package controlledruntime

import (
	"bytes"
	"errors"
	"fmt"
	"os/exec"
	"strings"

	"git.buetow.org/homelabfs/internal/guestbridge"
)

const (
	// probeStderrLimit bounds the stderr excerpt a probe failure carries.
	probeStderrLimit = 256
	// probeStderrTailBytes bounds how much of the probe's stderr is kept: its
	// tail, where a Python traceback ends with the raised error.
	probeStderrTailBytes = 4096
)

// probeStderrTail keeps only the last probeStderrTailBytes written to it, so
// a chatty or hostile remote cannot grow the controller's memory.
type probeStderrTail struct{ bytes.Buffer }

func (b *probeStderrTail) Write(p []byte) (int, error) {
	n := len(p)
	if len(p) >= probeStderrTailBytes {
		b.Reset()
		p = p[len(p)-probeStderrTailBytes:]
	} else if over := b.Len() + len(p) - probeStderrTailBytes; over > 0 {
		b.Next(over)
	}
	_, _ = b.Buffer.Write(p)
	return n, nil
}

// probeFailure turns a failed probe run into a guestbridge.GuestProbeError: the
// exit status (-1 when there is none), the sanitized last stderr line and a
// closed reason that the refused cell's class records (zq3-r31 R31-1: the
// stderr was discarded and the class said only UNCLASSIFIED:*fmt.wrapError).
// ended reports that the probe's bounded context ended (deadline or
// cancellation) before the run finished.
func probeFailure(cause error, ended bool, stderr []byte) error {
	failure := &guestbridge.GuestProbeError{Status: -1, Stderr: probeStderrExcerpt(stderr), Err: cause}
	var exit *exec.ExitError
	exited := errors.As(cause, &exit)
	if exited {
		failure.Status = exit.ExitCode()
	}
	switch {
	case ended:
		failure.Reason = guestbridge.GuestProbeTimeout
	case !exited && !errors.Is(cause, exec.ErrWaitDelay):
		failure.Reason = guestbridge.GuestProbeStart
	case failure.Status == 255:
		failure.Reason = guestbridge.GuestProbeSSH
	case failure.Status == 1 && strings.HasSuffix(failure.Stderr, "unstable observation"):
		failure.Reason = guestbridge.GuestProbeUnstable
	case failure.Status == 1:
		failure.Reason = guestbridge.GuestProbeRefused
	default:
		failure.Reason = guestbridge.GuestProbeExit
	}
	return failure
}

// probeStderrExcerpt returns the last non-blank stderr line, at most
// probeStderrLimit bytes. Bytes outside printable ASCII, the double quote and
// the backslash are written as \xNN; an escape is never split by the bound.
func probeStderrExcerpt(stderr []byte) string {
	var line []byte
	for _, candidate := range bytes.Split(stderr, []byte("\n")) {
		if candidate = bytes.TrimRight(candidate, " \t\r"); len(candidate) != 0 {
			line = candidate
		}
	}
	var out strings.Builder
	for _, c := range line {
		token := string(rune(c))
		if c < 0x20 || c > 0x7e || c == '"' || c == '\\' {
			token = fmt.Sprintf(`\x%02x`, c)
		}
		if out.Len()+len(token) > probeStderrLimit {
			break
		}
		out.WriteString(token)
	}
	return out.String()
}
