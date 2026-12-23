package csihost

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/csihostapi"
	"git.buetow.org/homelabfs/internal/csirecord"
	"git.buetow.org/homelabfs/internal/nfsfront"
)

// What the claim says when a refused stage ends, and when IO begins (review 1 of fc5).

// stillStaged fails if the other worker's stage has ended.
func (o *otherWorker) stillStaged() {
	o.t.Helper()
	if cur, ok := o.records.Current(volA); !ok || cur.State != csirecord.Staged {
		o.t.Fatalf("the other worker's stage: %+v", cur)
	}
}

// TestOlderClaimNeedsBothStatements (B1): this host saw the other worker's claim, and then
// the claim store is a copy from before any stage. Such a free claim says nothing about the
// other worker, so the statement about this guest alone does not end the stage.
func TestOlderClaimNeedsBothStatements(t *testing.T) {
	for _, restart := range []bool{false, true} {
		for _, unstaged := range []bool{false, true} {
			h, other, s := refusedOnce(t)
			h.claims.ClaimStore = newClaims(t)
			if unstaged {
				cur, _ := h.current()
				wantErr(t, "Unstage", h.Unstage(t.Context(), ref(boot1, s), cur.Authority), csirecord.ErrClaimMismatch)
			}
			if restart {
				h.start()
			}
			_ = h.settleNow()
			before, _ := h.current()
			wantErr(t, "the short statement", h.EndRefused(t.Context(), s, false), csirecord.ErrClaimPredates)
			if cur, _ := h.current(); cur.State != before.State || !h.marked() {
				t.Fatalf("changed: %+v", cur)
			}
			_ = h.settleNow()
			h.want("not ended", csihostapi.ReasonUnverified, csihostapi.AnswerRefusing)
			if _, err := h.Stage(t.Context(), h.request(boot1)); err == nil {
				t.Fatal("staged beside the other worker")
			}
			other.stillStaged()

			if err := h.EndRefused(t.Context(), s, true); err != nil {
				t.Fatal(err)
			}
			h.mustSettle()
			if next := h.mustStage(boot1); next <= s {
				t.Fatal("generation", next)
			}
		}
	}
}

// TestUnstageFreesNoRestoredClaim (N2): the restored claim names the refused stage while the
// other worker still has its own. The guest's Unstage does not free that claim; only an
// operator who looked at the other hosts does.
func TestUnstageFreesNoRestoredClaim(t *testing.T) {
	for _, restart := range []bool{false, true} {
		h, other, s := refusedOnce(t)
		cur, _ := h.current()
		for range 2 {
			err := h.Unstage(t.Context(), ref(boot1, s), cur.Authority)
			wantErr(t, "Unstage", err, csirecord.ErrClaimNamed)
			if e := csihostapi.AsError(err); e.Code != csihostapi.CodeRefused || e.Reason != "claim-mismatch" {
				t.Fatalf("the node gets %+v", e)
			}
			if c := h.claim(); c.Stage != s || !h.marked() {
				t.Fatalf("claim %+v", c)
			}
		}
		other.stillStaged()
		if restart {
			h.start()
		}
		_ = h.settleNow()
		h.want("not ended", csihostapi.ReasonUnverified, csihostapi.AnswerRefusing)
		wantErr(t, "the short statement", h.EndRefused(t.Context(), s, false), csirecord.ErrClaimNamed)
		if err := h.EndRefused(t.Context(), s, true); err != nil {
			t.Fatal(err)
		}
		if c := h.claim(); c.Worker != "" || c.Highest != s {
			t.Fatalf("claim %+v", c)
		}
	}
}

// TestUnstageBesideTheHolder: while the claim is the other worker's, the guest's Unstage ends
// the refused stage and leaves the claim alone.
func TestUnstageBesideTheHolder(t *testing.T) {
	h, other, s := refusedOnce(t)
	h.claims.ClaimStore = other.claims
	cur, _ := h.current()
	if err := h.Unstage(t.Context(), ref(boot1, s), cur.Authority); err != nil {
		t.Fatal(err)
	}
	h.mustSettle()
	_, err := h.Stage(t.Context(), h.request(boot1))
	wantErr(t, "Stage", err, csirecord.ErrClaimHeld)
	other.stillStaged()
}

// TestEndRefusedOvertaken (N3): the claim names the stage only after the end has begun. The
// caller is told that the end is not complete, not that nothing happened.
func TestEndRefusedOvertaken(t *testing.T) {
	h, other, s := refusedOnce(t)
	h.claims.ClaimStore = other.claims
	h.drop = func(context.Context) error { h.claims.ClaimStore = h.memory; return nil }
	err := h.EndRefused(t.Context(), s, false)
	wantErr(t, "overtaken", err, csirecord.ErrClaimNamed)
	wantErr(t, "overtaken", err, ErrEndUncertain)
	if c := h.claim(); c.Stage != s || !h.marked() {
		t.Fatalf("claim %+v", c)
	}
	if err := h.EndRefused(t.Context(), s, true); err != nil {
		t.Fatal(err)
	}
}

// TestNoIOWhileRevoking (N1): a call of the guest is in the service, so the revocation waits.
// Another call gets no IO in that time, because the mark is written only afterwards.
func TestNoIOWhileRevoking(t *testing.T) {
	h, _, release := heldCall(t)
	h.lose()
	done := make(chan struct{})
	go func() { defer close(done); _, _ = h.Claim(t.Context(), volA) }()
	for _, serving := h.auth.Serving(); serving; _, serving = h.auth.Serving() {
		time.Sleep(time.Millisecond)
	}
	// The gate first: the mark must have been there before it.
	for range 20 {
		if h.gate.ClaimState() == nfsfront.ClaimRefused && !h.marked() {
			t.Error("IO without the mark while the authority is being revoked")
			break
		}
		time.Sleep(time.Millisecond)
	}
	release()
	<-done
	h.want("revoked", csihostapi.ReasonUnverified, csihostapi.AnswerRefusing)
	if !h.marked() {
		t.Error("IO without the mark")
	}
}

// TestUnwrittenMark: the record store fails while a look finds the claim lost. Status and the
// log say so at once. Beside a refuse-all server the log does not promise JUKEBOX (N4).
func TestUnwrittenMark(t *testing.T) {
	for _, refuseAll := range []bool{false, true} {
		var log bytes.Buffer
		h := newHost(t)
		h.log = slog.New(slog.NewTextHandler(&log, nil))
		h.start()
		h.mustSettle()
		h.mustStage(boot1)
		answer := csihostapi.AnswerWaiting
		if refuseAll {
			h.startRefusing()
			h.mustSettle()
			answer = csihostapi.AnswerRefusing
		}
		h.lose()
		h.kill.left = 1
		_, _ = h.Claim(t.Context(), volA)
		h.want("not written", csihostapi.ReasonNotReady, answer)
		if text := log.String(); !strings.Contains(text, "cannot be recorded") || strings.Contains(text, "JUKEBOX, not IO") == refuseAll {
			t.Errorf("refuse-all %v: %s", refuseAll, text)
		}
	}
}
