package collateral

import (
	"errors"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fencebroker"
	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// Finding F1 of the review of f8b768ec, closed: the look before the proof refused, the guest is
// down. The broker grants no recovery launch, because no request about the ended
// launch would be accepted after it. The right document and a new request bring the proof;
// then, or once a person gave it up, the launch is granted.
func TestARecoveryLaunchDoesNotLoseTheProof(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.second(func(g string) string { return g })
	good := string(must(r.source.read(r.inventory)))
	once, at := true, &later{}
	h := &corrected{exitAt: 1, correct: func() {
		if once {
			r.put(r.inventory, strings.Replace(good, `"complete":true`, `"complete":false`, 1))
		}
		once = false
	}}
	b, err := fencebroker.New(fencebroker.Config{Profile: fencebroker.ProfileNative, Store: r.store(), Executor: h, Collateral: r.source, Authorizer: h, Clock: at,
		Key: r.key, HostBoot: uid(0x82), Boot: uid(0x83), Plans: []fencebroker.Plan{{Run: uid(run), Recovery: uid(recovery), Form: codec.Form1, PlanSHA256: record.Hash{9},
			Targets: []fencebroker.PlanTarget{{VM: uid(vm), Collateral: want()}}}}})
	if err != nil {
		t.Fatal(err)
	}
	if res, err := submitTwice(t, b, at, r.request()); err != nil || res.Outcome != fencebroker.Unknown || h.stops != 1 {
		t.Fatalf("%v %v", res.Outcome, err)
	}
	fresh := codec.NodeLaunch{Node: uid(node), Incarnation: uid(0xe0), Launch: uid(0xe8)}
	grant := func() error {
		return b.AuthorizeRecoveryLaunch(t.Context(), uid(vm), fresh, record.Artifact{Kind: 6, ID: uid(0xe1), Length: 1, SHA256: record.Hash{1}})
	}
	if err := grant(); !errors.Is(err, fencebroker.ErrUnproven) {
		t.Fatalf("granted while the proof is missing: %v", err)
	}
	r.put(r.inventory, good)
	r.req.Nonce = record.Hash{0x77}
	if res, err := b.Submit(t.Context(), r.request()); err != nil || res.Outcome != fencebroker.Completed || h.stops != 2 {
		t.Fatalf("the right document and a new request: %v %v, %d stops", res.Outcome, err, h.stops)
	}
	if err := grant(); err != nil {
		t.Fatal(err)
	}
	// What the refusal prevented: the document of the new launch brings no proof about the old one.
	r.put(r.inventory, strings.NewReplacer(text(uid(incarnation)), text(fresh.Incarnation), text(uid(launch)), text(fresh.Launch)).Replace(good))
	r.req.Nonce = record.Hash{0x78}
	if _, err := b.Submit(t.Context(), r.request()); !errors.Is(err, fencebroker.ErrCollateral) || !strings.Contains(err.Error(), "in another launch") {
		t.Error(err)
	}
}
