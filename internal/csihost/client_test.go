package csihost

import (
	"context"
	"errors"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/csihostapi"
	"git.buetow.org/homelabfs/internal/csirecord"
)

// The VM that guest_vm names must be the NFS client (task cc5).

var errOtherVM = errors.New("another VM has the address")

// TestStageNeedsTheClient: without the proof nothing is recorded, claimed or served, and
// the boot is tied to no process. The repeated request works once there is a proof.
func TestStageNeedsTheClient(t *testing.T) {
	h := newHost(t)
	h.mustSettle()
	before := h.claim()
	h.launches.notClient = errOtherVM
	_, err := h.Stage(t.Context(), h.request(boot1))
	wantReason(t, "no proof", err, "guest-not-client")
	wantErr(t, "no proof", err, errOtherVM)
	if cur, ok := h.current(); ok || len(h.c.Boots.known) != 0 {
		t.Fatalf("stage %+v, boots %v", cur, h.c.Boots.known)
	}
	if c := h.claim(); c.Highest != before.Highest || c.Worker != "" {
		t.Fatalf("claim %+v", c)
	}
	h.want("no proof", "", csihostapi.AnswerRefusing)

	h.launches.notClient = nil
	h.mustStage(boot1)
	h.mustStage(boot1)
	// Each Stage asked, for the process that the boot is tied to.
	if !slices.Equal(h.launches.asked, []string{"vm1", "vm1", "vm1"}) || h.c.Boots.known[boot1] != "vm1" {
		t.Fatal(h.launches.asked, h.c.Boots.known)
	}
}

// TestLostProofFreesNothing: a stage whose guest is not proved to be the client any more
// stays, serves on and keeps its claim. Only its own process's end ends it.
func TestLostProofFreesNothing(t *testing.T) {
	h := newHost(t)
	h.mustSettle()
	s := h.mustStage(boot1)
	h.launches.notClient = errOtherVM
	for _, boot := range []csirecord.ID{boot1, boot2} {
		_, err := h.Stage(t.Context(), h.request(boot))
		wantReason(t, "Stage", err, "guest-not-client")
		h.mustSettle()
		h.want("no proof", "", csihostapi.AnswerServing)
		if c := h.claim(); c.Stage != s || len(c.Unproven) != 0 {
			t.Fatalf("claim %+v", c)
		}
	}
	h.start()
	h.mustSettle()
	h.want("no proof after a restart", "", csihostapi.AnswerServing)

	h.launches.reboot()
	h.mustSettle()
	_, err := h.Stage(t.Context(), h.request(boot2))
	wantReason(t, "the next boot", err, "guest-not-client")
	h.want("the next boot", "", csihostapi.AnswerRefusing)
	if c := h.claim(); c.Worker != "r0" || c.Stage != 0 || len(c.Unproven) != 1 {
		t.Fatalf("free for another worker: %+v", c)
	}
}

// TestNoObserverNoProof: without guest_vm nobody asks, and Stage works as before.
func TestNoObserverNoProof(t *testing.T) {
	h := newHost(t)
	h.launches.notClient = errOtherVM
	h.c.Launches, h.c.Boots = nil, nil
	h.mustSettle()
	h.mustStage(boot1)
	if len(h.launches.asked) != 0 {
		t.Fatal(h.launches.asked)
	}
}

// abandoned is a host with a stage that never became complete, whose end was recorded
// and then cut off.
func abandoned(t *testing.T) *host {
	t.Helper()
	h := newHost(t)
	h.mustSettle()
	h.memory.LoseNextReply()
	if _, err := h.Stage(t.Context(), h.request(boot1)); err == nil {
		t.Fatal("no error")
	}
	cur, ok := h.current()
	if !ok || cur.State != csirecord.Claiming {
		t.Fatalf("%+v", cur)
	}
	h.drop = func(context.Context) error { return errors.New("not yet") }
	if h.unstage(boot1, cur.Generation) == nil {
		t.Fatal("no error")
	}
	if cur, ok = h.current(); !ok || cur.State != csirecord.Closing || cur.End != csirecord.Abandoned {
		t.Fatalf("%+v", cur)
	}
	h.drop = nil
	return h
}

// TestAbandonedEndThenBootUnknown: the stage was never returned to a guest, so nothing is
// mounted, and its end is decided. It is finished although nobody knows the boot any
// more, or can look.
func TestAbandonedEndThenBootUnknown(t *testing.T) {
	for what, change := range map[string]func(*host){
		"file lost":        func(h *host) { h.setBoots(nil) },
		"guest_vm changed": func(h *host) { h.launches.foreign = map[string]bool{"vm1": true} },
		"cannot look":      func(h *host) { h.launches.err = errors.New("cannot look") },
	} {
		h := abandoned(t)
		h.launches.reboot()
		change(h)
		h.start()
		if err := h.settleNow(); err != nil {
			t.Error(what, err)
		}
		if cur, ok := h.current(); ok {
			t.Errorf("stuck: %s: %+v", what, cur)
			continue
		}
		// Nothing was mounted, so nothing is unproven.
		if c := h.claim(); c.Worker != "" || c.Stage != 0 || len(c.Unproven) != 0 {
			t.Errorf("%s: claim %+v", what, c)
		}
		h.want(what, "", csihostapi.AnswerRefusing)
		h.launches.err = nil
		h.mustStage(boot2)
	}
}

// TestAbandonedEndWithoutObserver: the default path stays as it was. The guest's repeated
// Unstage finishes the end, not the daemon.
func TestAbandonedEndWithoutObserver(t *testing.T) {
	h := abandoned(t)
	h.start()
	h.c.Launches, h.c.Boots = nil, nil
	for range 3 {
		h.mustSettle()
	}
	cur, ok := h.current()
	if !ok || cur.End != csirecord.Abandoned {
		t.Fatalf("%+v", cur)
	}
	if err := h.unstage(boot1, cur.Generation); err != nil {
		t.Fatal(err)
	}
	h.mustStage(boot2)
}
