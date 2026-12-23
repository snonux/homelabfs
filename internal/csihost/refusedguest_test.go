package csihost

import (
	"bytes"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/csihostapi"
)

// A refused stage and the end of its guest (tasks fc5 and xb5).

// TestGuestsEndKeepsRefusedStage: the end of the guest's VM process does not end a refused
// stage, in this lifetime or a later one: it would free a claim that names the stage again,
// and nobody has said that no other host has a stage.
func TestGuestsEndKeepsRefusedStage(t *testing.T) {
	h, _, s := refusedOnce(t)
	h.launches.reboot()
	for range 3 {
		if h.settleNow() == nil {
			t.Fatal("settled")
		}
		if _, err := h.Stage(t.Context(), h.request(boot2)); err == nil {
			t.Fatal("the next boot staged")
		}
		h.want("refused", csihostapi.ReasonUnverified, csihostapi.AnswerRefusing)
		if c := h.claim(); c.Stage != s || !h.marked() {
			t.Fatalf("claim %+v", c)
		}
		h.start()
	}
	if err := h.EndRefused(t.Context(), s, true); err != nil {
		t.Fatal(err)
	}
	h.mustSettle()
	h.mustStage(boot2)
}

// TestEndRefusedReopensTheExport: the operator's word is no proof that nothing of the old
// mount is on its way, so the end replaces the listener. While another process has the port
// the end is not complete and nothing is freed; the repeated call finishes it.
func TestEndRefusedReopensTheExport(t *testing.T) {
	var log bytes.Buffer
	h, l, service, root, stop := stolenPort(t, &log)
	defer stop()
	s := h.claim().Stage
	again := newClaims(t)
	newOtherWorker(t, again, h).stage()
	h.claims.ClaimStore = again
	h.look()
	h.claims.ClaimStore = h.memory
	for range 2 {
		wantErr(t, "port taken", h.EndRefused(t.Context(), s, true), ErrEndUncertain)
		if h.claim().Stage != s || !h.marked() {
			t.Fatal("freed before the export was closed")
		}
	}
	_ = (<-l.thief).Close()
	if err := h.EndRefused(t.Context(), s, true); err != nil {
		t.Fatal(err)
	}
	h.mustSettle()
	h.mustStage(boot2)
	call(t, l, root)
	select {
	case <-service.entered:
	case <-time.After(30 * time.Second):
		t.Error("the new stage is not served")
	}
}
