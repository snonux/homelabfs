package csihost

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/csihostapi"
	"git.buetow.org/homelabfs/internal/csirecord"
)

// Requests that arrive late (review of sa5, B1). The node service of these tests
// is a faulty one: it mounts whatever Stage returns.

// TestLateUnstage: an Unstage from before a repeated Stage does not end the
// stage that the repeat returned, whether or not the first Stage was complete.
func TestLateUnstage(t *testing.T) {
	for _, incomplete := range []bool{false, true} {
		h := newHost(t)
		h.mustSettle()
		if incomplete {
			h.memory.LoseNextReply()
			if _, err := h.Stage(t.Context(), h.request(boot1)); err == nil {
				t.Fatal("the lost reply was not reported")
			}
		} else {
			h.mustStage(boot1)
		}
		cur, _ := h.current()
		sent := h.status().Authority
		if s := h.mustStage(boot1); s != cur.Generation {
			t.Fatal("the repeated Stage returned", s)
		}
		err := h.Unstage(t.Context(), ref(boot1, cur.Generation), sent)
		if h.claim().Stage != cur.Generation {
			t.Fatalf("incomplete %v: the late Unstage released the claim under the mount", incomplete)
		}
		wantErr(t, "late Unstage", err, csirecord.ErrStaleAuthority)
		h.want("after the late Unstage", "", csihostapi.AnswerServing)
	}
}

// TestLateUnpublish: the same for a publication, and the stage's other one stays.
func TestLateUnpublish(t *testing.T) {
	h := newHost(t)
	h.mustSettle()
	s := h.mustStage(boot1)
	other := h.publish(boot1, s)
	other.Pod, other.Target = "pod-2", "/pods/2/mount"
	if _, err := h.Publish(t.Context(), other); err != nil {
		t.Fatal(err)
	}
	sent := h.publish(boot1, s)
	g, err := h.Publish(t.Context(), sent)
	if err != nil {
		t.Fatal(err)
	}
	if again, err := h.Publish(t.Context(), h.publish(boot1, s)); err != nil || again != g {
		t.Fatal(again, err)
	}
	err = h.Unpublish(t.Context(), sent, g)
	if cur, _ := h.current(); len(cur.Publications) != 2 {
		t.Fatalf("the late Unpublish removed a bound publication: %+v", cur.Publications)
	}
	wantErr(t, "late Unpublish", err, csirecord.ErrStaleAuthority)
	wantErr(t, "Unstage", h.unstage(boot1, s), csirecord.ErrPublished)
	h.want("published", "", csihostapi.AnswerServing)
}

// TestLateStageAfterAnUnservedEnd (N2): also the end of a stage that never served
// makes older requests stale.
func TestLateStageAfterAnUnservedEnd(t *testing.T) {
	h := newHost(t)
	h.mustSettle()
	sent := h.request(boot1)
	h.memory.LoseNextReply()
	if _, err := h.Stage(t.Context(), sent); err == nil {
		t.Fatal("the lost reply was not reported")
	}
	cur, _ := h.current()
	if err := h.unstage(boot1, cur.Generation); err != nil {
		t.Fatal(err)
	}
	_, err := h.Stage(t.Context(), sent)
	if c := h.claim(); c.Worker != "" {
		t.Fatalf("the late Stage took the claim: %+v", c)
	}
	wantErr(t, "late Stage", err, csirecord.ErrStaleAuthority)
}

// TestRepeatsMoveOncePerRequest: only a request that names the authority of now
// moves it, so copies of one request move it once. A refused request, a no-op and
// a first Publish do not move it.
func TestRepeatsMoveOncePerRequest(t *testing.T) {
	h := newHost(t)
	h.mustSettle()
	s := h.mustStage(boot1)
	sent, before := h.request(boot1), h.status().Authority.Epoch
	if _, err := h.Stage(t.Context(), sent); err != nil {
		t.Fatal(err)
	}
	moved := h.status().Authority.Epoch
	if moved <= before {
		t.Fatal("the repeated Stage did not move the authority")
	}
	for range 5 {
		_, err := h.Stage(t.Context(), sent)
		wantErr(t, "copy", err, csirecord.ErrStaleAuthority)
	}
	if _, err := h.Stage(t.Context(), h.request(boot2)); err == nil {
		t.Fatal("staged for another boot")
	}
	p := h.publish(boot1, s)
	g, err := h.Publish(t.Context(), p)
	if err != nil {
		t.Fatal(err)
	}
	if err := h.Unpublish(t.Context(), p, g); err != nil {
		t.Fatal(err)
	}
	if got := h.status().Authority.Epoch; got != moved {
		t.Fatal("epoch", got, "want", moved)
	}
	if err := h.unstage(boot1, s); err != nil {
		t.Fatal(err)
	}
	ended := h.status().Authority.Epoch
	if err := h.unstage(boot1, s); err != nil {
		t.Fatal(err)
	}
	if got := h.status().Authority.Epoch; ended <= moved || got != ended {
		t.Fatal("epochs", moved, ended, got)
	}
}

// TestRepeatWithoutClaimStore: a repeated Stage or Publish that cannot read the
// claim leaves a live mount served, under the same authority.
func TestRepeatWithoutClaimStore(t *testing.T) {
	h := newHost(t)
	h.mustSettle()
	s := h.mustStage(boot1)
	if _, err := h.Publish(t.Context(), h.publish(boot1, s)); err != nil {
		t.Fatal(err)
	}
	before := h.status()
	h.memory.SetAvailable(false)
	_, err := h.Stage(t.Context(), h.request(boot1))
	wantErr(t, "Stage", err, coord.ErrUnavailable)
	h.want("after Stage", "", csihostapi.AnswerServing)
	_, err = h.Publish(t.Context(), h.publish(boot1, s))
	wantErr(t, "Publish", err, coord.ErrUnavailable)
	if st := h.want("after Publish", "", csihostapi.AnswerServing); st.Authority != before.Authority {
		t.Fatal("moved")
	}
}

// TestInterruptedMove: if the claim store goes away in the middle of a move, the
// export waits and never refuses; settle finishes the move, and the late Unstage
// stays stale.
func TestInterruptedMove(t *testing.T) {
	h := newHost(t)
	h.mustSettle()
	s := h.mustStage(boot1)
	sent, looks := h.status().Authority, 0
	h.launches.looked = func() { // before the proof, before the record, after the claim was read
		if looks++; looks == 3 {
			h.memory.SetAvailable(false)
		}
	}
	_, err := h.Stage(t.Context(), h.request(boot1))
	wantErr(t, "Stage", err, coord.ErrUnavailable)
	h.want("in the middle", csihostapi.ReasonUnverified, csihostapi.AnswerWaiting)
	h.memory.SetAvailable(true)
	h.mustSettle()
	h.want("settled", "", csihostapi.AnswerServing)
	wantErr(t, "late Unstage", h.Unstage(t.Context(), ref(boot1, s), sent), csirecord.ErrStaleAuthority)
}

// TestObserverFailsWhileWithdrawn (N1): one failed look at the guest's process
// does not leave the mounted stage unserved once the claim is back.
func TestObserverFailsWhileWithdrawn(t *testing.T) {
	h := newHost(t)
	h.mustSettle()
	h.mustStage(boot1)
	h.claims.ClaimStore = csirecord.NewMemoryClaims(testCluster)
	if _, err := h.Stage(t.Context(), h.request(boot1)); err == nil {
		t.Fatal("staged without the claim")
	}
	h.claims.ClaimStore = h.memory
	h.launches.err = errors.New("cannot tell")
	for range 2 {
		wantReason(t, "observer fails", h.settleNow(), "guest-launch-unknown")
		h.want("observer fails", csihostapi.ReasonUnverified, csihostapi.AnswerWaiting)
	}
	h.launches.err = nil
	h.mustSettle()
	h.want("observer works", "", csihostapi.AnswerServing)
}

// TestClaimReadWithdraws (N9): a ClaimStatus that finds the claim gone withdraws
// the export, as a Stage does; one that finds it, or nothing, does not.
func TestClaimReadWithdraws(t *testing.T) {
	h := newHost(t)
	h.mustSettle()
	h.mustStage(boot1)
	before := h.status().Authority
	if _, err := h.Claim(t.Context(), volA); err != nil {
		t.Fatal(err)
	}
	h.memory.SetAvailable(false)
	if _, err := h.Claim(t.Context(), volA); err == nil {
		t.Fatal("read without the claim store")
	}
	if st := h.want("claim store down", "", csihostapi.AnswerServing); st.Authority != before {
		t.Fatal("moved")
	}
	h.memory.SetAvailable(true)
	h.claims.ClaimStore = csirecord.NewMemoryClaims(testCluster)
	_, err := h.Claim(t.Context(), volA)
	wantErr(t, "claim gone", err, csirecord.ErrNoClaim)
	h.want("claim gone", csihostapi.ReasonUnverified, csihostapi.AnswerWaiting)
	h.claims.ClaimStore = newClaims(t)
	if c, err := h.Claim(t.Context(), volA); err != nil || c.Worker != "" {
		t.Fatal(c, err)
	}
	h.claims.ClaimStore = h.memory
	h.mustSettle()
	h.want("claim back", "", csihostapi.AnswerServing)
}

// TestCorruptClaimWaits: an unreadable claim takes the export away, but the guest
// keeps its pages.
func TestCorruptClaimWaits(t *testing.T) {
	h := newHost(t)
	h.mustSettle()
	h.mustStage(boot1)
	if err := h.step(func() error { h.doubt(t.Context(), fmt.Errorf("claim: %w", csirecord.ErrCorrupt)); return nil }); err != nil {
		t.Fatal(err)
	}
	h.want("corrupt claim", csihostapi.ReasonUnverified, csihostapi.AnswerWaiting)
}

// TestFailedGrant: the export waits, and a later look serves it.
func TestFailedGrant(t *testing.T) {
	h := newHost(t)
	h.mustSettle()
	if err := h.auth.Grant(7); err != nil {
		t.Fatal(err)
	}
	if err := h.auth.Revoke(t.Context()); err != nil {
		t.Fatal(err)
	}
	_, err := h.Stage(t.Context(), h.request(boot1))
	wantReason(t, "Stage", err, "export-not-closed")
	h.want("not granted", csihostapi.ReasonUnverified, csihostapi.AnswerWaiting)
	h.mustSettle()
	if st := h.want("granted", "", csihostapi.AnswerServing); st.Authority.Epoch <= 7 {
		t.Fatal(st.Authority)
	}
}

// TestObserverFailsAfterStage: a stage whose guest may be gone is not served
// until the repeated request could look.
func TestObserverFailsAfterStage(t *testing.T) {
	h := newHost(t)
	h.mustSettle()
	h.launches.during = func() { h.launches.err = errors.New("cannot tell") }
	_, err := h.Stage(t.Context(), h.request(boot1))
	wantReason(t, "Stage", err, "guest-launch-unknown")
	if _, serving := h.auth.Serving(); serving {
		t.Fatal("served")
	}
	h.launches.err = nil
	h.mustStage(boot1)
	h.want("looked", "", csihostapi.AnswerServing)
}

// TestEndedBootTakesNothing: a boot that is known to have ended is refused before
// anything is allocated for it.
func TestEndedBootTakesNothing(t *testing.T) {
	h := newHost(t)
	h.mustSettle()
	h.mustStage(boot1)
	h.launches.reboot()
	h.mustSettle()
	before := h.claim()
	_, err := h.Stage(t.Context(), h.request(boot1))
	wantErr(t, "Stage", err, csirecord.ErrOtherBoot)
	if after := h.claim(); after.Highest != before.Highest || len(after.Unproven) != len(before.Unproven) {
		t.Fatalf("claim %+v, before %+v", after, before)
	}
}

// TestLateWalks: random calls of a node service that keeps no rule about late
// requests, whose requests and replies get lost or arrive much later. Whatever
// it has mounted keeps its record and claim and is never refused.
func TestLateWalks(t *testing.T) {
	total := map[string]int{}
	for seed := range uint64(300) {
		w := &lateWalk{h: newHost(t), r: rand.New(rand.NewPCG(seed, 3)), bound: map[string]uint64{}, done: total}
		w.h.mustSettle()
		for range 60 {
			w.step()
			if err := w.check(); err != "" {
				t.Fatalf("seed %d: %s\n%s", seed, err, strings.Join(w.trace, "\n"))
			}
		}
	}
	t.Log(total)
	for _, k := range []string{"stage", "unstage", "publish", "unpublish", "late", "restart"} {
		if total[k] == 0 {
			t.Error("never reached:", k)
		}
	}
}

type lateWalk struct {
	h       *host
	r       *rand.Rand
	mounted uint64            // the stage that is mounted
	bound   map[string]uint64 // the publications that are bound, by target
	late    []func() error
	down    bool // the claim store
	trace   []string
	done    map[string]int
}

func (w *lateWalk) note(format string, args ...any) {
	w.trace = append(w.trace, fmt.Sprintf(format, args...))
}

// send carries a request out now or later, or loses its reply; answered says that
// the node service saw the reply.
func (w *lateWalk) send(name string, do func() error) (answered bool) {
	switch n := w.r.IntN(10); {
	case n < 3:
		w.late = append(w.late, do)
		w.note("%s: late", name)
	case n < 4:
		w.note("%s: reply lost, %v", name, do())
	default:
		err := do()
		w.note("%s: %v", name, err)
		if err == nil {
			w.done[name]++
		}
		return err == nil
	}
	return false
}

func (w *lateWalk) step() {
	h, ctx := w.h, context.Background()
	target := fmt.Sprintf("/pods/%d/mount", w.r.IntN(2))
	switch n := w.r.IntN(100); {
	case n < 15:
		if len(w.late) > 0 {
			i := w.r.IntN(len(w.late))
			do := w.late[i]
			w.late = slices.Delete(w.late, i, i+1)
			w.note("arrives late: %v", do())
			w.done["late"]++
		}
	case n < 25:
		w.note("settle: %v", h.settleNow())
	case n < 29:
		h.start()
		w.note("restart, settle: %v", h.settleNow())
		w.done["restart"]++
	case n < 33:
		w.down = w.r.IntN(3) == 0
		h.memory.SetAvailable(!w.down)
		w.note("claim store down: %v", w.down)
	case n < 60:
		q, s := h.request(boot1), uint64(0)
		if w.send("stage", func() error { r, err := h.Stage(ctx, q); s = r.Stage; return err }) {
			w.mounted = s
		}
	case n < 72:
		st := h.status()
		if len(w.bound) != 0 || st.Stage == nil {
			return
		}
		w.mounted = 0
		w.send("unstage", func() error { return h.Unstage(ctx, ref(boot1, st.Stage.Generation), st.Authority) })
	case n < 88:
		if w.mounted == 0 {
			return
		}
		q, g := h.publish(boot1, w.mounted), uint64(0)
		q.Target = target
		if w.send("publish", func() (err error) { g, err = h.Publish(ctx, q); return err }) {
			w.bound[target] = g
		}
	default:
		st := h.status()
		if st.Stage == nil {
			return
		}
		for _, p := range st.Stage.Publications {
			if p.Target == target {
				delete(w.bound, target)
				q := csirecord.PublishRequest{StageRef: ref(boot1, st.Stage.Generation), Pod: p.Pod, Target: p.Target, Mode: p.Mode, Authority: st.Authority}
				w.send("unpublish", func() error { return h.Unpublish(ctx, q, p.Generation) })
			}
		}
	}
}

func (w *lateWalk) check() string {
	cur, staged := w.h.current()
	w.h.memory.SetAvailable(true)
	claim := w.h.claim()
	w.h.memory.SetAvailable(!w.down)
	if _, serving := w.h.auth.Serving(); serving && (!staged || claim.Stage != cur.Generation) {
		return fmt.Sprintf("serving without the claim: %+v", claim)
	}
	if w.mounted == 0 {
		return ""
	}
	if !staged || cur.Generation != w.mounted || claim.Worker != "r0" || claim.Stage != w.mounted {
		return fmt.Sprintf("stage %d is mounted; record %+v, claim %+v", w.mounted, cur, claim)
	}
	if a := w.h.answer(); a == csihostapi.AnswerRefusing {
		return "the mounted stage is refused"
	}
	for target, g := range w.bound {
		if !slices.ContainsFunc(cur.Publications, func(p csirecord.Publication) bool { return p.Generation == g }) {
			return fmt.Sprintf("publication %d is bound at %s without a record", g, target)
		}
	}
	return ""
}
