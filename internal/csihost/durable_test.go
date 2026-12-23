package csihost

import (
	"context"
	"fmt"
	iofs "io/fs"
	"testing"

	"git.buetow.org/homelabfs/internal/csihostapi"
	"git.buetow.org/homelabfs/internal/csirecord"
	"git.buetow.org/homelabfs/internal/vfs"
)

// A stage that got IO because of its claim is never served again, in no later lifetime
// either (task fc5).

// watchFS looks before and after every write step of the records.
type watchFS struct {
	vfs.FS
	look func(step string)
}

func (w watchFS) Open(ctx context.Context, name string, flag int, perm iofs.FileMode) (vfs.File, error) {
	if flag != 0 {
		w.look("open")
	}
	f, err := w.FS.Open(ctx, name, flag, perm)
	return watchFile{f, w.look}, err
}
func (w watchFS) Rename(ctx context.Context, from, to string) error {
	w.look("rename")
	return w.FS.Rename(ctx, from, to)
}
func (w watchFS) SyncDir(ctx context.Context, name string) error {
	w.look("syncdir")
	defer w.look("synced")
	return w.FS.SyncDir(ctx, name)
}

type watchFile struct {
	vfs.File
	look func(string)
}

func (f watchFile) Sync(ctx context.Context) error {
	f.look("sync")
	return f.File.Sync(ctx)
}

// lose stages at another worker in a store that takes the place of the host's own.
func (h *host) lose() {
	h.t.Helper()
	again := newClaims(h.t)
	newOtherWorker(h.t, again, h).stage()
	h.claims.ClaimStore = again
}

// find makes the host find out: a running one by a look at the claim, a restarted one by
// its first pass.
func (h *host) find(restart bool) {
	h.t.Helper()
	if restart {
		_ = h.settleNow()
		return
	}
	_, _ = h.Claim(h.t.Context(), volA)
}

// TestRefusalSurvivesRestart: neither a kill nor a power cut lets a stage that got IO be
// served again, although the claim names it by then. That holds beside a refuse-all server.
func TestRefusalSurvivesRestart(t *testing.T) {
	for _, power := range []bool{false, true} {
		h, _, s := refusedOnce(t)
		for range 3 {
			if power {
				h.disk.Crash()
			}
			h.start()
			h.want("not looked yet", csihostapi.ReasonUnverified, csihostapi.AnswerWaiting)
			for range 2 {
				wantErr(t, "settle", h.settleNow(), csirecord.ErrClaimMismatch)
				h.want("restarted", csihostapi.ReasonUnverified, csihostapi.AnswerRefusing)
			}
			if got, io := h.ClaimIO(); !io || got != s {
				t.Fatal("ClaimIO:", got, io)
			}
			_, err := h.Stage(t.Context(), h.request(boot1))
			wantReason(t, "Stage", err, string(csihostapi.ReasonUnverified))
			_, err = h.Publish(t.Context(), h.publish(boot1, s))
			wantReason(t, "Publish", err, string(csihostapi.ReasonUnverified))
		}
		h.startRefusing()
		wantErr(t, "beside refuse-all", h.settleNow(), csirecord.ErrClaimMismatch)
		if got, io := h.ClaimIO(); !io || got != s {
			t.Fatal("ClaimIO beside refuse-all:", got, io)
		}
		// The claim store is not needed to go on refusing.
		h.start()
		h.memory.SetAvailable(false)
		_ = h.settleNow()
		h.want("claim store down", csihostapi.ReasonUnverified, csihostapi.AnswerRefusing)
	}
}

// TestRefusalIsDurableBeforeIO: while the mark is being written the export waits. A power
// cut right after the first IO finds the mark.
func TestRefusalIsDurableBeforeIO(t *testing.T) {
	for _, restart := range []bool{false, true} {
		h := newHost(t)
		h.mustSettle()
		h.mustStage(boot1)
		if restart {
			h.start()
		}
		steps := 0
		h.kill.FS = watchFS{h.disk, func(step string) {
			steps++
			if a := h.answer(); a != csihostapi.AnswerWaiting {
				t.Errorf("restart %v: %q at the step %s", restart, a, step)
			}
		}}
		h.lose()
		h.find(restart)
		h.want("found", csihostapi.ReasonUnverified, csihostapi.AnswerRefusing)
		if steps == 0 {
			t.Fatal("IO without a write")
		}
		h.disk.Crash()
		h.claims.ClaimStore = h.memory
		h.start()
		_ = h.settleNow()
		h.want("after the power cut", csihostapi.ReasonUnverified, csihostapi.AnswerRefusing)
	}
}

// TestCrashWhileRefusing kills the daemon, or lets one write or sync fail, at every step of
// writing the mark. Without the mark there was no IO; it stays JUKEBOX in that lifetime,
// also once the disk and the claim are back.
func TestCrashWhileRefusing(t *testing.T) {
	points := 0
	for _, restart := range []bool{false, true} {
		for _, after := range []bool{false, true} {
			for _, power := range []bool{false, true} {
				for n := 1; ; n++ {
					what := fmt.Sprintf("restart=%v after=%v power=%v step %d", restart, after, power, n)
					h := newHost(t)
					h.mustSettle()
					h.mustStage(boot1)
					if restart {
						h.start()
					}
					h.lose()
					h.kill.left, h.kill.after = n, after
					h.find(restart)
					if !h.kill.killed {
						h.want(what, csihostapi.ReasonUnverified, csihostapi.AnswerRefusing)
						break
					}
					points++
					h.crashedWhileRefusing(what, power)
				}
			}
		}
	}
	if points < 40 {
		t.Fatal("only", points, "points")
	}
}

func (h *host) crashedWhileRefusing(what string, power bool) {
	h.t.Helper()
	h.kill.killed, h.claims.ClaimStore = false, h.memory // the disk and the claim are back
	for range 2 {
		if h.settleNow() == nil {
			h.t.Fatal(what, "settled")
		}
		if st := h.status(); st.Ready || st.Reason != csihostapi.ReasonNotReady || st.Answer != csihostapi.AnswerWaiting {
			h.t.Fatalf("%s: %+v", what, st)
		}
	}
	if _, io := h.ClaimIO(); !io {
		h.t.Fatal(what, "does not tell the supervisor")
	}
	if power {
		h.disk.Crash()
	}
	marked := h.marked()
	h.start()
	if h.marked() != marked {
		h.t.Fatal(what, "opening changed the mark")
	}
	if marked {
		wantErr(h.t, what, h.settleNow(), csirecord.ErrClaimMismatch)
		h.want(what, csihostapi.ReasonUnverified, csihostapi.AnswerRefusing)
		return
	}
	h.mustSettle() // it never got IO, and the claim names it
	h.want(what, "", csihostapi.AnswerServing)
}
