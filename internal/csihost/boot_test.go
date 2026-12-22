package csihost

import (
	"context"
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/csihostapi"
	"git.buetow.org/homelabfs/internal/csirecord"
)

// TestGuestReboot: the old stage ends only after the host saw the VM process
// end, stays unproven, and lets the same worker stage again.
func TestGuestReboot(t *testing.T) {
	h := newHost(t)
	h.mustSettle()
	s := h.mustStage(boot1)
	if _, err := h.Publish(t.Context(), h.publish(boot1, s)); err != nil {
		t.Fatal(err)
	}
	// A new boot ID alone is only the guest's word.
	_, err := h.Stage(t.Context(), h.request(boot2))
	wantErr(t, "new boot, process alive", err, csirecord.ErrStaged)
	h.mustSettle()
	h.want("process alive", "", csihostapi.AnswerServing)

	h.launches.err = errors.New("cannot tell")
	wantReason(t, "observer fails", h.settleNow(), "guest-launch-unknown")
	h.want("observer fails", "", csihostapi.AnswerServing)
	h.launches.err = nil

	h.launches.reboot()
	h.mustSettle()
	h.want("process ended", "", csihostapi.AnswerRefusing)
	if c := h.claim(); c.Worker != "r0" || c.Stage != 0 || len(c.Unproven) != 1 || c.Unproven[0].Stage != s {
		t.Fatalf("claim %+v", c)
	}
	_, err = h.Stage(t.Context(), h.request(boot1))
	wantErr(t, "old boot again", err, csirecord.ErrOtherBoot)
	// boot2 was seen in the process that ended, so it is over as well.
	_, err = h.Stage(t.Context(), h.request(boot2))
	wantErr(t, "other boot of the ended process", err, csirecord.ErrOtherBoot)
	h.mustStage(tid(22))
	h.want("new boot", "", csihostapi.AnswerServing)
}

// TestRebootDuringStage: the VM ends while the old boot's Stage runs. Whether
// that Stage worked or failed half way, its record is ended and never served.
func TestRebootDuringStage(t *testing.T) {
	for _, lost := range []bool{false, true} {
		h := newHost(t)
		h.mustSettle()
		h.launches.during = h.launches.reboot
		if lost {
			h.memory.LoseNextReply()
		}
		if _, err := h.Stage(t.Context(), h.request(boot1)); err == nil {
			t.Fatal("staged for a guest that is gone")
		}
		if cur, ok := h.current(); ok {
			t.Fatalf("record left: %+v", cur)
		}
		if epoch, _ := h.auth.Serving(); epoch != 0 {
			t.Fatal("the export served")
		}
		if c := h.claim(); c.Stage != 0 || (len(c.Unproven) == 1) == lost {
			t.Fatalf("lost reply %v: claim %+v", lost, c)
		}
		h.mustStage(boot2)
	}
}

// TestRebootDuringStageWithoutClaimStore: the end is decided although it cannot
// be finished, and finished later.
func TestRebootDuringStageWithoutClaimStore(t *testing.T) {
	h := newHost(t)
	h.mustSettle()
	h.launches.during = h.launches.reboot
	h.drop = func(context.Context) error { h.memory.SetAvailable(false); return nil }
	_, err := h.Stage(t.Context(), h.request(boot1))
	wantErr(t, "Stage", err, csirecord.ErrOtherBoot)
	h.want("end not finished", "", csihostapi.AnswerRefusing)
	if err := h.settleNow(); err == nil {
		t.Fatal("settled without the claim store")
	}
	h.memory.SetAvailable(true)
	h.mustSettle()
	if c := h.claim(); c.Stage != 0 || len(c.Unproven) != 1 {
		t.Fatalf("claim %+v", c)
	}
}

// TestRebootAfterRecordedUnstage: a proved umount that was cut off is finished
// as an umount, not as a reboot.
func TestRebootAfterRecordedUnstage(t *testing.T) {
	h := newHost(t)
	h.mustSettle()
	s := h.mustStage(boot1)
	h.drop = func(context.Context) error { return errors.New("no") }
	if err := h.unstage(boot1, s); err == nil {
		t.Fatal("not interrupted")
	}
	h.drop = nil
	h.launches.reboot()
	h.mustSettle()
	if c := h.claim(); c.Worker != "" || len(c.Unproven) != 0 {
		t.Fatalf("claim %+v", c)
	}
	h.mustStage(boot2)
}

// TestUnseenBootBlocks: without an observation, for example after a daemon
// restart or without an observer, the old boot's stage stays.
func TestUnseenBootBlocks(t *testing.T) {
	h := newHost(t)
	h.mustSettle()
	h.mustStage(boot1)
	h.launches.reboot()
	h.start()
	h.mustSettle()
	for range 2 {
		_, err := h.Stage(t.Context(), h.request(boot2))
		wantErr(t, "new boot", err, csirecord.ErrStaged)
		h.mustSettle()
	}
	h.c.Launches = nil
	_, err := h.Stage(t.Context(), h.request(boot2))
	wantErr(t, "no observer", err, csirecord.ErrStaged)
}

// TestBootsAreBounded, and the current stage's boot is never forgotten.
func TestBootsAreBounded(t *testing.T) {
	h := newHost(t)
	h.mustSettle()
	h.mustStage(boot1)
	for i := range 3 * maxBoots {
		_, _ = h.Stage(t.Context(), h.request(csirecord.ID{1, byte(i), 7}))
	}
	if len(h.boots) > maxBoots || h.boots[boot1] == "" {
		t.Fatal(len(h.boots), h.boots[boot1])
	}
}
