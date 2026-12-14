package guestbridge

import (
	"encoding/json"
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// R34-1 (zq3-r34): a CALL whose Claims.Reserve meets another PENDING
// operation of the same scope (controlledvalidation checkPendingStage)
// gets WouldBlock. That hold is transient, so it must stay a retryable
// Execute error (the transport retry ring), never a definite REJECTED
// "WouldBlock" that the guest returns to user space as EAGAIN.
func TestReserveWouldBlockIsRetriedNotRejected(t *testing.T) {
	f := newBridge(t)
	f.hello(t)
	cred := f.cred()
	intent, _ := marshal(Intent{Opcode: "ROOT", Args: mustJSON(t, map[string]any{})})
	call := Call{Claim: Claim{Realm: uid(60).String(), Subject: "616263", Anchor: uid(61).String(), Nonce: uid(62).String(), Number: f.next + 1, OriginalHash: digest(intent)}, Credentials: cred, Intent: Intent{Opcode: "ROOT", Args: mustJSON(t, map[string]any{})}}
	cmd := f.command(t, "CALL", call)

	f.claims.reserveErr = fsapi.WouldBlock
	raw, err := f.s.Execute(t.Context(), f.native, cmd)
	if !errors.Is(err, fsapi.WouldBlock) || !retryableExecuteError(err) {
		t.Fatalf("Reserve WouldBlock: got payload %s err %v, want a retryable WouldBlock error", raw, err)
	}
	if raw != nil {
		t.Fatalf("Reserve WouldBlock answered %s; a held reservation must not answer", raw)
	}

	// The hold clears: the identical cell, retried, is admitted.
	f.claims.reserveErr = nil
	raw, err = f.s.Execute(t.Context(), f.native, cmd)
	if err != nil {
		t.Fatal(err)
	}
	var envelope map[string]any
	if err = json.Unmarshal(raw, &envelope); err != nil {
		t.Fatal(err)
	}
	if got := envelope["payload"].(map[string]any)["status"]; got != "ADMITTED" {
		t.Fatalf("retried CALL status %v, want ADMITTED", got)
	}
}

// Negative: a definite Reserve refusal keeps its REJECTED answer.
func TestReserveDefiniteRefusalStillRejected(t *testing.T) {
	for _, refusal := range []fsapi.Errno{fsapi.Stale, fsapi.Permission, fsapi.NoSpace} {
		f := newBridge(t)
		f.hello(t)
		f.claims.reserveErr = refusal
		_, payload := f.call(t, f.cred(), "ROOT", map[string]any{})
		if payload["status"] != "REJECTED" || payload["code"] != code(refusal) {
			t.Fatalf("Reserve %v: got %v, want REJECTED %s", refusal, payload, code(refusal))
		}
	}
}
