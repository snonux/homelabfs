package launchverify_test

import (
	"testing"

	"git.buetow.org/homelabfs/internal/fencebroker"
	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// Finding L1 of the review of mb5-k1k2 (REVIEW-mb5-authorizer.md, sixth part): this package compares the
// guard itself and never asks GuardState. So it accepts a proof that the first check of the
// broker refuses: the end of the old launch was seen after a later launch was granted (K2). When this
// fails the gap is closed: turn it round.
func TestKnownGapLaunchEvidenceTakesAnEndSeenAfterAGrant(t *testing.T) {
	t.Parallel()
	const vm = 0x11
	var old codec.NodeLaunch
	w := newWorld(t, func(c *worldConfig) {
		c.before = func(w *world, r codec.Request) {
			if r.Target.VM != rid(vm) {
				return
			}
			old = r.Target.Launch
			r.Target.Launch.Incarnation, r.Target.Launch.Launch, r.Nonce = rid(0x90), rid(0x91), hash(0x92)
			raw, err := codec.EncodeRequest(r)
			if err != nil {
				t.Fatal(err)
			}
			if res, err := w.broker.Submit(t.Context(), raw); err != nil || res.Outcome != fencebroker.Completed {
				t.Fatalf("%v %v", res.Outcome, err)
			}
			later := codec.NodeLaunch{Node: old.Node, Incarnation: rid(0x93), Launch: rid(0x94)}
			if err := w.broker.AuthorizeRecoveryLaunch(t.Context(), rid(vm), later, record.Artifact{Kind: 6, ID: rid(0x95), Length: 1, SHA256: hash(0x96)}); err != nil {
				t.Fatal(err)
			}
		}
	})
	g, err := fencebroker.ReadGuard(w.store, rid(vm), old)
	if err != nil {
		t.Fatal(err)
	}
	if err := w.broker.Current(rid(vm), old, g); err == nil {
		t.Fatal("the first check of the broker takes it")
	}
	if err := w.check(); err != nil {
		t.Errorf("%v: the gap is closed", err)
	}
}
