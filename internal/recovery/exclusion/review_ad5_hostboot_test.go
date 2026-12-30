package exclusion_test

// Review of host-boot-succession (docs/reviews/REVIEW-ad5-hostboot.md).

import (
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/recovery/fence"
)

// Finding 1, what it leads to. A's guest came up in the new boot by the permit that the power cut left: no guard, no record, and the file of
// the guest launch is the one of the boot before. Its new daemon joins with that launch, and C3 has the proof that this one is over while
// it runs. Nobody stopped it.
func TestReviewHostBootShowsALivingDaemonThatC3CallsOver(t *testing.T) {
	b := newBench(t)
	old := target(b, nodeA)
	b.dark()
	newA := launch(nodeA, 42)
	a := b.rig.Guest(id(nodeA))
	a.Running, a.Unseen = true, false // "vm start" beside the guard
	b.joins(newA, old)
	b.wrote = append(b.wrote, newA)
	c := b.coldly(b.attempt(9, daemonB, daemonC, newA))
	b.finish(c)
	if _, err := b.again(c); err != nil {
		t.Fatal("finding 1 is cured, turn this round:", err)
	}
	if !a.Running || b.rig.Stops(id(nodeA)) != 0 {
		t.Fatal("it was stopped")
	}
	_, proofs, err := b.exc.Proofs(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(proofs, func(p fence.Attestation) bool { return p.Launch == newA }) {
		t.Fatal("finding 1 is cured, turn this round: no proof about the daemon that runs")
	}
}
