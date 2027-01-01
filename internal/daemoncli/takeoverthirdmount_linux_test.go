//go:build linux

package daemoncli

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// Clients write at all three nodes (docs/design/Lab-mount-without-C.md), and C is gone for good within a write, so nobody writes any more. The command at
// A gives C up (docs/spec/Takeover/25-a-third-node-given-up.md). The mounts at A and B go on by themselves, each call is done once, and beside
// transactions each move too. Then C comes back with its copies, and clients still write.
func TestMountsAtAAndBGoOnWithoutC(t *testing.T) {
	for name, txns := range map[string]bool{"plain": false, "runs": true} {
		t.Run(name, func(t *testing.T) {
			l := &partnerLab{}
			var x *txnLab
			if txns {
				x = newTxnMountLab(t, false, &atomic.Bool{}, &atomic.Bool{}, l.steps())
				l.wholeLab = x.wholeLab
			} else {
				l = newPartnerLab(t, true)
			}
			l.losesC()
			atA, atB, atC, kept := l.mountAt(0, "a"), l.mountAt(1, "b"), l.mountAt(2, "c"), l.mountAt(2, "kept")
			kept.makes("moved0", "of C")
			l.bindsTo(2) // the calls of A's clients go to the node that will be gone
			stop := make(chan struct{})
			var all, ofC sync.WaitGroup
			t.Cleanup(ofC.Wait) // its calls wait for C until the test is over
			goOn(&all, stop, atA, atB)
			goOn(&ofC, stop, atC)
			l.p.await("changes", more(3, atA, atB, atC))
			for try := 0; ; try++ {
				l.nets[2].off.Store(true)
				l.nets[2].now()
				time.Sleep(time.Second)
				a, b := atA.count(), atB.count()
				time.Sleep(3 * time.Second)
				if atA.count() == a && atB.count() == b {
					break
				}
				if try == 12 {
					t.Fatal("C never held the slot")
				}
				l.nets[2].off.Store(false)
				l.p.await("changes with C back", more(1, atA, atB, atC))
			}
			l.stopOne(2)
			t.Log(l.serves[0].node.Replication().SlotWait())
			second := l.givesCUp()
			l.p.await("changes of the clients at A and B", more(5, atA, atB))
			if at := l.goesTo(); at != 1 {
				t.Errorf("the calls of A's clients go to node %d", at)
			}
			moved := "moved0"
			if txns {
				x.x.register()
				for n := 1; n < 4; n++ {
					x.moves(moved, "moved"+itoa(n))
					moved = "moved" + itoa(n)
				}
			}
			l.comesBackTo(2, second)
			l.p.await("changes with the copies of C", more(3, atA, atB))
			close(stop)
			all.Wait()
			l.inDoubt(13, atA, atB) // one for each time that C was cut off
			for _, c := range []*mountClient{atA, atB} {
				atA.has(c.files)
				atB.has(c.files)
			}
			atB.has(map[string]string{moved: "of C"})
			for _, m := range []int{0, 1} {
				if state, why := l.says(m); state != "SERVING" {
					t.Errorf("daemon %d says %s, %s", m, state, why)
				}
			}
		})
	}
}
