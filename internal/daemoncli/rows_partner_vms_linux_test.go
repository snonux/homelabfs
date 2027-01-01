package daemoncli

import (
	"slices"
	"testing"
	"time"
)

// F05, the replacement of a partner, and the half of R03 in which A stays the owner: B loses its power in the middle of its clients'
// writes, and A and C are healthy. One command at A, with --owner-stays, makes C the partner of an A that runs on in the launch that it
// always had: its daemon and its guest are not started again, and no client at C is either. From the wait for a person on nothing is
// confirmed, and at the end C has every call that was confirmed, also those of B's clients; the ones without an answer count once or not at all.
//
// Then B comes back as the node that keeps copies, and A loses its power: B takes over with C, and has all of it. So the volume bears the
// loss of its owner again, which it did not while B was gone.
func TestLabRowNewPartnerThreeVMs(t *testing.T) { rowNewPartner(newRowVMs(t), nil) }

// rowNewPartner is that row. asks is nil for a volume without transactions.
func rowNewPartner(x *takeoverVMs, asks *vmAsks) {
	t := x.t
	was, err := x.fences.Target(x.names[0])
	if err != nil {
		t.Fatal(err)
	}
	asks.goesOn(0, 3)
	asks.begins(0)
	x.gone[1] = true
	x.host("cut", 1)
	t.Logf("B has lost its power, and A has not. B's clients have no answer to %v", x.rowsOpen(1))
	before := x.confirmed(2)
	time.Sleep(rowLives)
	t.Logf("C's clients got %d confirmations since", x.confirmed(2)-before) // none if one of B's calls holds the order: by design

	x.at, x.lost, x.next = 0, 1, 2
	x.until("a plan of A without a block", x.unblocked)
	began := time.Now()
	attempt := x.begins(" --owner-stays")
	x.finishes(attempt, func() { x.quiet("A and C are stopped", 2) })
	asks.goesOnBehind(3)
	asks.again(0)
	asks.shows(2)
	x.at, x.next = 2, 0
	x.goesOn(2, 2*vmFiles)
	x.rowsGoOn(2, 5)
	t.Logf("C's clients go on, %v after the command", time.Since(began).Round(time.Second))
	x.holdsAll()
	x.rowsShow(2, "bc")
	if is, err := x.fences.Target(x.names[0]); err != nil || is != was {
		t.Errorf("the guest of A was %+v, and is %+v: %v", was, is, err)
	}
	if x.again[0] != 0 || x.gone[0] { // until would have ended the test if its daemon had
		t.Error("the daemon of A was started again")
	}

	x.comesBack(1)
	x.on(1, nil, "touch "+x.client(1)+"/rows")
	x.goesOn(2, 2*vmFiles)
	x.rowsGoOn(2, 5)
	asks.goesOn(0, 3)
	x.at, x.lost, x.next = 1, 0, 2
	x.until("a plan of B without a block", x.unblocked)
	open := slices.Clone(x.rowsOpen(2))
	x.gone[0] = true
	x.host("cut", 0)
	t.Logf("A has lost its power. C's clients have no answer to %v", open)
	x.takesOver(nil)
	asks.again(2)
	asks.goesOn(2, 3)
	x.rowsGoOn(1, 5)
	x.rowsShow(1, "bce")
	asks.shows(1)
}
