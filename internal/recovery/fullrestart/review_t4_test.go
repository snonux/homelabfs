package fullrestart

import (
	"testing"

	"git.buetow.org/homelabfs/internal/recovery/selection"
)

// A launch hands in its own node's disk only (F8).
func TestContributeChecksWhoseDiskItIs(t *testing.T) {
	f := newFixture(1, n0)
	c := coordinator(t, f)
	boot(t, c, f, n0)
	mixed := f.contrib[n0]
	mixed.Disk = f.contrib[n1].Disk
	if err := c.Contribute(newLaunch(n0), mixed); err == nil {
		t.Fatal("N0 handed in the disk of N1")
	}
	if c.contrib[newLaunch(n0)].Disk != f.contrib[n0].Disk {
		t.Fatal("the refused contribution replaced the one before")
	}
}

// Attack of the independent review of ad5 T4. N2's disk does not come back; another node
// has all of its stream, and it has an accepted equivalent. W is there, sealed, and never
// chose slot 4. Before T4 this restart decided. Now nothing that a node can still report
// ends the wait: only N2's own disk does.
func TestReviewShowsARestartWithAnEquivalentNoLongerDecides(t *testing.T) {
	f := newFixture(1, n0)
	c := coordinator(t, f)
	for _, n := range []int{n0, n1, nw} {
		boot(t, c, f, n)
	}
	e := f.contrib[n0]
	e.Choices = append(e.Choices, f.contrib[n2].Choices...)
	e.Equivalents = []selection.Equivalent{{Missing: oldLaunch(n2), IssuedThrough: 4, Proof: selection.FrontierSealedLedger, Sources: f.contrib[n2].Sources}}
	if err := c.Contribute(newLaunch(n0), e); err != nil {
		t.Fatal(err)
	}
	c.Expire()
	s := c.Evaluate(at)
	if s.State != Blocked || len(s.Missing) != 0 || len(s.Decision.Blocks) != 1 || s.Decision.Blocks[0].Serial != 4 {
		t.Fatalf("closed: %s missing %v %+v", s.State, s.Missing, s.Decision.Blocks)
	}
}
