package exclusion_test

import (
	"testing"

	"git.buetow.org/homelabfs/internal/fencebroker"
	"git.buetow.org/homelabfs/internal/fencebroker/collateral"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/recovery/exclusion/exclusiontest"
)

// FINDING 3 of docs/reviews/REVIEW-mb5-inventory.md, known in part 11 of the takeover spec as "a view that no record names", now met with the broker's
// own inventory: a person writes down a mount in A's guest, as the spec of the inventory asks, and the plan names it. No join record
// names a view, so the request does not either. The first attempt stops A. Each later one waits for good at the recorded stop. Without the mount in the list it goes on.
func TestReviewInventoryShowsAMountThatBlocksTheNextAttempt(t *testing.T) {
	b := newBench(t)
	view, listed := id(77), true
	realInventory(b, func(v *collateral.Inventory) {
		if listed {
			v.Guests[0].Mounts = []string{fsapi.UUID(view).String()}
		}
	})
	planned := b.rig.Planned
	b.rig.Planned = func(g *exclusiontest.Guest) []fencebroker.Role {
		return append(planned(g), fencebroker.Role{Kind: fencebroker.RoleMount, Subject: view})
	}
	b.finish(b.attempt(9))
	b.counts(1, 1, 1)
	b.end(9)
	c := b.attempt(10)
	b.waits(c, 3, waitA, "is in this launch by the present inventory, but not asked for")
	listed = false
	b.finish(c)
	if n := b.rig.Stops(id(nodeA)); n != 1 {
		t.Fatal(n)
	}
}

// FINDING 4. A is fenced, and its guest is started again under a grant. No daemon joins there any more, so the next attempt has to stop that launch too
// (next.go). Whoever looks into it honestly sees no daemon that "replicates" the volume, and writes []. Then the stop is refused at each
// try, by the new rule. It goes on only when the volume is written down by the configuration of the guest, which the text does not say.
func TestReviewInventoryShowsAGuestThatCameBackIdle(t *testing.T) {
	b, idle := newBench(t), false
	realInventory(b, func(v *collateral.Inventory) {
		if idle {
			v.Guests[0].AllOriginVolumes = []string{}
		}
	})
	b.finish(b.attempt(9))
	b.end(9)
	b.rig.Boot(id(nodeA), 40, true)
	idle = true
	c := b.attempt(10)
	for range 6 {
		if _, err := b.step(c); err == nil {
			t.Fatal("a proof without the second stop: cured? then turn this test round")
		}
	}
	if n := b.rig.Stops(id(nodeA)); n != 1 {
		t.Fatal(n)
	}
	idle = false
	b.finish(c)
	if n := b.rig.Stops(id(nodeA)); n != 2 {
		t.Fatal(n)
	}
}
