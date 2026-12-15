package controlledvalidation

import (
	"bytes"
	"encoding/json"
	"errors"
	"slices"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/fsservice"
	bolt "go.etcd.io/bbolt"
)

// R34-1 (task 225 round 1): a Reserve that a PENDING operation of the same
// scope holds back (checkPendingStage) answers REJECTED "WouldBlock", which
// the guest returns to user space as EAGAIN. OBSERVE now records each such
// hold, so a recurrence can be attributed without a log: the refused
// opcode and number, the holder's number and opcode, the latest
// refusal (LastMs, Unix ms) and how long the same holder has held new CALLs
// back (HeldMs).
func TestReserveHoldIsRecordedInObserve(t *testing.T) {
	h := newBridgeHarness(t)
	_, created := h.create()
	open := h.f.newBinding("OPEN", map[string]any{"object": created.Capabilities[0], "flags": map[string]any{"access": "READWRITE", "append": false, "create": false, "exclusive": false, "sync": "ORDINARY", "truncate": false}}, false)
	h.f.provider.config.Failpoint = func(name string) error {
		if name == "effect-before-outcome" {
			return errors.New("effect before outcome")
		}
		return nil
	}
	h.send("CALL", open.Call)
	h.f.provider.config.Failpoint = nil
	clock := time.UnixMilli(1_800_000_000_000)
	h.f.provider.now = func() time.Time { return clock }
	before := h.evidenceHolds()
	if before != nil {
		t.Fatalf("hold recorded before any refusal: %+v", before)
	}
	first := h.f.newBinding("GETATTR", map[string]any{"object": created.Capabilities[0]}, false)
	if reply := h.send("CALL", first.Call); !bytes.Contains(reply, []byte(`"WouldBlock"`)) {
		t.Fatalf("held Reserve answered %s, want REJECTED WouldBlock (unchanged)", reply)
	}
	clock = clock.Add(1500 * time.Millisecond)
	second := h.f.newBinding("GETATTR", map[string]any{"object": created.Capabilities[0]}, false)
	h.send("CALL", second.Call)
	holds := h.evidenceHolds()
	if holds == nil {
		t.Fatal("OBSERVE has no Holds after two held Reserves")
	}
	want := ReserveHoldEvidence{Count: 2, Op: "GETATTR", No: second.Call.Claim.Number,
		HNo: open.Call.Claim.Number, HOp: "OPEN",
		LastMs: 1_800_000_001_500, HeldMs: 1500}
	if *holds != want {
		t.Fatalf("ReserveHolds %+v, want %+v", *holds, want)
	}
}

// Negative: an ordinary admitted CALL records no hold.
func TestReserveWithoutHoldRecordsNothing(t *testing.T) {
	h := newBridgeHarness(t)
	h.create()
	if holds := h.evidenceHolds(); holds != nil {
		t.Fatalf("hold recorded without a refusal: %+v", holds)
	}
}

func (h *bridgeHarness) evidenceHolds() *ReserveHoldEvidence {
	h.f.t.Helper()
	evidence, err := h.f.provider.LedgerEvidence(h.f.t.Context())
	if err != nil {
		h.f.t.Fatal(err)
	}
	return evidence.Claims.Holds
}

// A new holder restarts HeldMs; the count keeps growing and saturates.
func TestReserveHoldHolderChangeAndSaturation(t *testing.T) {
	f := newFixture(t)
	clock := time.UnixMilli(1000)
	f.provider.now = func() time.Time { return clock }
	refused := f.newBinding("GETATTR", map[string]any{}, false)
	holder := func(n uint64, op string) entry {
		e := entry{Status: "PENDING"}
		e.Claim.Number, e.Binding.Call.Intent.Opcode = n, op
		return e
	}
	f.provider.noteReserveHold(refused, holder(7, "OPEN"))
	clock = clock.Add(2 * time.Second)
	f.provider.noteReserveHold(refused, holder(7, "OPEN"))
	if got := f.provider.reserveHoldEvidence(); got.Count != 2 || got.HeldMs != 2000 {
		t.Fatalf("same holder: %+v", got)
	}
	clock = clock.Add(time.Second)
	f.provider.noteReserveHold(refused, holder(9, "FORGET"))
	if got := f.provider.reserveHoldEvidence(); got.Count != 3 || got.HeldMs != 0 || got.HNo != 9 || got.HOp != "FORGET" {
		t.Fatalf("new holder: %+v", got)
	}
	f.provider.holds.last.Count = ^uint64(0)
	f.provider.noteReserveHold(refused, holder(9, "FORGET"))
	if got := f.provider.reserveHoldEvidence(); got.Count != ^uint64(0) || got.HeldMs != 0 {
		t.Fatalf("saturation: %+v", got)
	}
}

// heldWithDamagedCandidate stores a PENDING planned holder and an
// undecodable pending candidate keyed before or after it (key order is the
// candidate walk's order), and returns checkPendingStage's verdict.
func heldWithDamagedCandidate(t *testing.T, damagedFirst bool) error {
	t.Helper()
	f := newFixture(t)
	b := f.binding("DRAIN_WRITE", map[string]any{})
	key := claimKey(b.Call.Claim)
	holder := entry{Version: ledgerVersion, Claim: b.Call.Claim, Binding: b, Status: "PENDING",
		Plan: &fsservice.ControlledPlan{}, BridgeState: json.RawMessage(`{"snapshot":1}`)}
	damaged := append(slices.Clone(key), 0xff)
	if damagedFirst {
		damaged = []byte{0}
	}
	mustAllocation(t, f.provider.db.Update(func(tx *bolt.Tx) error {
		if err := f.provider.putClaim(tx, key, holder); err != nil {
			return err
		}
		f.provider.trackClaim(tx, string(damaged), true)
		return f.provider.bucket(tx, "claims").Put(damaged, []byte("{damaged"))
	}))
	var verdict error
	if err := f.provider.db.View(func(tx *bolt.Tx) error {
		verdict = f.provider.checkPendingStage(tx, b.Context, fsapi.UUID{})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return verdict
}

// e25: the first holder ends the walk, as the full scan's WouldBlock did,
// so a later candidate's decode error cannot replace WouldBlock.
func TestPendingHolderStopsAtTheFirstHolder(t *testing.T) {
	if err := heldWithDamagedCandidate(t, false); !errors.Is(err, fsapi.WouldBlock) {
		t.Fatalf("held scope with a later damaged candidate answered %v, want WouldBlock", err)
	}
}

// Negative: a damaged candidate before the holder still refuses with its
// decode error, never a silent pass.
func TestPendingHolderReportsAnEarlierDamagedCandidate(t *testing.T) {
	err := heldWithDamagedCandidate(t, true)
	var syntax *json.SyntaxError
	if !errors.As(err, &syntax) {
		t.Fatalf("damaged earlier candidate answered %v, want its decode error", err)
	}
}
