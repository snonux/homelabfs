package daemoncli

import (
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fencebroker/codec"
)

// D01 and F05, for the third node of a volume that decides transactions (hb5, docs/spec/Takeover/25-a-third-node-given-up.md). The disk of C fails
// within a write of its own: its pool stands still, its daemon hangs, and every write of every node waits. One command at A, with --owner-stays, gives C
// up. The broker cannot stop a guest that hangs, so somebody
// switches it off at its host. A and B run on in their launches, the clients of B go on, and each transaction keeps its answer. C comes back on a new disk, with a third copy of
// all. Then A loses its power, and C leads the takeover from that disk.
func TestLabRowThirdGivenUpThreeVMs(t *testing.T) {
	s := &vmSnapshots{}
	x := newDiskVMsWith(t, true, withVMTransactions, func(x *takeoverVMs) func(int) {
		s.labVMs = x.labVMs
		return s.datasets
	})
	asks := newVMAsks(x)
	asks.goesOn(0, 3)
	for try := 1; ; try++ { // whether the disk goes while C has its slot is a matter of the moment
		x.breaks(2)
		time.Sleep(rowLives)
		before := x.confirmed(1)
		time.Sleep(rowQuiet)
		if n := x.confirmed(1) - before; n == 0 {
			break
		}
		if try == 8 {
			t.Fatal("the disk of C never failed within a write")
		}
		x.mends(2)
		x.goesOn(1, vmFiles)
		x.rowsGoOn(2, 3)
	}
	t.Logf("the disk of C failed within a write, and B's clients wait. C's have no answer to %v", x.rowsOpen(2))
	was := [2]codec.Target{x.guestOf(0), x.guestOf(1)}
	asks.begins(0)

	x.at, x.lost, x.next, x.gone[2] = 0, 2, 1, true
	x.until("a plan of A without a block", x.unblocked)
	began := time.Now()
	attempt := x.begins(" --owner-stays")
	x.hangs = func() { // it does not follow the power button, as its kernel waits for the disk
		t.Logf("the broker could not stop the guest of C in %v, and somebody switches it off", time.Since(began).Round(time.Second))
		x.host("cut", 2)
	}
	x.finishes(attempt, func() { x.quiet("A and B are stopped", 1) })
	x.hangs = nil
	asks.goesOnBehind(3)
	asks.again(0)
	asks.shows(1)
	x.at, x.next = 1, 0
	x.goesOn(1, 2*vmFiles)
	x.rowsGoOn(1, 5)
	t.Logf("B's clients go on, %v after the command", time.Since(began).Round(time.Second))
	x.holdsAll()
	x.rowsShow(1, "bc")
	if is := [2]codec.Target{x.guestOf(0), x.guestOf(1)}; is != was || x.again[0] != 0 || x.again[1] != 0 {
		t.Errorf("A or B was started again: %v, %v", was, is)
	}

	x.backOnANewDisk(s, 2, 4)
	x.on(2, nil, "touch "+x.client(2)+"/rows")
	x.goesOn(1, 2*vmFiles)
	x.rowsGoOn(1, 5)
	asks.goesOn(0, 3)
	x.at, x.lost, x.next = 2, 0, 1
	x.until("a plan of C without a block", x.unblocked)
	x.gone[0] = true
	x.host("cut", 0)
	t.Logf("A has lost its power. B's clients have no answer to %v", x.rowsOpen(1))
	x.takesOver(nil)
	asks.again(1)
	asks.goesOn(1, 3)
	x.rowsGoOn(2, 5)
	x.rowsShow(2, "bc"+x.letter(2))
	asks.shows(2)
}

// guestOf says in which launch of its guest node m runs.
func (x *takeoverVMs) guestOf(m int) codec.Target {
	x.t.Helper()
	target, err := x.fences.Target(x.names[m])
	if err != nil {
		x.t.Fatal(err)
	}
	return target
}
