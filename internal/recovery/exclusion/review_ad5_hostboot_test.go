package exclusion_test

// Review of host-boot-succession (docs/reviews/REVIEW-ad5-hostboot.md).

import (
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/recovery/fence"
)

// Finding 1, what it led to. A's guest came up in the new boot by the permit that the power cut left: no guard, no record, and the file of
// the guest launch is the one of the boot before. Its new daemon joins with that launch. C3 waits for a person, by the name of the node, and has
// no proof about the daemon that lives. Once the guest is down and the permit gone, the restart proves the end as ever.
func TestReviewHostBootALivingDaemonIsNotOver(t *testing.T) {
	b := newBench(t)
	old := target(b, nodeA)
	b.dark()
	newA := launch(nodeA, 42)
	a := b.rig.Guest(id(nodeA))
	a.Running, a.Unseen, a.Permit = true, false, true // "vm start" beside the guard
	b.joins(newA, old)
	b.wrote = append(b.wrote, newA)
	c := b.coldly(b.attempt(9, daemonB, daemonC, newA))
	b.waits(c, 2, waitA, "a permit of the launch guard")
	a.Permit = false // somebody took it away, and the guest runs on
	b.waits(c, 2, waitA, "went round the launch guard")
	if _, proofs, err := b.exc.Proofs(t.Context(), c); err != nil || slices.ContainsFunc(proofs, func(p fence.Attestation) bool { return p.Launch == newA }) {
		t.Fatal("a proof about the daemon that runs:", err)
	}
	if b.rig.Stops(id(nodeA)) != 0 {
		t.Fatal("it was stopped with nobody's word")
	}
	a.Running = false
	b.finish(c)
}
