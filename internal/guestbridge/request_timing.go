package guestbridge

import (
	"context"
	"sync/atomic"
	"time"
)

// RequestTiming is diagnostic timing of one native cell and the bridge
// request that runs it (task c45, from docs/lab/T5-lab-timing.md and task
// e45's docs/lab/Recall-phase-trace.md). It is never part of a reply, a
// receipt or a protected ledger, and no decision reads it; the view
// controller copies it into its in-memory recall history.
//
// The times, in the order a transport cell passes them:
//   - Arrived: the transport stored the cell's first chunk (Transport.Write,
//     allocateCell). For a request that did not come through a transport
//     (a direct Service.Execute) it is Received.
//   - Accepted: the transport accepted the complete cell and queued its job
//     (acceptCell); zero without a transport.
//   - Started: the lane worker first began the job (beginJob, before its
//     "executing" commit); zero without a transport. Attempts counts every
//     begun execution, so Attempts-1 are the transient retries (WouldBlock
//     and the other classes the retry ring re-runs).
//   - Received: Service.Execute was entered, by the execution that is
//     running now (the accepting one, for an accepted VIEW_ACK). This is
//     "the bridge receive time before Prepare".
//   - Prepare, Probe, ProbeStarted, ProbeTook, Probes, RefreshWait: that
//     execution's verification Prepare. Probe is the VIEW_ACK decision on
//     its own admission; Probes counts every guest phase probe the Prepare
//     ran (0, 1 or 2 when it queued behind another probe), RefreshWait the
//     time it waited for the admission's refresh lock.
//   - published and readOut (atomic, set later by other goroutines): when
//     the transport published the response and when the reader covered its
//     last unread byte, as nanoseconds after Arrived (0 until then).
//
// GuestCell is the guest cell number of a mapped (minor 4) cell and
// PollIndex its VIEW_WAIT repost index; both 0 otherwise.
//
// Ownership: the transport sets Arrived, Accepted, GuestCell and PollIndex
// under its mutex before the job is queued; the lane worker (one goroutine
// per job at a time) sets Started, Attempts and, through Execute, the rest
// except published and readOut, which are atomic.
type RequestTiming struct {
	Arrived, Accepted, Started time.Time
	Attempts                   int
	GuestCell, PollIndex       uint64
	Received                   time.Time
	Prepare                    time.Duration
	Probe                      string // ProbeProbed or ProbeReused; "" when Prepare decided neither
	ProbeStarted               time.Time
	ProbeTook                  time.Duration
	Probes                     int
	RefreshWait                time.Duration
	published, readOut         atomic.Int64
}

// Probe decisions of a VIEW_ACK's Prepare (RequestTiming.Probe).
const (
	ProbeProbed = "PROBE"
	ProbeReused = "REUSE"
)

type requestTimingKey struct{}

// newRequestTiming is the timing of a cell whose first chunk arrived now.
func newRequestTiming(arrived time.Time) *RequestTiming {
	return &RequestTiming{Arrived: arrived}
}

// withTiming attaches t to ctx.
func withTiming(ctx context.Context, t *RequestTiming) context.Context {
	return context.WithValue(ctx, requestTimingKey{}, t)
}

// WithRequestTiming attaches a new RequestTiming whose cell arrived and
// whose execution was received at received. Tests call it to stand in for
// the bridge; Service.Execute calls it for a request without a transport.
func WithRequestTiming(ctx context.Context, received time.Time) context.Context {
	return withTiming(ctx, &RequestTiming{Arrived: received, Received: received})
}

// RequestTimingOf returns the request's timing, or nil outside
// Service.Execute (direct controller calls, tests).
func RequestTimingOf(ctx context.Context) *RequestTiming {
	t, _ := ctx.Value(requestTimingKey{}).(*RequestTiming)
	return t
}

// receivedTiming starts one execution of the request in ctx: it reuses the
// transport's timing (resetting the per-execution fields) or attaches a new
// one.
func receivedTiming(ctx context.Context, now time.Time) context.Context {
	t := RequestTimingOf(ctx)
	if t == nil {
		return WithRequestTiming(ctx, now)
	}
	t.Received, t.Prepare, t.Probe, t.ProbeStarted, t.ProbeTook, t.Probes, t.RefreshWait = now, 0, "", time.Time{}, 0, 0, 0
	return ctx
}

// MarkPublished records that the response was published now; t may be nil.
// The transport calls it (publishResponse), tests to stand in for it.
func (t *RequestTiming) MarkPublished() {
	if t != nil {
		t.published.CompareAndSwap(0, int64(max(time.Since(t.Arrived), 1)))
	}
}

// MarkReadOut records that the response's last byte was read now; t may be
// nil. The transport calls it (coverLocked), tests to stand in for it.
func (t *RequestTiming) MarkReadOut() {
	if t != nil {
		t.readOut.CompareAndSwap(0, int64(max(time.Since(t.Arrived), 1)))
	}
}

// Late returns when the response was published and read out, after
// Arrived, or 0 for a step that has not happened (yet). Any goroutine may
// call it.
func (t *RequestTiming) Late() (published, readOut time.Duration) {
	return time.Duration(t.published.Load()), time.Duration(t.readOut.Load())
}
