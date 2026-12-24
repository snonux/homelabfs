package fencebroker

import (
	"context"
	"crypto/sha256"
	"errors"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fencebroker/codec"
)

var errGone = errors.New("the inventory is gone")

// signalled returns the audit records of the stops that were sent.
func (r *rig) signalled() (out []AuditRecord) {
	r.t.Helper()
	recs, err := r.b.Audit()
	if err != nil {
		r.t.Fatal(err)
	}
	for _, a := range recs {
		if a.Event == EventStopSignalled {
			out = append(out, a)
		}
	}
	return out
}

// At every write at which the broker can be killed: the next one looks again, and
// while nothing was signalled no stop goes out against the inventory or the
// Authorizer. After the total budget the operation still ends, UNKNOWN.
func TestAfterAKillNothingIsStoppedWithoutALook(t *testing.T) {
	t.Parallel()
	raw := encode(t, request(t, 0, 1))
	for name, refuse := range map[string]func(*rig){
		"inventory":  func(r *rig) { r.exec.inventoryErr = errGone },
		"authorizer": func(r *rig) { r.auth.err = errGone },
	} {
		for writes := 1; ; writes++ {
			r := newRig(t)
			r.exec.exitAfter = 0
			r.store.CrashAfter(writes)
			_, err := r.b.Submit(t.Context(), raw)
			if !errors.Is(err, ErrCrashed) {
				t.Fatalf("%s: %d writes: %v", name, writes, err)
			}
			if r.exec.stopCalls > 0 {
				break
			}
			refuse(r)
			r.restart()
			counted := false // the attempt was counted, its stop may have been sent
			if st, err := readState(r.store, sha256.Sum256(raw)); err == nil {
				counted = st.Attempts > 0
			}
			_, before := r.store.Get(guardPath(uid(0x10)))
			for range 2 {
				res, err := r.b.Submit(t.Context(), raw)
				if !counted && (!errors.Is(err, ErrCollateral) && !errors.Is(err, ErrBinding) || res.Outcome != 0) || counted && (err != nil || res.Outcome != Unknown) {
					t.Errorf("%s: %d writes: %+v %v", name, writes, res, err)
				}
			}
			if _, after := r.store.Get(guardPath(uid(0x10))); (before == nil) != (after == nil) {
				t.Errorf("%s: %d writes: the refused launch was revoked: %v", name, writes, after)
			}
			r.clock.Advance(TotalBudget)
			if res, err := r.b.Submit(t.Context(), raw); err != nil || res.Outcome != Unknown || r.exec.stopCalls != 0 {
				t.Errorf("%s: %d writes, at the end: %+v %v, %d stops", name, writes, res, err, r.exec.stopCalls)
			}
		}
	}
}

// Each stop has a look of its own. A refused later one sends no more, but what the
// first did is still observed. The proof needs a look too.
func TestEachStopIsLookedAt(t *testing.T) {
	t.Parallel()
	raw := encode(t, request(t, 0, 1))
	for name, c := range map[string]struct {
		exitAfter int
		want      Outcome
	}{"the first stop worked, no proof": {3, Unknown}, "it did not": {-1, Unknown}} {
		r := newRig(t)
		r.exec.exitAfter, r.exec.loseStopReply = c.exitAfter, 1
		r.exec.onLook = func() {
			if r.exec.stopCalls == 1 {
				r.exec.inventoryErr = errGone
			}
		}
		res, err := r.b.Submit(t.Context(), raw)
		if err != nil || res.Outcome != c.want || r.exec.stopCalls != 1 || c.exitAfter > 0 != strings.Contains(res.Reason, "the guest ended") {
			t.Errorf("%s: %+v %v, %d stops", name, res, err, r.exec.stopCalls)
		}
	}
	r := newRig(t)
	r.exec.exitAfter, r.exec.failStop = 0, 2
	looks := 0
	r.exec.onLook = func() { looks++ }
	if res, err := r.b.Submit(t.Context(), raw); err != nil || res.Outcome != Completed || r.exec.stopCalls != 3 || looks != 6 {
		t.Errorf("%+v %v, %d stops, %d looks", res, err, r.exec.stopCalls, looks)
	}
	for _, a := range r.signalled() {
		if a.Detail != "inventory authorization" {
			t.Errorf("attempt %d: evidence %q", a.Attempts, a.Detail)
		}
	}
}

// The end of the context is no refusal, and a look that takes the rest of the budget
// sends nothing.
func TestALookThatIsCutOrLate(t *testing.T) {
	t.Parallel()
	raw := encode(t, request(t, 0, 1))
	r := newRig(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	r.exec.onLook = func() {
		if _, err := r.store.Get(guardPath(uid(0x10))); err == nil {
			cancel()
			r.exec.inventoryErr = ctx.Err()
		}
	}
	if _, err := r.b.Submit(ctx, raw); !errors.Is(err, context.Canceled) || errors.Is(err, ErrCollateral) || r.exec.stopCalls != 0 {
		t.Errorf("cut: %v, %d stops", err, r.exec.stopCalls)
	}
	for _, ev := range r.audit() {
		if ev == EventRefused {
			t.Error("cut: audited as refused")
		}
	}
	r = newRig(t)
	r.exec.onLook = func() {
		if _, err := r.store.Get(guardPath(uid(0x10))); err == nil {
			r.clock.Advance(TotalBudget + time.Second)
		}
	}
	if res, err := r.b.Submit(t.Context(), raw); err != nil || res.Outcome != Unknown || r.exec.stopCalls != 0 {
		t.Errorf("late: %+v %v, %d stops", res, err, r.exec.stopCalls)
	}
}

// evidence is a Collateral and Authorizer with this evidence.
type evidence struct {
	*fakeExecutor
	inventory, authorization string
}

func (e evidence) Roles(ctx context.Context, a codec.Allowlist, t codec.EnrolledTarget, q codec.Request) (Found, error) {
	f, err := e.fakeExecutor.Roles(ctx, a, t, q)
	f.Evidence = e.inventory
	return f, err
}
func (e evidence) Authorize(context.Context, codec.Request) (string, error) {
	return e.authorization, nil
}

// A yes that names no document, or one that the record cannot hold whole, is none.
func TestAStopNeedsEvidence(t *testing.T) {
	t.Parallel()
	raw := encode(t, request(t, 0, 1))
	long := strings.Repeat("x", 128)
	for name, c := range map[string]struct {
		inventory, authorization string
		ok                       bool
	}{"both": {"i", "a", true}, "no inventory": {"", "a", false}, "no authorization": {"i", "", false}, "as long as may be": {long, long[1:], true}, "too long": {long, long, false}} {
		r := newRig(t)
		r.exec.exitAfter = 0
		cfg := r.config()
		e := evidence{r.exec, c.inventory, c.authorization}
		cfg.Collateral, cfg.Authorizer = e, e
		b, err := New(cfg)
		if err != nil {
			t.Fatal(err)
		}
		_, err = b.Submit(t.Context(), raw)
		if c.ok != (err == nil) || c.ok != (r.exec.stopCalls == 1) {
			t.Errorf("%s: %v, %d stops", name, err, r.exec.stopCalls)
		}
		if s := r.signalled(); c.ok && (len(s) != 1 || s[0].Detail != c.inventory+" "+c.authorization) {
			t.Errorf("%s: %+v", name, s)
		}
	}
}
