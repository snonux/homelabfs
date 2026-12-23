package csihost

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"maps"
	"strings"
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

// setBoots replaces the file of guest boots; nil removes it.
func (h *host) setBoots(data []byte) {
	h.t.Helper()
	if data != nil {
		if err := writeBoots(h.t.Context(), h.disk, data); err != nil {
			h.t.Fatal(err)
		}
	} else if err := h.disk.Rename(h.t.Context(), bootsName, "lost"); err != nil {
		h.t.Fatal(err)
	}
}

// TestUnseenBootBlocks: without an observation, because the file of guest boots is
// lost or damaged, or without an observer, the old boot's stage stays.
func TestUnseenBootBlocks(t *testing.T) {
	for what, damage := range map[string]func(*host, []byte){
		"lost":    func(h *host, _ []byte) { h.setBoots(nil) },
		"empty":   func(h *host, _ []byte) { h.setBoots([]byte{}) },
		"cut":     func(h *host, b []byte) { h.setBoots(b[:len(b)-1]) },
		"longer":  func(h *host, b []byte) { h.setBoots(append(b, ' ')) },
		"changed": func(h *host, b []byte) { h.setBoots(bytes.Replace(b, []byte("vm1"), []byte("vm0"), 1)) },
	} {
		h := newHost(t)
		h.mustSettle()
		h.mustStage(boot1)
		data, err := readBoots(t.Context(), h.disk)
		if err != nil {
			t.Fatal(err)
		}
		damage(h, data)
		h.launches.reboot()
		h.start()
		if (h.bootsErr == nil) != (what == "lost") {
			t.Fatal(what, h.bootsErr)
		}
		h.mustSettle()
		h.want(what, "", csihostapi.AnswerServing)
		for range 2 {
			_, err := h.Stage(t.Context(), h.request(boot2))
			wantErr(t, what+": new boot", err, csirecord.ErrStaged)
			h.mustSettle()
		}
		h.start()
		if h.bootsErr != nil {
			t.Fatal(what, "not replaced by the next boot:", h.bootsErr)
		}
	}
	h := newHost(t)
	h.mustSettle()
	h.mustStage(boot1)
	h.launches.reboot()
	h.c.Launches, h.c.Boots = nil, nil
	_, err := h.Stage(t.Context(), h.request(boot2))
	wantErr(t, "no observer", err, csirecord.ErrStaged)
	h.mustSettle()
	h.want("no observer", "", csihostapi.AnswerServing)
	c := h.config(h.open())
	c.Boots = nil
	if _, err := New(c); err == nil {
		t.Fatal("an observer without a memory")
	}
}

// TestRebootOverRestart: the daemon restarts, also after a power loss, and still
// knows in which process the stage's guest ran. It serves while that process lives
// and ends the stage once it is gone, whether that was before or after the restart.
func TestRebootOverRestart(t *testing.T) {
	for _, before := range []bool{true, false} {
		h := newHost(t)
		h.mustSettle()
		s := h.mustStage(boot1)
		h.disk.Crash()
		if before {
			h.launches.reboot()
		} else {
			h.start()
			h.mustSettle()
			h.want("same process", "", csihostapi.AnswerServing)
			_, err := h.Stage(t.Context(), h.request(boot2))
			wantErr(t, "new boot, process alive", err, csirecord.ErrStaged)
			h.launches.reboot()
		}
		h.start()

		h.launches.err = errors.New("cannot tell")
		wantReason(t, "observer fails", h.settleNow(), "guest-launch-unknown")
		h.want("observer fails", csihostapi.ReasonUnverified, csihostapi.AnswerWaiting)
		if cur, ok := h.current(); !ok || cur.State != csirecord.Staged {
			t.Fatalf("ended in doubt: %+v", cur)
		}
		h.launches.err = nil

		h.mustSettle()
		h.want("process gone", "", csihostapi.AnswerRefusing)
		if c := h.claim(); c.Worker != "r0" || c.Stage != 0 || len(c.Unproven) != 1 || c.Unproven[0].Stage != s {
			t.Fatalf("claim %+v", c)
		}
		_, err := h.Stage(t.Context(), h.request(boot1))
		wantErr(t, "old boot again", err, csirecord.ErrOtherBoot)
		h.mustStage(tid(22))
		h.want("new boot", "", csihostapi.AnswerServing)
	}
}

// TestBootIsDurableBeforeTheStage: wherever the daemon is killed in a Stage, power
// loss included, a stage that is left has a boot that is known. So a guest reboot
// never blocks the volume.
func TestBootIsDurableBeforeTheStage(t *testing.T) {
	points := 0
	for _, after := range []bool{false, true} {
		for n := 1; ; n++ {
			h := newHost(t)
			h.killBoots = true
			h.start()
			h.mustSettle()
			h.kill.left, h.kill.after = n, after
			_, err := h.Stage(t.Context(), h.request(boot1))
			if !h.kill.killed {
				if err != nil {
					t.Fatal(err)
				}
				break
			}
			points++
			if err == nil {
				t.Fatal("the kill at", n, "was not reported")
			}
			if cur, ok := h.current(); ok && h.c.Boots.known[boot1] == "" {
				t.Fatalf("kill %d: %+v without its boot", n, cur)
			}
			h.disk.Crash()
			h.launches.reboot()
			h.start()
			h.mustSettle()
			if cur, ok := h.current(); ok {
				t.Fatalf("kill %d, after %v: left %+v", n, after, cur)
			}
			h.mustStage(boot2)
		}
	}
	if points < 12 {
		t.Fatal("only", points, "kill points")
	}
	t.Log(points, "kill points")
}

// TestBootNotWritten: if the boot cannot be kept, nothing is staged for it, and the
// repeated request works.
func TestBootNotWritten(t *testing.T) {
	h := newHost(t)
	h.mustSettle()
	good := h.c.Boots.fs
	h.c.Boots.fs = &killFS{FS: h.disk, killed: true}
	_, err := h.Stage(t.Context(), h.request(boot1))
	wantReason(t, "not written", err, "guest-launch-unknown")
	if cur, ok := h.current(); ok || h.claim().Worker != "" {
		t.Fatalf("staged: %+v", cur)
	}
	h.c.Boots.fs = good
	h.mustStage(boot1)
}

// TestBootsFile: only the exact bytes count.
func TestBootsFile(t *testing.T) {
	known := map[csirecord.ID]string{boot2: "vm2", boot1: "vm1"}
	data, err := encodeBoots(known)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := decodeBoots(data); err != nil || !maps.Equal(got, known) {
		t.Fatal(got, err)
	}
	if none, err := encodeBoots(nil); err != nil {
		t.Fatal(err)
	} else if got, err := decodeBoots(none); err != nil || len(got) != 0 {
		t.Fatal(got, err)
	}
	signed := func(body string) []byte {
		sum := sha256.Sum256([]byte(body))
		return []byte(bootsMagic + hex.EncodeToString(sum[:]) + "\n" + body)
	}
	one := `{"Boot":"` + boot1.String() + `","Launch":"vm1"}`
	if _, err := decodeBoots(signed("[" + one + "]")); err != nil {
		t.Fatal(err)
	}
	many := map[csirecord.ID]string{}
	for i := range maxBoots + 1 {
		many[csirecord.ID{1, byte(i)}] = "vm"
	}
	tooMany, err := encodeBoots(many)
	if err != nil {
		t.Fatal(err)
	}
	for what, bad := range map[string][]byte{
		"null":          signed("null"),
		"twice":         signed("[" + one + "," + one + "]"),
		"unknown field": signed("[" + strings.Replace(one, "}", `,"X":1}`, 1) + "]"),
		"space":         signed("[ " + one + "]"),
		"empty launch":  signed("[" + strings.Replace(one, "vm1", "", 1) + "]"),
		"checksum":      bytes.Replace(data, []byte("vm1"), []byte("vm3"), 1),
		"version":       bytes.Replace(data, []byte("/1 "), []byte("/2 "), 1),
		"too many":      tooMany,
	} {
		if got, err := decodeBoots(bad); err == nil {
			t.Error(what, got)
		}
	}
	for _, bad := range []string{"", "a\nb", "\xff", strings.Repeat("a", maxLaunch+1)} {
		if _, err := encodeBoots(map[csirecord.ID]string{boot1: bad}); err == nil {
			t.Errorf("encoded %q", bad)
		}
	}
}

// TestBootsAreBounded, and the current stage's boot is never forgotten.
func TestBootsAreBounded(t *testing.T) {
	h := newHost(t)
	h.mustSettle()
	h.mustStage(boot1)
	for i := range 3 * maxBoots {
		_, _ = h.Stage(t.Context(), h.request(csirecord.ID{1, byte(i), 7}))
	}
	h.start()
	if known := h.c.Boots.known; h.bootsErr != nil || len(known) != maxBoots || known[boot1] == "" {
		t.Fatal(h.bootsErr, len(known), known[boot1])
	}
}
