package guestbridge

import (
	"testing"
	"time"
)

// cellTiming waits until cell id of tr has published its response and
// returns its timing.
func cellTiming(t *testing.T, tr *Transport, id uint64) *RequestTiming {
	t.Helper()
	deadline := time.Now().Add(answerBound)
	for {
		tr.mu.Lock()
		var timing *RequestTiming
		if c := tr.cells[id]; c != nil {
			timing = c.timing
		}
		tr.mu.Unlock()
		if timing != nil {
			if published, _ := timing.Late(); published > 0 {
				return timing
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("cell %d published no response", id)
		}
		time.Sleep(time.Millisecond)
	}
}

// TestMappedCellTimingThroughExecute sends a mapped (minor 4) HELLO through
// the real transport, worker and Service.Execute, whose verification
// Prepare takes a known 5 ms and answers WouldBlock once (review B3 and the
// e45 extras): the retried cell records two attempts, Started from the
// first attempt only, the guest cell number of its mapping (a first leg:
// poll index 0; a VIEW_WAIT repost leg needs the full repost protocol),
// and a Prepare duration of at least 5 ms from the accepting execution.
func TestMappedCellTimingThroughExecute(t *testing.T) {
	f, tr, _ := mappedFixture(t)
	producer := f.s.config.Verification.(*mappingProducerPrimitive)
	producer.delay = 5 * time.Millisecond
	producer.blockOnce.Store(true)
	hello := mappedHello(t, f, 1, 1)
	if err := mappingWrite(t, tr, f.native, hello, 0, 0, -1); err != nil {
		t.Fatal(err)
	}
	timing := cellTiming(t, tr, 1)
	first := time.Unix(0, producer.firstPrepare.Load())
	if timing.Prepare < producer.delay || timing.Attempts != 2 || producer.prepared.Load() != 2 {
		t.Fatalf("prepare %v, attempts %d, prepares %d", timing.Prepare, timing.Attempts, producer.prepared.Load())
	}
	if timing.Started.IsZero() || !timing.Started.Before(first) || !timing.Received.After(first.Add(producer.delay)) {
		t.Fatalf("started %v, first prepare %v, received %v", timing.Started, first, timing.Received)
	}
	if timing.GuestCell != 1 || timing.PollIndex != 0 || timing.Accepted.Before(timing.Arrived) {
		t.Fatalf("mapped cell timing %+v", timing)
	}
}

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
