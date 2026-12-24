package collateral

import (
	"errors"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fencebroker"
	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// Finding F1 of the review of f8b768ec: the look before the proof refused, the guest is down.
// The broker then grants a recovery launch without a word. From then on no request about the
// ended launch is accepted, whatever it says, and there is no recorded stop either: the
// proof is lost for good. When this fails the gap is closed: turn it round.
func TestKnownGapARecoveryLaunchLosesTheProofForGood(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.second(func(g string) string { return g })
	good := string(must(r.source.read(r.inventory)))
	h := &corrected{exitAt: 1, correct: func() { r.put(r.inventory, strings.Replace(good, `"complete":true`, `"complete":false`, 1)) }}
	b, err := fencebroker.New(fencebroker.Config{Profile: fencebroker.ProfileNative, Store: r.store(), Executor: h, Collateral: r.source, Authorizer: h, Clock: clock{},
		Key: r.key, HostBoot: uid(0x82), Boot: uid(0x83), Plans: []fencebroker.Plan{{Run: uid(run), Recovery: uid(recovery), Form: codec.Form1, PlanSHA256: record.Hash{9},
			Targets: []fencebroker.PlanTarget{{VM: uid(vm), Collateral: want()}}}}})
	if err != nil {
		t.Fatal(err)
	}
	if res, err := b.Submit(t.Context(), r.request()); err != nil || res.Outcome != fencebroker.Unknown || h.stops != 1 {
		t.Fatalf("%v %v", res.Outcome, err)
	}
	fresh := codec.NodeLaunch{Node: uid(node), Incarnation: uid(0xe0), Launch: uid(0xe8)}
	if err := b.AuthorizeRecoveryLaunch(t.Context(), uid(vm), fresh, record.Artifact{Kind: 6, ID: uid(0xe1), Length: 1, SHA256: record.Hash{1}}); err != nil {
		t.Fatalf("%v: the gap is closed", err)
	}
	// The guest runs again, and the document says what is true.
	r.put(r.inventory, strings.NewReplacer(text(uid(incarnation)), text(fresh.Incarnation), text(uid(launch)), text(fresh.Launch)).Replace(good))
	r.req.Nonce = record.Hash{0x77}
	if _, err := b.Submit(t.Context(), r.request()); !errors.Is(err, fencebroker.ErrCollateral) || !strings.Contains(err.Error(), "in another launch") {
		t.Errorf("%v: the gap is closed", err)
	}
}
