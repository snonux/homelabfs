package csihost

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"git.buetow.org/homelabfs/internal/csihostapi"
	"git.buetow.org/homelabfs/internal/csirecord"
)

// A stage whose end has begun when a look finds its claim with another worker (task wc5). The
// end goes on by itself: the driver repeats its Unstage, and the host finishes the end of a
// guest that is gone. If the claim names the stage again by then, neither may free it.

var errCutOff = errors.New("cut off")

// ending is a host whose stage 2 is ending, by the guest's Unstage or because the guest is
// gone. The end is cut off before the export is closed, or before the claim is released.
func ending(t *testing.T, rebooted, releasing bool) (h *host, s uint64) {
	t.Helper()
	h = newHost(t)
	h.mustSettle()
	if err := h.unstage(boot1, h.mustStage(boot1)); err != nil {
		t.Fatal(err)
	}
	s = h.mustStage(boot1)
	h.drop = func(context.Context) error {
		if !releasing {
			return errCutOff
		}
		h.memory.SetAvailable(false)
		return nil
	}
	if rebooted {
		h.launches.reboot()
		_ = h.settleNow()
	} else {
		_ = h.unstage(boot1, s)
	}
	h.drop = nil
	h.memory.SetAvailable(true)
	want := csirecord.Closing
	if releasing {
		want = csirecord.Releasing
	}
	if cur, ok := h.current(); !ok || cur.State != want || (cur.End == csirecord.Rebooted) != rebooted {
		t.Fatalf("%s %s", cur.State, cur.End)
	}
	return h, s
}

// goesOn is what the driver and the host do by themselves about an end that is not complete.
func (h *host) goesOn(s uint64) {
	h.t.Helper()
	for range 3 {
		_ = h.settleNow()
		_ = h.unstage(boot1, s)
	}
}

// wantKept: the claim still names the stage, which has the mark, and only the operator's
// longer statement frees it.
func (h *host) wantKept(what string, s uint64, other *otherWorker) {
	h.t.Helper()
	if c := h.claim(); c.Stage != s || !h.marked() {
		h.t.Fatalf("%s: the claim names stage %d, want %d; marked %v", what, c.Stage, s, h.marked())
	}
	other.stillStaged()
	h.want(what, csihostapi.ReasonUnverified, csihostapi.AnswerRefusing)
	wantErr(h.t, what, h.EndRefused(h.t.Context(), s, false), csirecord.ErrClaimNamed)
	if err := h.EndRefused(h.t.Context(), s, true); err != nil {
		h.t.Fatal(what, err)
	}
	if _, ok := h.current(); ok {
		h.t.Fatal(what, "not ended")
	}
}

// TestEndingStageRemembersTheHolder: every look at the claim that finds another worker counts,
// also in a later lifetime.
func TestEndingStageRemembersTheHolder(t *testing.T) {
	looks := map[string]func(*host, uint64){
		"restart":                           func(h *host, _ uint64) { h.start(); _ = h.settleNow() },
		"ClaimStatus":                       func(h *host, _ uint64) { _, _ = h.Claim(h.t.Context(), volA) },
		"ClaimStatus before the first pass": func(h *host, _ uint64) { h.start(); _, _ = h.Claim(h.t.Context(), volA) },
		"release":                           func(h *host, s uint64) { h.goesOn(s) },
	}
	for look, f := range looks {
		for i := range 8 {
			rebooted, releasing, restart := i&1 != 0, i&2 != 0, i&4 != 0
			what := fmt.Sprintf("%s, rebooted %v, releasing %v, restart after it %v", look, rebooted, releasing, restart)
			h, s := ending(t, rebooted, releasing)
			again := newClaims(t)
			other := newOtherWorker(t, again, h)
			other.stage() // its Highest is below s
			h.claims.ClaimStore = again
			f(h, s)
			h.claims.ClaimStore = h.memory
			if restart {
				h.disk.Crash()
				h.start()
			}
			h.goesOn(s)
			h.wantKept(what, s, other)
		}
	}
}

// TestClaimStatusBeforeTheFirstPass (review of wc5, N1): the daemon has reported another worker
// before it looked at its stage itself. A complete stage is not served after that either.
func TestClaimStatusBeforeTheFirstPass(t *testing.T) {
	h := newHost(t)
	h.mustSettle()
	s := h.mustStage(boot1)
	h.start()
	h.lose()
	if c, err := h.Claim(t.Context(), volA); err != nil || c.Worker != "r1" {
		t.Fatal(c.Worker, err)
	}
	h.claims.ClaimStore = h.memory
	wantErr(t, "settle", h.settleNow(), csirecord.ErrRefused)
	h.want("claim back", csihostapi.ReasonUnverified, csihostapi.AnswerRefusing)
	if c := h.claim(); c.Stage != s || !h.marked() {
		t.Fatalf("claim %+v, marked %v", c, h.marked())
	}
}

// TestClaimStatusReportsWhatItRemembers: while another step runs, for example one that waits
// for the old export to close, nothing can be remembered. Then nothing is reported either.
func TestClaimStatusReportsWhatItRemembers(t *testing.T) {
	h := newHost(t)
	h.mustSettle()
	h.mustStage(boot1)
	h.lose()
	h.turn <- struct{}{}
	c, err := h.Claim(t.Context(), volA)
	<-h.turn
	if wantErr(t, "busy", err, csirecord.ErrBusy); c.Worker != "" {
		t.Fatal("reported and not remembered:", c.Worker)
	}
}

// TestFirstPassLeavesAnOrdinaryEnd: a releasing stage is readopted while the claim store is
// down, while its claim is older, and after its claim was released and taken by another.
func TestFirstPassLeavesAnOrdinaryEnd(t *testing.T) {
	for what, claims := range map[string]func(*host) csirecord.ClaimStore{
		"down":  func(h *host) csirecord.ClaimStore { h.memory.SetAvailable(false); return h.memory },
		"older": func(h *host) csirecord.ClaimStore { return newClaims(h.t) },
		"released": func(h *host) csirecord.ClaimStore {
			again := newClaims(h.t)
			other := newOtherWorker(h.t, again, h)
			other.unstage(other.stage())
			other.stage()
			return again
		},
	} {
		h, _ := ending(t, false, true)
		h.claims.ClaimStore = claims(h)
		h.start()
		if err := h.settleNow(); err != nil || h.marked() {
			t.Fatal(what, err)
		}
		if err := h.status().Authority.Check(); err != nil {
			t.Fatal(what, "the driver has no authority to go on with:", err)
		}
	}
}

// TestEndingStageOfAnother: while the claim is the other worker's the operator's first
// statement is enough, and the claim stays as it is.
func TestEndingStageOfAnother(t *testing.T) {
	for _, rebooted := range []bool{false, true} {
		for _, releasing := range []bool{false, true} {
			h, s := ending(t, rebooted, releasing)
			h.lose()
			h.start()
			h.goesOn(s)
			if !h.marked() {
				t.Fatal("not marked")
			}
			if err := h.EndRefused(t.Context(), s, false); err != nil {
				t.Fatal(err)
			}
			r, err := csirecord.ReadClaim(t.Context(), h.claims.ClaimStore, volA)
			if _, ok := h.current(); ok || err != nil || r.Claim.Worker != "r1" || r.Claim.Stage == 0 {
				t.Fatalf("ended %v, claim %+v, %v", !ok, r.Claim, err)
			}
		}
	}
}

// TestEndingStageWithoutHolder: no look found another worker, so the end finishes by itself
// once the claim can be read or is restored. An older free claim shows no holder.
func TestEndingStageWithoutHolder(t *testing.T) {
	for _, rebooted := range []bool{false, true} {
		for _, releasing := range []bool{false, true} {
			for _, older := range []bool{false, true} {
				h, s := ending(t, rebooted, releasing)
				if older {
					h.claims.ClaimStore = newClaims(t)
				} else {
					h.memory.SetAvailable(false)
				}
				h.start()
				h.goesOn(s)
				if h.marked() {
					t.Fatal("marked without a holder")
				}
				h.memory.SetAvailable(true)
				h.claims.ClaimStore = h.memory
				h.goesOn(s)
				if cur, ok := h.current(); ok {
					t.Fatalf("rebooted %v, releasing %v, older %v: %s", rebooted, releasing, older, cur.State)
				}
				if c := h.claim(); c.Stage != 0 || (c.Worker != "") != rebooted {
					t.Fatalf("claim of %q names %d", c.Worker, c.Stage)
				}
			}
		}
	}
}

// TestReleasedClaimIsNoLoss: the claim was released, only the record does not say so yet, and
// another worker has staged since. A ClaimStatus takes that for no loss, and the end finishes.
func TestReleasedClaimIsNoLoss(t *testing.T) {
	h, s := ending(t, false, true)
	again := newClaims(t)
	other := newOtherWorker(t, again, h)
	other.unstage(other.stage())
	if next := other.stage(); next < s {
		t.Fatal(next)
	}
	h.claims.ClaimStore = again
	_, _ = h.Claim(t.Context(), volA)
	if h.marked() {
		t.Fatal("an ordinary release got the mark")
	}
	if err := h.unstage(boot1, s); err != nil {
		t.Fatal(err)
	}
	if _, ok := h.current(); ok {
		t.Fatal("not ended")
	}
	other.stillStaged()
}

// TestOlderClaimKeepsTheAuthority: the driver can repeat its Unstage at once when the claim is
// right again, without another pass of the host.
func TestOlderClaimKeepsTheAuthority(t *testing.T) {
	h, s := ending(t, false, true)
	h.claims.ClaimStore = newClaims(t)
	wantErr(t, "older", h.unstage(boot1, s), csirecord.ErrClaimFree)
	if err := h.status().Authority.Check(); err != nil {
		t.Fatal("the driver has no authority to go on with:", err)
	}
	h.claims.ClaimStore = h.memory
	if err := h.unstage(boot1, s); err != nil {
		t.Fatal(err)
	}
}

// TestCrashWhileMarkingAnEnd: the mark is lost only if it was never durable, and within the
// lifetime that saw the other worker not even then.
func TestCrashWhileMarkingAnEnd(t *testing.T) {
	points := 0
	for _, after := range []bool{false, true} {
		for _, crash := range []bool{false, true} {
			for n := 1; ; n++ {
				what := fmt.Sprintf("after=%v crash=%v step %d", after, crash, n)
				h, s := ending(t, false, false)
				again := newClaims(t)
				other := newOtherWorker(t, again, h)
				other.stage()
				h.claims.ClaimStore = again
				h.start()
				h.kill.left, h.kill.after = n, after
				_ = h.settleNow()
				h.want(what, h.status().Reason, csihostapi.AnswerRefusing)
				h.claims.ClaimStore = h.memory
				if got, io := h.ClaimIO(); !io || got != s {
					t.Fatal(what, "the supervisor is not told:", got, io)
				}
				if !h.kill.killed {
					h.kill.left = 0
					h.goesOn(s)
					h.wantKept(what, s, other)
					break
				}
				points++
				h.kill.killed = false // the disk is back, the store has failed for good
				h.goesOn(s)
				if c := h.claim(); c.Stage != s {
					t.Fatal(what, "freed in the same lifetime")
				}
				if crash {
					h.disk.Crash()
				}
				h.start()
				if h.marked() {
					h.goesOn(s)
					h.wantKept(what, s, other)
				}
			}
		}
	}
	if points < 20 {
		t.Fatal("only", points, "points")
	}
}
