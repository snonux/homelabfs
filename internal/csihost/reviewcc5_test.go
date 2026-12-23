package csihost

import (
	"context"
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/csihostapi"
	"git.buetow.org/homelabfs/internal/csirecord"
)

// slowProof is a proof during which the test does something.
type slowProof struct {
	*fakeLaunches
	in func()
}

func (s *slowProof) Client(ctx context.Context, l string) error {
	if s.in != nil {
		s.in()
	}
	return s.fakeLaunches.Client(ctx, l)
}

// TestReviewEndDuringTheProof: the VM ends after it was proved and before the tie.
func TestReviewEndDuringTheProof(t *testing.T) {
	h := newHost(t)
	h.mustSettle()
	h.c.Launches = &slowProof{h.launches, h.launches.reboot}
	_, err := h.Stage(t.Context(), h.request(boot1))
	wantErr(t, "ended meanwhile", err, csirecord.ErrOtherBoot)
	h.c.Launches = h.launches
	h.mustSettle()
	h.want("ended meanwhile", "", csihostapi.AnswerRefusing)
	h.mustStage(boot2)
}

// TestReviewOthersWaitForTheProof: while a proof runs nobody else gets a step. So the end
// of the guest, a lost claim and an Unstage wait for it.
func TestReviewOthersWaitForTheProof(t *testing.T) {
	h := newHost(t)
	h.mustSettle()
	s := h.mustStage(boot1)
	h.c.Launches = &slowProof{h.launches, func() {
		h.launches.over["vm1"] = true
		t.Log("settle:", h.settleNow(), "- unstage:", h.unstage(boot1, s), "- status ready:", h.status().Ready)
		if !errors.Is(h.settleNow(), csirecord.ErrBusy) {
			t.Error("settle ran")
		}
	}}
	_, err := h.Stage(t.Context(), h.request(boot1))
	t.Log("Stage:", err)
	if err == nil {
		t.Error("staged for a guest that ended")
	}
}

// TestReviewRefusedStageIsQuiet: the stage of a good guest stays refused. Who sees it?
func TestReviewRefusedStageIsQuiet(t *testing.T) {
	h := newHost(t)
	h.mustSettle()
	h.launches.notClient = errOtherVM
	_, err := h.Stage(t.Context(), h.request(boot1))
	t.Log("answer to the guest:", csihostapi.AsError(err), "- status:", h.status().Ready, h.status().Reason)
}

// TestReviewAbandonedWhileTheGuestRuns: the settle loop now ends an abandoned stage of a
// guest that runs, in every state of the claim. Nothing may be served, freed for another
// worker while the claim names it, or block the guest's next Stage.
func TestReviewAbandonedWhileTheGuestRuns(t *testing.T) {
	h := abandoned(t) // the claim names the stage: its swap was committed
	cur, _ := h.current()
	if c := h.claim(); c.Stage != cur.Generation {
		t.Fatalf("claim %+v", c)
	}
	h.memory.SetAvailable(false)
	wantErr(t, "no claim store", h.settleNow(), coord.ErrUnavailable)
	h.want("no claim store", "", csihostapi.AnswerRefusing)
	h.disk.Crash()
	h.start()
	h.memory.SetAvailable(true)
	h.mustSettle()
	if _, ok := h.current(); ok {
		t.Fatal("not finished")
	}
	if c := h.claim(); c.Worker != "" || c.Highest != cur.Generation {
		t.Fatalf("claim %+v", c)
	}
	if err := h.unstage(boot1, cur.Generation); err != nil { // the guest's repetition
		t.Fatal(err)
	}
	if next := h.mustStage(boot1); next <= cur.Generation {
		t.Fatal(next)
	}
	h.want("again", "", csihostapi.AnswerServing)
}

// TestReviewServedIsNeverClaiming: whatever was returned to a guest is "staged" on disk,
// also after a power loss, so its end can never be "abandoned".
func TestReviewServedIsNeverClaiming(t *testing.T) {
	h := newHost(t)
	h.mustSettle()
	s := h.mustStage(boot1)
	h.disk.Crash()
	h.start()
	h.mustSettle()
	if cur, ok := h.current(); !ok || cur.State != csirecord.Staged || cur.Generation != s {
		t.Fatalf("%+v", cur)
	}
	h.drop = func(context.Context) error { return errors.New("not yet") }
	if h.unstage(boot1, s) == nil {
		t.Fatal("no error")
	}
	if cur, _ := h.current(); cur.End != csirecord.Unmounted {
		t.Fatalf("%+v", cur)
	}
	h.launches.err = errors.New("cannot look")
	if h.settleNow() == nil {
		t.Error("an unmounted end was finished without a look")
	}
}

// TestReviewDiskFaults cuts the first Stage at each disk step. A stage that is then
// "claiming" was not answered; one that was answered is "staged".
func TestReviewDiskFaults(t *testing.T) {
	for step := 1; step < 40; step++ {
		h := newHost(t)
		h.mustSettle()
		q := h.request(boot1)
		h.kill.left = step
		_, err := h.Stage(t.Context(), q)
		_, serving := h.auth.Serving()
		if err != nil && serving {
			t.Fatal(step, "serves after", err)
		}
		h.disk.Crash()
		h.start()
		cur, ok := h.current()
		if err == nil && (!ok || cur.State != csirecord.Staged) {
			t.Fatalf("%d: answered, but %+v", step, cur)
		}
		if err == nil {
			t.Log("steps:", step)
			return
		}
	}
	t.Fatal("never complete")
}
