package csihost

import (
	"context"
	"testing"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/csihostapi"
	"git.buetow.org/homelabfs/internal/csirecord"
	"git.buetow.org/homelabfs/internal/vfs"
)

// A claim key that was lost and provisioned again (review 2 of sa5, B2; task yb5).

// otherWorker is r1, whose stages go to the store that stands in for the lost one.
type otherWorker struct {
	t       *testing.T
	records *csirecord.Store
	a       csirecord.Authority
}

func newOtherWorker(t *testing.T, store csirecord.ClaimStore, h *host) *otherWorker {
	t.Helper()
	disk, err := vfs.NewSimulator(vfs.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := csirecord.Create(t.Context(), disk, testCluster, tid(3), "r1"); err != nil {
		t.Fatal(err)
	}
	records, err := csirecord.Open(t.Context(), disk, store, tid(90))
	if err != nil {
		t.Fatal(err)
	}
	return &otherWorker{t, records, csirecord.Authority{Incarnation: tid(90), Epoch: 1, Closure: h.c.Closure}}
}

func (o *otherWorker) stage() uint64 {
	o.t.Helper()
	s, err := o.records.Stage(o.t.Context(), csirecord.StageRequest{Volume: volA, View: testView, Boot: boot2, Mode: csirecord.SingleNodeWriter, Authority: o.a}, o.a)
	if err != nil {
		o.t.Fatal(err)
	}
	return s
}

func (o *otherWorker) unstage(s uint64) {
	o.t.Helper()
	if err := o.records.Unstage(o.t.Context(), ref(boot2, s), o.a, func(context.Context) error { return nil }); err != nil {
		o.t.Fatal(err)
	}
}

// look makes the host read its claim, as a node service's ClaimStatus does, and
// lets the loop pass.
func (h *host) look() {
	h.t.Helper()
	_, _ = h.Claim(h.t.Context(), volA)
	if err := h.settleNow(); err == nil {
		h.t.Fatal("settled without the claim")
	}
}

// TestClaimPassedOn: a free claim whose Highest is at or above the host's own
// stage was another worker's meanwhile. It can never be this stage's again, so the
// guest gets IO at the first look, also after a restart.
func TestClaimPassedOn(t *testing.T) {
	for _, restart := range []bool{false, true} {
		h := newHost(t)
		h.mustSettle()
		s := h.mustStage(boot1)
		again := newClaims(t)
		other := newOtherWorker(t, again, h)
		highest := other.stage()
		other.unstage(highest)
		if highest < s {
			t.Fatal("generations", highest, s)
		}
		h.claims.ClaimStore = again
		if restart {
			h.start()
			h.want("not looked yet", csihostapi.ReasonUnverified, csihostapi.AnswerWaiting)
		}
		h.look()
		h.want("passed on", csihostapi.ReasonUnverified, csihostapi.AnswerRefusing)
		// Losing the store or the key again does not make the guest wait again.
		again.SetAvailable(false)
		h.look()
		h.want("then the store is down", csihostapi.ReasonUnverified, csihostapi.AnswerRefusing)
		h.claims.ClaimStore = csirecord.NewMemoryClaims(testCluster)
		h.look()
		h.want("then the key is gone", csihostapi.ReasonUnverified, csihostapi.AnswerRefusing)
	}
}

// TestClaimSeenHeld: once another worker's claim was seen, its release does not
// bring JUKEBOX back, also if that worker's generations are lower than this host's.
func TestClaimSeenHeld(t *testing.T) {
	h := newHost(t)
	h.mustSettle()
	for range 2 {
		if err := h.unstage(boot1, h.mustStage(boot1)); err != nil {
			t.Fatal(err)
		}
	}
	s := h.mustStage(boot1)
	again := newClaims(t)
	h.claims.ClaimStore = again
	h.look()
	h.want("provisioned again", csihostapi.ReasonUnverified, csihostapi.AnswerWaiting)
	other := newOtherWorker(t, again, h)
	theirs := other.stage()
	if theirs >= s {
		t.Fatal("generations", theirs, s)
	}
	h.look()
	h.want("held", csihostapi.ReasonUnverified, csihostapi.AnswerRefusing)
	other.unstage(theirs)
	h.look()
	h.want("released", csihostapi.ReasonUnverified, csihostapi.AnswerRefusing)
	// Its own claim does not bring it back either, but a later stage is not marked.
	h.claims.ClaimStore = h.memory
	h.look()
	h.want("claim back", csihostapi.ReasonUnverified, csihostapi.AnswerRefusing)
	cur, _ := h.current()
	if err := h.Unstage(t.Context(), ref(boot1, s), cur.Authority); err != nil {
		t.Fatal(err)
	}
	h.mustSettle()
	h.mustStage(boot1)
	h.claims.ClaimStore = csirecord.NewMemoryClaims(testCluster)
	h.look()
	h.want("a later stage", csihostapi.ReasonUnverified, csihostapi.AnswerWaiting)
}

// TestLowFreeClaimWaits: a free claim below the host's own stage is what a claim store
// restored from an older copy shows, too. Nobody else is known to have written, so
// the guest keeps its pages while an operator looks.
func TestLowFreeClaimWaits(t *testing.T) {
	h := newHost(t)
	h.mustSettle()
	if err := h.unstage(boot1, h.mustStage(boot1)); err != nil {
		t.Fatal(err)
	}
	h.mustStage(boot1) // 2
	older := newClaims(t)
	other := newOtherWorker(t, older, h)
	other.unstage(other.stage()) // Highest 1, as before h's second stage
	h.claims.ClaimStore = older
	h.look()
	h.want("low free claim", csihostapi.ReasonUnverified, csihostapi.AnswerWaiting)
}

// TestFirstPublishReadsTheClaim (M1): a first Publish finds out like a repeated one
// that the claim is gone, and then records nothing.
func TestFirstPublishReadsTheClaim(t *testing.T) {
	h := newHost(t)
	h.mustSettle()
	s := h.mustStage(boot1)
	published := func() int { cur, _ := h.current(); return len(cur.Publications) }

	h.memory.SetAvailable(false)
	_, err := h.Publish(t.Context(), h.publish(boot1, s))
	wantErr(t, "store down", err, coord.ErrUnavailable)
	h.want("store down", "", csihostapi.AnswerServing)
	// A request that cannot be recorded is refused as such, without a look.
	_, err = h.Publish(t.Context(), h.publish(boot2, s))
	wantErr(t, "another boot", err, csirecord.ErrOtherBoot)
	h.memory.SetAvailable(true)

	again := newClaims(t)
	newOtherWorker(t, again, h).stage()
	h.claims.ClaimStore = again
	_, err = h.Publish(t.Context(), h.publish(boot1, s))
	wantErr(t, "held elsewhere", err, csirecord.ErrClaimHeld)
	h.want("held elsewhere", csihostapi.ReasonUnverified, csihostapi.AnswerRefusing)
	if n := published(); n != 0 {
		t.Fatal(n, "publications recorded without the claim")
	}
	h.claims.ClaimStore = h.memory
	h.look() // not served again

	h = newHost(t)
	h.mustSettle()
	s = h.mustStage(boot1)
	epoch := h.status().Authority.Epoch
	if _, err := h.Publish(t.Context(), h.publish(boot1, s)); err != nil || published() != 1 || h.status().Authority.Epoch != epoch {
		t.Fatal("a first Publish:", err, published(), h.status().Authority.Epoch, epoch)
	}
}
