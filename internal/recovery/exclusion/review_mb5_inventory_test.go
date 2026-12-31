package exclusion_test

import (
	"strings"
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

// Finding 1, closed by words: A is fenced, and its guest is started again under a grant. No daemon joins there any more, so the next attempt has to stop that launch too
// (next.go). Whoever looks into it honestly sees no daemon that "replicates" the volume, and writes []. Then the stop is refused at each
// try, by the new rule, which says that the configuration of the guest counts. With that written down it goes on.
func TestReviewInventoryAGuestThatCameBackIdle(t *testing.T) {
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
	said := ""
	for range 6 {
		_, err := b.step(c)
		if err == nil {
			t.Fatal("a proof without the second stop")
		}
		said += err.Error() + "\n"
	}
	if !strings.Contains(said, "its configuration counts, also if no daemon runs") {
		t.Fatal(said)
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
