package guestbridge

import (
	"testing"
	"time"
)

// TestTransportRecordsRequestTiming sends one native CALL through the real
// transport and worker and checks the cell's diagnostic timing (task c45):
// arrival, acceptance, worker start and Execute's receipt in that order, one
// attempt, and the response's publication and complete read-out after them.
func TestTransportRecordsRequestTiming(t *testing.T) {
	f, tr := newLostReplyTransport(t)
	sendNative(t, tr, f.native, lostReplyCall(t, f, "ROOT", map[string]any{}), 0)
	_ = fetchNative(t, tr, f.native, 1)
	tr.mu.Lock()
	timing := tr.cells[1].timing
	tr.mu.Unlock()
	if timing == nil {
		t.Fatal("cell has no timing")
	}
	order := []time.Time{timing.Arrived, timing.Accepted, timing.Started, timing.Received}
	for i, at := range order {
		if at.IsZero() || (i > 0 && at.Before(order[i-1])) {
			t.Fatalf("time %d out of order: %+v", i, timing)
		}
	}
	published, readOut := timing.Late()
	if timing.Attempts != 1 || timing.GuestCell != 0 || published <= 0 || readOut < published {
		t.Fatalf("attempts %d cell %d published %v read %v", timing.Attempts, timing.GuestCell, published, readOut)
	}
	if received := timing.Received.Sub(timing.Arrived); published < received {
		t.Fatalf("published %v before receipt %v", published, received)
	}
}

// TestReceivedTimingResetsPerExecution checks that a retried execution
// keeps the cell's arrival and attempts but starts its own Prepare fields,
// and that a request without a transport gets a fresh timing.
func TestReceivedTimingResetsPerExecution(t *testing.T) {
	arrived := time.Now().Add(-time.Second)
	cell := newRequestTiming(arrived)
	cell.Attempts, cell.Probes, cell.Probe, cell.Prepare = 2, 1, ProbeProbed, time.Millisecond
	ctx := receivedTiming(withTiming(t.Context(), cell), time.Now())
	if got := RequestTimingOf(ctx); got != cell || got.Arrived != arrived || got.Attempts != 2 || got.Probes != 0 || got.Probe != "" || got.Prepare != 0 || got.Received.IsZero() {
		t.Fatalf("retried execution timing %+v", got)
	}
	direct := RequestTimingOf(receivedTiming(t.Context(), arrived))
	if direct == nil || direct.Arrived != arrived || direct.Received != arrived || !direct.Accepted.IsZero() {
		t.Fatalf("direct timing %+v", direct)
	}
	var none *RequestTiming
	none.MarkPublished()
	none.MarkReadOut()
}
