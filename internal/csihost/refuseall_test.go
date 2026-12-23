package csihost

import (
	"context"
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/csihostapi"
	"git.buetow.org/homelabfs/internal/csirecord"
)

// startRefusing begins a lifetime beside a refuse-all server (task 7c5).
func (h *host) startRefusing() {
	h.t.Helper()
	c := h.config(h.open())
	c.RefuseAll = true
	b, err := New(c)
	if err != nil {
		h.t.Fatal(err)
	}
	h.Backend = b
}

// neverGranted fails if the front end's authority was ever granted.
func (h *host) neverGranted(what string) {
	h.t.Helper()
	if epoch, serving := h.auth.Serving(); epoch != 0 || serving {
		h.t.Fatalf("%s: granted epoch %d, serving %v", what, epoch, serving)
	}
}

// TestRefuseAllOnlyEnds: beside a refuse-all server a stage is reported and ended, and
// nothing is granted, staged or published, whatever is asked.
func TestRefuseAllOnlyEnds(t *testing.T) {
	h := newHost(t)
	h.mustSettle()
	s := h.mustStage(boot1)
	g, err := h.Publish(t.Context(), h.publish(boot1, s))
	if err != nil {
		t.Fatal(err)
	}
	h.startRefusing()
	if st := h.want("not settled", csihostapi.ReasonNotReady, csihostapi.AnswerRefusing); st.Authority.Check() == nil || st.Stage == nil {
		t.Fatalf("%+v", st)
	}
	h.mustSettle()
	st := h.want("settled", csihostapi.ReasonNotReady, csihostapi.AnswerRefusing)
	if st.Authority.Check() != nil || st.Stage == nil || st.Stage.Generation != s || st.Stage.State != csirecord.Staged {
		t.Fatalf("%+v", st)
	}
	_, err = h.Stage(t.Context(), h.request(boot1))
	wantReason(t, "Stage", err, string(csihostapi.ReasonNotReady))
	_, err = h.Publish(t.Context(), h.publish(boot1, s))
	wantReason(t, "Publish", err, string(csihostapi.ReasonNotReady))
	wantErr(t, "Unstage of another boot", h.unstage(boot2, s), csirecord.ErrOtherBoot)
	wantErr(t, "Unstage under a pod", h.unstage(boot1, s), csirecord.ErrPublished)
	if err := h.Unpublish(t.Context(), h.publish(boot1, s), g); err != nil {
		t.Fatal(err)
	}
	h.neverGranted("with a stage")
	if err := h.unstage(boot1, s); err != nil {
		t.Fatal(err)
	}
	if c := h.claim(); c.Worker != "" || c.Highest != s {
		t.Fatalf("claim %+v", c)
	}
	h.mustSettle()
	if st := h.want("ended", csihostapi.ReasonNotReady, csihostapi.AnswerRefusing); st.Stage != nil {
		t.Fatalf("%+v", st)
	}
	_, err = h.Stage(t.Context(), h.request(boot1))
	wantReason(t, "Stage of a free volume", err, string(csihostapi.ReasonNotReady))
	h.neverGranted("ended")
}

// TestRefuseAllClaims: without the claim store, or with a claim of another worker, the
// node may unmount, because the export refuses, but is given no authority to unstage.
func TestRefuseAllClaims(t *testing.T) {
	h := newHost(t)
	h.mustSettle()
	s := h.mustStage(boot1)
	h.startRefusing()
	h.memory.SetAvailable(false)
	wantErr(t, "settle", h.settleNow(), coord.ErrUnavailable)
	if st := h.want("no claim store", csihostapi.ReasonNotReady, csihostapi.AnswerRefusing); st.Authority.Check() == nil {
		t.Fatalf("%+v", st)
	}
	h.memory.SetAvailable(true)
	h.mustSettle()
	if err := h.unstage(boot1, s); err != nil {
		t.Fatal(err)
	}

	h = newHost(t)
	h.mustSettle()
	h.mustStage(boot1)
	h.startRefusing()
	again := newClaims(t)
	newOtherWorker(t, again, h).stage()
	h.claims.ClaimStore = again
	wantErr(t, "settle", h.settleNow(), csirecord.ErrClaimHeld)
	if st := h.want("held elsewhere", csihostapi.ReasonNotReady, csihostapi.AnswerRefusing); st.Authority.Check() == nil {
		t.Fatalf("%+v", st)
	}
	h.neverGranted("held elsewhere")
	if !h.marked() {
		t.Fatal("this host API saw the other holder and left no mark for the next daemon")
	}
}

// TestRefuseAllNotListening: while the refuse-all server does not answer, the node must
// not unmount, and an Unstage releases no claim: something else may have the port.
func TestRefuseAllNotListening(t *testing.T) {
	h := newHost(t)
	h.mustSettle()
	s := h.mustStage(boot1)
	h.startRefusing()
	h.health = Recovering
	h.drop = func(context.Context) error { return errors.New("not listening") }
	h.mustSettle()
	h.want("not listening", csihostapi.ReasonNotReady, csihostapi.AnswerWaiting)
	wantReason(t, "Unstage", h.unstage(boot1, s), "export-not-closed")
	if c := h.claim(); c.Stage != s {
		t.Fatalf("claim %+v", c)
	}
	h.health, h.drop = Serving, nil
	if err := h.unstage(boot1, s); err != nil {
		t.Fatal(err)
	}
	h.neverGranted("listening again")
}
