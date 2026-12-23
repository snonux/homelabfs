package csihost

import (
	"context"
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/csihostapi"
	"git.buetow.org/homelabfs/internal/csirecord"
)

// TestEndRefused: an operator ends a refused stage in this lifetime or a later one, also
// under a pod. Only then may the volume be staged again here, by the ordinary rules.
func TestEndRefused(t *testing.T) {
	for _, restart := range []bool{false, true} {
		h, _, s := refusedOnce(t)
		if restart {
			h.start()
			_ = h.settleNow()
		}
		// The claim names the stage again: that alone frees nothing.
		wantErr(t, "claim back", h.EndRefused(t.Context(), s, false), csirecord.ErrClaimNamed)
		wantErr(t, "a later stage", h.EndRefused(t.Context(), s+1, true), csirecord.ErrUnknownGeneration)
		if c := h.claim(); c.Stage != s || !h.marked() {
			t.Fatalf("claim %+v", c)
		}
		h.want("refused", csihostapi.ReasonUnverified, csihostapi.AnswerRefusing)
		if err := h.EndRefused(t.Context(), s, true); err != nil {
			t.Fatal(err)
		}
		if err := h.EndRefused(t.Context(), s, true); err != nil {
			t.Fatal("repeated:", err)
		}
		if c := h.claim(); c.Worker != "" || c.Highest != s {
			t.Fatalf("claim %+v", c)
		}
		h.mustSettle()
		h.want("ended", "", csihostapi.AnswerRefusing)
		if next := h.mustStage(boot1); next <= s {
			t.Fatal("generation", next)
		}
		h.want("a new stage", "", csihostapi.AnswerServing)
		wantErr(t, "a stage that serves", h.EndRefused(t.Context(), s+1, true), csirecord.ErrNotRefused)
		h.want("still", "", csihostapi.AnswerServing)
	}
}

// TestEndRefusedBesideTheHolder: the other worker keeps its claim, and this one cannot
// stage until that is released.
func TestEndRefusedBesideTheHolder(t *testing.T) {
	h := newHost(t)
	h.mustSettle()
	s := h.mustStage(boot1)
	if _, err := h.Publish(t.Context(), h.publish(boot1, s)); err != nil {
		t.Fatal(err)
	}
	again := newClaims(t)
	other := newOtherWorker(t, again, h)
	theirs := other.stage()
	h.claims.ClaimStore = again
	h.look()
	h.start()
	if err := h.EndRefused(t.Context(), s, false); err != nil {
		t.Fatal(err)
	}
	h.mustSettle()
	r, err := csirecord.ReadClaim(t.Context(), again, volA)
	if err != nil || r.Claim.Worker != "r1" || r.Claim.Stage != theirs {
		t.Fatalf("claim %+v %v", r.Claim, err)
	}
	_, err = h.Stage(t.Context(), h.request(boot1))
	wantErr(t, "Stage", err, csirecord.ErrClaimHeld)
	h.want("held", "", csihostapi.AnswerRefusing)
	other.unstage(theirs)
	h.mustStage(boot1)
}

// TestEndRefusedInterrupted: an end that stops half way serves nothing, keeps the mark over
// a restart, is reported as uncertain and is finished by the same call.
func TestEndRefusedInterrupted(t *testing.T) {
	h, _, s := refusedOnce(t)
	h.memory.SetAvailable(false)
	err := h.EndRefused(t.Context(), s, true)
	if !errors.Is(err, coord.ErrUnavailable) || errors.Is(err, ErrEndUncertain) {
		t.Fatal("claim store down before it began:", err)
	}
	h.memory.SetAvailable(true)
	h.drop = func(context.Context) error { return errors.New("not yet") }
	wantErr(t, "not closed", h.EndRefused(t.Context(), s, true), ErrEndUncertain)
	h.drop = func(context.Context) error { h.memory.LoseNextReply(); return nil }
	wantErr(t, "claim reply lost", h.EndRefused(t.Context(), s, true), ErrEndUncertain)
	for range 2 {
		if !h.marked() {
			t.Fatal("the mark went before the record")
		}
		_ = h.settleNow()
		h.want("ending", csihostapi.ReasonUnverified, csihostapi.AnswerRefusing)
		h.start()
	}
	if err := h.EndRefused(t.Context(), s, false); err != nil {
		t.Fatal(err)
	}
	h.mustSettle()
	h.mustStage(boot1)
}

// TestStatusHidesTheMark: a node service that does not know the field would refuse the
// report, and then could not unmount.
func TestStatusHidesTheMark(t *testing.T) {
	h, _, s := refusedOnce(t)
	if st := h.status(); st.Stage == nil || st.Stage.Generation != s || st.Stage.Refused {
		t.Fatalf("%+v", st.Stage)
	}
}
