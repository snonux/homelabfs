package fencebroker

import (
	"context"
	"errors"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/fencebroker/codec"
)

// Attacks of the review of mb5-authorizer (REVIEW-mb5-authorizer.md).

// freshLaunch is a later, never revoked launch of the VM of oldLaunch(0).
func freshLaunch() codec.NodeLaunch {
	return codec.NodeLaunch{Node: uid(0x20), Incarnation: uid(0xe0), Launch: uid(0xe8)}
}

// killed is a broker killed after the request (and with 2 the first state) was
// written, and a new one that the inventory refuses.
func killed(t *testing.T, writes int, raw []byte) *rig {
	t.Helper()
	r := newRig(t)
	r.store.CrashAfter(writes)
	if _, err := r.b.Submit(t.Context(), raw); !errors.Is(err, ErrCrashed) {
		t.Fatal(err)
	}
	r.exec.inventoryErr = errGone
	r.restart()
	return r
}

// Finding D1, closed: a request that was refused each time ends UNKNOWN after its 120 s
// without a tombstone. The guest nobody was allowed to stop can start again, and another
// request can be accepted.
func TestARefusedRequestRevokesNothing(t *testing.T) {
	t.Parallel()
	raw := encode(t, request(t, 0, 1))
	for _, writes := range []int{1, 2, 3} {
		r := killed(t, writes, raw)
		for range 2 {
			if _, err := r.b.Submit(t.Context(), raw); !errors.Is(err, ErrCollateral) {
				t.Fatalf("%d writes: %v", writes, err)
			}
		}
		if _, err := r.store.Get(guardPath(uid(0x10))); !errors.Is(err, ErrNotFound) {
			t.Fatalf("%d writes: revoked before the end: %v", writes, err)
		}
		r.clock.Advance(TotalBudget)
		if res, err := r.b.Submit(t.Context(), raw); err != nil || res.Outcome != Unknown || r.exec.stopCalls != 0 {
			t.Fatalf("%d writes: %+v %v, %d stops", writes, res, err, r.exec.stopCalls)
		}
		for _, l := range []codec.NodeLaunch{oldLaunch(0), freshLaunch()} {
			if err := r.b.CheckLaunch(uid(0x10), l); err != nil {
				t.Errorf("%d writes: launch %v: %v", writes, l.Launch, err)
			}
		}
		if _, err := r.store.Get(guardPath(uid(0x10))); !errors.Is(err, ErrNotFound) {
			t.Errorf("%d writes: a tombstone: %v", writes, err)
		}
		r.exec.inventoryErr = nil
		if res, err := r.b.Submit(t.Context(), encode(t, request(t, 0, 2))); err != nil || res.Outcome != Completed {
			t.Errorf("%d writes: a new request: %+v %v", writes, res, err)
		}
	}
}

// Remark D3, as the runbook says it: an operation that was refused stays open until the
// same bytes come again under the same plan. Until then no launch of the guest and no
// other request is possible, however long ago the 120 s ended. Then it always ends.
func TestARefusedOperationBlocksUntilTheSameRequestComes(t *testing.T) {
	t.Parallel()
	raw := encode(t, request(t, 0, 1))
	r := killed(t, 1, raw)
	if _, err := r.b.Submit(t.Context(), raw); !errors.Is(err, ErrCollateral) {
		t.Fatal(err)
	}
	r.exec.inventoryErr = nil
	r.clock.Advance(1000 * TotalBudget)
	if err := r.b.CheckLaunch(uid(0x10), freshLaunch()); !errors.Is(err, ErrInhibited) {
		t.Errorf("launch: %v", err)
	}
	if _, err := r.b.Submit(t.Context(), encode(t, request(t, 0, 2))); !errors.Is(err, ErrConflict) {
		t.Errorf("another request: %v", err)
	}
	cfg := r.config()
	cfg.Plans[0].Run = uid(0x7a)
	other, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := other.Submit(t.Context(), raw); !errors.Is(err, ErrBinding) {
		t.Errorf("under another plan: %v", err)
	}
	// The plan and the bytes together are the way out.
	if res, err := r.b.Submit(t.Context(), raw); err != nil || res.Outcome != Unknown {
		t.Errorf("%+v %v", res, err)
	}
	if res, err := r.b.Submit(t.Context(), encode(t, request(t, 0, 3))); err != nil || res.Outcome != Completed {
		t.Errorf("a new request afterwards: %v %v", res.Outcome, err)
	}
}

// An inventory that says yes and no in turn, and a broker killed at every write in
// between: a stop never goes out unless the look directly before it said yes, there
// are never more than three, and the operation ends.
func TestAnInventoryThatFlipsNeverStopsAfterANo(t *testing.T) {
	t.Parallel()
	raw := encode(t, request(t, 0, 1))
	for pattern := range 64 { // the answers of six looks, then again
		for _, writes := range []int{0, 1, 2, 3, 5, 8} { // kill every so many writes
			r := newRig(t)
			r.exec.exitAfter, r.exec.failStop = -1, 9
			look, said, stops := 0, true, 0
			check := func() { // called before each look and at the end
				if r.exec.stopCalls > stops && !said {
					t.Errorf("pattern %06b, %d writes: a stop after a no", pattern, writes)
				}
				stops = r.exec.stopCalls
			}
			r.exec.onLook = func() {
				check()
				said = pattern>>(look%6)&1 == 0
				look++
				if r.exec.inventoryErr = nil; !said {
					r.exec.inventoryErr = errGone
				}
			}
			ended := false
			for range 400 {
				if writes > 0 {
					r.store.CrashAfter(writes)
				}
				res, err := r.b.Submit(t.Context(), raw)
				check()
				if err == nil && res.Outcome == Unknown {
					ended = true
					break
				} else if err == nil {
					t.Fatalf("pattern %06b, %d writes: %+v without an exit", pattern, writes, res)
				}
				r.restart()
				r.clock.Advance(TotalBudget / 100)
			}
			if r.exec.stopCalls > Attempts || !ended && pattern != 63 && writes > 3 {
				t.Errorf("pattern %06b, %d writes: %d stops, ended %v", pattern, writes, r.exec.stopCalls, ended)
			}
		}
	}
}

// ends is a guest that goes down by itself at the given call, whatever was sent.
func (r *rig) ends() {
	r.exec.vm(uid(0x10)).running = false
}

// A guest that ends by itself between the look and the signal, or after a refused
// look, gives a proof only if an attempt was counted and the look before the proof says
// yes: the exit itself is true then.
func TestAGuestThatEndsByItself(t *testing.T) {
	t.Parallel()
	raw := encode(t, request(t, 0, 1))
	guarded := func(r *rig) bool { _, err := r.store.Get(guardPath(uid(0x10))); return err == nil }
	for name, c := range map[string]struct {
		onLook func(*rig)
		want   Outcome
		stops  int
	}{
		"while it is allowed": {func(r *rig) {
			if guarded(r) {
				r.ends()
			}
		}, Completed, 1},
		"while the first stop is refused": {func(r *rig) {
			if guarded(r) {
				r.ends()
				r.exec.inventoryErr = errGone
			}
		}, 0, 0},
	} {
		r := newRig(t)
		r.exec.exitAfter = -1
		r.exec.onLook = func() { c.onLook(r) }
		res, err := r.b.Submit(t.Context(), raw)
		if (err == nil) != (c.want != 0) || res.Outcome != c.want || r.exec.stopCalls != c.stops {
			t.Errorf("%s: %+v %v, %d stops", name, res, err, r.exec.stopCalls)
		}
		if c.want == 0 {
			r.clock.Advance(TotalBudget)
			if res, err := r.b.Submit(t.Context(), raw); err != nil || res.Outcome != Unknown || res.Attestation != nil {
				t.Errorf("%s: at the end %+v %v", name, res, err)
			}
		}
	}
	// Killed after the attempt was counted and before it was sent; then every look
	// refuses and the guest ends: no proof (D2). If the looks say yes again: COMPLETED with
	// no stop sent.
	for _, refuse := range []error{errGone, nil} {
		countedNotSent(t, raw, refuse)
	}
}

func countedNotSent(t *testing.T, raw []byte, refuse error) {
	t.Helper()
	want := Completed
	if refuse != nil {
		want = Unknown
	}
	var r *rig
	for writes := 1; ; writes++ {
		r = newRig(t)
		r.store.CrashAfter(writes)
		if _, err := r.b.Submit(t.Context(), raw); !errors.Is(err, ErrCrashed) {
			t.Fatal(err)
		}
		if ops, err := readOperations(r.store); err == nil && ops[0].state.Attempts == 1 {
			break
		}
	}
	r.exec.inventoryErr = refuse
	r.ends()
	r.restart()
	if res, err := r.b.Submit(t.Context(), raw); err != nil || res.Outcome != want || r.exec.stopCalls != 0 {
		t.Errorf("counted, not sent: %+v %v, %d stops", res, err, r.exec.stopCalls)
	}
}

// The end of the context at any look leaves an operation that goes on later: nothing
// is refused, and at most three stops are sent in all.
func TestACancelledLookGoesOn(t *testing.T) {
	t.Parallel()
	raw := encode(t, request(t, 0, 1))
	for at := 2; at <= 4; at++ {
		r := newRig(t)
		r.exec.exitAfter, r.exec.failStop = 0, 2
		ctx, cancel := context.WithCancel(t.Context())
		look := 0
		r.exec.onLook = func() {
			r.exec.inventoryErr = nil
			if look++; look == at {
				cancel()
				r.exec.inventoryErr = context.Canceled
			}
		}
		if _, err := r.b.Submit(ctx, raw); !errors.Is(err, context.Canceled) {
			t.Errorf("look %d: %v", at, err)
		}
		cancel()
		res, err := r.b.Submit(t.Context(), raw)
		if err != nil || res.Outcome != Completed || r.exec.stopCalls > Attempts || slices.Contains(r.audit(), EventRefused) {
			t.Errorf("look %d: %+v %v, %d stops, %v", at, res, err, r.exec.stopCalls, r.audit())
		}
	}
}
