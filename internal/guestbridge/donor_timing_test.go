package guestbridge

import (
	"errors"
	"path/filepath"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/fsservice"
)

// mappedDonorAck returns a mapped (minor 4) VIEW_ACK at native cell native
// that reclaims the answered mapped VIEW_WAIT leg at native 1 (guest 5),
// the way the exporter sends almost every recall ACK (task q45, D45-2).
func mappedDonorAck(t *testing.T, x *viewDispatchFixture, native uint64, raw []byte, guestHash string) Command {
	t.Helper()
	p := MappedProtocol()
	payload := map[string]any{"domain": x.domain, "sequence": 1, "recall": uid(204).String(), "phase": "INSTALLED_DRAIN", "authority_hash": x.bridge.c.AuthorityHash, "closure_hash": digest([]byte("closure")), "inventory_hash": digest([]byte("inventory")), "session": x.bridge.c.Session, "manifest": nil, "target": x.target}
	return Command{Cell: native, Context: x.bridge.c, Protocol: &p, Op: "VIEW_ACK", Payload: mustJSON(t, payload), Reclaim: &Ack{Cell: 1, ResponseHash: digest(raw)}, Delegation: &Delegation{Version: DelegationVersion, GuestCell: 6, GuestOp: "VIEW_ACK", GuestReclaim: &Ack{Cell: 5, ResponseHash: guestHash}}}
}

// TestMappedDonorAckRecordsTransportTiming sends a mapped VIEW_ACK as a
// donor send (frame flag 2) through the real transport and worker (task
// q45, D45-2): before q45 nextCell built the donor cell without a timing,
// so Service.Execute made a fresh one with Accepted, Started, the guest
// cell, publication, read-out and the retry count all missing. The donor
// cell must carry Arrived <= Accepted <= Started <= Received, its guest
// cell, one WouldBlock retry (Attempts 2), publication and read-out. A
// refused donor send before it must leave no stale timing on the cell
// that is finally accepted.
func TestMappedDonorAckRecordsTransportTiming(t *testing.T) {
	x, tr, _ := mappedWaitFixture(t)
	first := waitLeg(t, x, 1, 0, nil)
	if err := mappingWrite(t, tr, x.bridge.native, first, 1, 0, -1); err != nil {
		t.Fatal(err)
	}
	raw := fetchNativeAt(t, tr, x.bridge.native, 1, x.bridge.native.Endpoint.RecallNode)
	guestHash, err := translatedResponseHash(raw, 5, "VIEW_WAIT", false)
	if err != nil {
		t.Fatal(err)
	}
	// Negative: a refused donor send (wrong guest hash) leaves the workspace
	// and must not leak its timing into the accepted donor below.
	bad := mappedDonorAck(t, x, 2, raw, digest([]byte("wrong")))
	if err = mappingWrite(t, tr, x.bridge.native, bad, 3, 0, -1); !errors.Is(err, fsapi.Permission) {
		t.Fatal("wrong guest donor accepted", err)
	}
	refusedBy := time.Now()
	x.views.reply = mustJSON(t, map[string]any{"status": "ACCEPTED"})
	producer := x.bridge.s.config.Verification.(*mappingProducerPrimitive)
	producer.blockOnce.Store(true)
	ack := mappedDonorAck(t, x, 2, raw, guestHash)
	if err = mappingWrite(t, tr, x.bridge.native, ack, 3, 0, -1); err != nil {
		t.Fatal(err)
	}
	_ = fetchNative(t, tr, x.bridge.native, 2)
	tr.mu.Lock()
	timing := tr.cells[2].timing
	tr.mu.Unlock()
	if timing == nil {
		t.Fatal("donor cell has no transport timing")
	}
	order := []time.Time{timing.Arrived, timing.Accepted, timing.Started, timing.Received}
	for i, at := range order {
		if at.IsZero() || (i > 0 && at.Before(order[i-1])) {
			t.Fatalf("donor time %d missing or out of order: %+v", i, timing)
		}
	}
	if timing.Arrived.Before(refusedBy) {
		t.Fatalf("donor timing arrived %v before the refused send ended %v: stale workspace timing", timing.Arrived, refusedBy)
	}
	if timing.GuestCell != 6 || timing.PollIndex != 0 || timing.Attempts != 2 {
		t.Fatalf("donor guest cell %d poll %d attempts %d", timing.GuestCell, timing.PollIndex, timing.Attempts)
	}
	published, readOut := waitReadOut(t, timing)
	if published <= 0 || readOut < published || published < timing.Received.Sub(timing.Arrived) {
		t.Fatalf("donor published %v read out %v received %v", published, readOut, timing.Received.Sub(timing.Arrived))
	}
	tr.mu.Lock()
	same := tr.cells[2] != nil && tr.cells[2].timing == timing && tr.cells[1] == nil && tr.workspace == nil
	tr.mu.Unlock()
	if !same {
		t.Fatal("donor cell timing replaced, target kept, or workspace left")
	}
}

// waitReadOut waits until timing records its read-out.
func waitReadOut(t *testing.T, timing *RequestTiming) (published, readOut time.Duration) {
	t.Helper()
	deadline := time.Now().Add(answerBound)
	for {
		published, readOut = timing.Late()
		if readOut > 0 || time.Now().After(deadline) {
			return published, readOut
		}
		time.Sleep(time.Millisecond)
	}
}

// TestRestoredDonorCellHasNoTiming checks that the timing a donor send now
// gets (task q45) is in memory only, like every other cell's: an unmapped
// donor HELLO records one attempt before Suspend, and the restored copy of
// the same cell carries no timing, so no stale or second timing can reach
// a later read-out. It reuses TestAbandonedCellRestore's restore primitives.
func TestRestoredDonorCellHasNoTiming(t *testing.T) {
	f := newBridge(t)
	f.hello(t)
	f.next = 0
	f.s.config.Native = &windowRestoreNative{localNative: localNative{expected: f.native}, hook: func() error { return nil }}
	f.s.config.Claims = windowRestoreClaims{f.claims}
	f.s.config.Validation = &fsservice.ValidationProfile{Disposable: true, Name: "q45 donor timing restore primitive"}
	config := f.s.config
	root := filepath.Join(t.TempDir(), "transport")
	tr, err := NewDurableTransport(f.s, durableBudget(t), root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(tr.Close)
	sendNative(t, tr, f.native, helloCommand(t, f), 0)
	response := fetchNative(t, tr, f.native, 1)
	donor := helloCommand(t, f)
	donor.Reclaim = &Ack{Cell: 1, ResponseHash: digest(response)}
	sendNative(t, tr, f.native, donor, 2)
	_ = fetchNative(t, tr, f.native, 2)
	tr.mu.Lock()
	timing := tr.cells[2].timing
	tr.mu.Unlock()
	if timing == nil || timing.Attempts != 1 || timing.Accepted.IsZero() {
		t.Fatalf("live donor timing %+v", timing)
	}
	funding, err := tr.Suspend()
	if err != nil {
		t.Fatal("suspend", err)
	}
	_, next, err := RestoreDurableEndpoint(t.Context(), config, root, funding)
	if err != nil {
		t.Fatal("restore", err)
	}
	t.Cleanup(next.Close)
	next.mu.Lock()
	restored := next.cells[2] != nil && next.cells[1] == nil && next.cells[2].timing == nil && next.workspace == nil
	next.mu.Unlock()
	if !restored {
		t.Fatal("restored donor cell missing, target kept, or timing restored")
	}
}
