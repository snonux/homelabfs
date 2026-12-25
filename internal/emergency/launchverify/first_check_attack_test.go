package launchverify_test

import (
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/emergency/launchverify"
	"git.buetow.org/homelabfs/internal/fencebroker"
	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// Finding L1 of the review of mb5-k1k2 (REVIEW-mb5-authorizer.md, sixth part), closed: this package asks the
// first check of the broker, so both refuse a proof when the end of the old launch was seen after a
// later launch was granted (K2).
func TestLaunchEvidenceRefusesAnEndSeenAfterAGrant(t *testing.T) {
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
	if err := w.broker.Current(rid(vm), old, g); !errors.Is(err, fencebroker.ErrHistory) {
		t.Fatalf("the first check of the broker: %v", err)
	}
	if err := w.check(); !errors.Is(err, launchverify.ErrRefused) || !errors.Is(err, fencebroker.ErrHistory) {
		t.Errorf("%v", err)
	}
}
