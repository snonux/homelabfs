//go:build fc5

// This file needs the code of task fc5: go test -tags fc5 on a merge of both branches.

package csihost

import (
	"testing"

	"git.buetow.org/homelabfs/internal/csihostapi"
)

// TestReview2RefusedDuringTheProof (only with fc5): while boot1 is proved again its claim
// passes on, the stage is marked, and in some cases an operator ends it. The Stage from
// before must not serve, take the claim or unmark anything.
func TestReview2RefusedDuringTheProof(t *testing.T) {
	for _, c := range []struct{ end, settle, vmEnds bool }{{}, {end: true}, {end: true, settle: true}, {vmEnds: true}, {end: true, settle: true, vmEnds: true}} {
		h := newHost(t)
		h.mustSettle()
		s := h.mustStage(boot1)
		q := h.request(boot1)
		again := newClaims(t)
		newOtherWorker(t, again, h).stage()
		h.c.Launches = &slowProof{h.launches, func() {
			h.claims.ClaimStore = again
			h.look()
			if !h.marked() {
				t.Error("no mark")
			}
			h.claims.ClaimStore = h.memory
			if c.vmEnds {
				h.launches.reboot()
				_ = h.settleNow()
			}
			if c.end {
				if err := h.EndRefused(t.Context(), s, true); err != nil {
					t.Error(err)
				}
			}
			if c.settle {
				h.mustSettle()
			}
		}}
		_, err := h.Stage(t.Context(), q)
		if err == nil {
			t.Errorf("%+v: staged", c)
		}
		t.Logf("%+v: %v", c, err)
		if _, serving := h.auth.Serving(); serving || h.status().Answer == csihostapi.AnswerServing {
			t.Errorf("%+v: serves", c)
		}
		cur, ok := h.current()
		if ok == c.end || ok && !h.marked() || c.end && h.claim().Worker != "" {
			t.Errorf("%+v: %+v, claim %+v", c, cur, h.claim())
		}
	}
}
