package daemoncli

import (
	"testing"
	"time"
)

// Four nodes in four VMs (n15, docs/design/Fourth-node.md, slices 2 to 6): D keeps no copy, and its clients write beside those of B and C. C loses its power
// under writes. One command at A gives C up and moves its copy to D, whose guest is stopped for that. D comes back and gets all frames, and C comes back
// without a copy and serves its clients. Then A loses its power, and D, which began without a copy, leads the next takeover with B. C and A come back. Every
// write that a client was told of is there each time.
func TestLabRowFourthNodeThreeVMs(t *testing.T) {
	ofFour(t)
	was := vmFiles
	vmFiles = 6 // six clients write, and with 8 files each the volume is full
	t.Cleanup(func() { vmFiles = was })
	x := newTakeoverVMsWith(t, withVMTakeover, true, func(x *takeoverVMs) { x.spare = 3 })
	x.goesOn(3, 2*vmFiles)
	x.ready()

	t.Log("C loses its power under writes of B, C and D")
	x.gone[2] = true
	x.host("cut", 2)
	time.Sleep(rowLives)
	x.at, x.lost, x.next = 0, 2, 1
	x.until("a plan of A without a block", x.unblocked)
	began := time.Now()
	attempt := x.begins(" --owner-stays --copy-to " + x.configs[3].NodeID)
	x.finishes(attempt, func() {
		x.gone[3] = true // its guest is stopped next
		b, d := len(x.writes(1, "done")), len(x.writes(3, "done"))
		time.Sleep(rowQuiet)
		if n, k := len(x.writes(1, "done"))-b, len(x.writes(3, "done"))-d; n != 0 || k != 0 {
			t.Errorf("behind the stop of A and B %d writes of B's client are confirmed, and %d of D's", n, k)
		}
	})
	x.at, x.next, x.spare = 1, 0, 2
	x.goesOn(1, 2*vmFiles)
	t.Logf("B's clients go on, %v after the command", time.Since(began).Round(time.Second))
	x.holdsAll()

	x.joins(3)
	x.copiesAt(3, 1, 0)
	x.floors(3)
	t.Log("D has the copies")
	x.joins(2)
	x.goesOn(2, 2*vmFiles)
	x.copiesAt(3, 2)
	t.Log("C serves its clients without a copy, and D has what they wrote")
	x.goesOn(1, vmFiles)
	x.holdsAll()

	x.at, x.lost, x.next = 3, 0, 1
	x.until("a plan of D without a block", x.unblocked)
	t.Log("A loses its power")
	x.gone[0] = true
	x.host("cut", 0)
	x.takesOver(func() { x.gone[2] = true })

	x.joins(2)
	x.goesOn(2, 2*vmFiles)
	x.comesBack(0)
	x.goesOn(3, vmFiles)
	x.holdsAll()
}
