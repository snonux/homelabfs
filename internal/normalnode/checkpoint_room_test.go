package normalnode

import (
	"errors"
	"strings"
	"sync"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/segment"
)

// boundedInstances make a stream of 18 frames. A writes five for each create
// of C and holds three back for release frames, so three creates fill it.
const boundedInstances = 6

// ownSource is the source of A's stream under the present install.
func (c *checkpointWorld) ownSource() *segment.OriginSource {
	c.w.t.Helper()
	cl, err := c.a.roles.closureFor(c.a.hash)
	if err != nil {
		c.w.t.Fatal(err)
	}
	return cl.source.source.(*segment.OriginSource)
}

// wantFull checks that A's stream holds frames frames, takes no new work and
// owes nothing.
func (c *checkpointWorld) wantFull(why string, frames uint64) segment.ReserveState {
	c.w.t.Helper()
	src := c.ownSource()
	st := src.Reserve()
	if n := nextSeq(src) - 1; n != frames || !st.Full || st.Short || st.TooSmall || st.Open != 0 || st.Owed != 0 {
		c.w.t.Fatalf("%s: %d frames, %+v", why, n, st)
	}
	return st
}

// Both rules at once: a capture reads A's bounded stream outside its mutex and
// hangs there, a slot takes the last room with every frame it owes, and an
// authority change waits. The reserve stops the next request, the change stops
// the capture, and a source opened anew counts the same reserve.
func TestCheckpointOfAFullStreamAndAnAuthorityChange(t *testing.T) {
	c := newBoundedCheckpointWorld(t, boundedInstances)
	c.create("one", "two")
	entered, hung := make(chan struct{}), make(chan struct{})
	var once sync.Once
	own := segment.OriginDirectory(originStream(c.in.Authority, c.a.local.Node, c.a.roles.cfg.Journal))
	c.p.drained = func() { // the archives are read before
		read := func(name string) {
			if strings.HasPrefix(name, own+"/") {
				once.Do(func() { close(entered); <-hung })
			}
		}
		c.read.Store(&read)
	}
	passed := make(chan error, 1)
	go func() { passed <- c.p.pass(t.Context()) }()
	select {
	case <-entered:
	case err := <-passed:
		t.Fatalf("the capture did not read A's stream: %v", err)
	}

	c.wantRefused("three", false)
	if st := c.ownSource().Reserve(); st.Open != 1 || st.Owed != 4 || !st.Full || st.Short {
		t.Fatalf("one open slot: %+v", st)
	}
	c.settle() // its owed frames fit
	c.wantFull("full", 15)
	c.wantRefused("four", false) // it waits: no reply and no grant
	c.settle()
	before := c.wantFull("a request waits", 15)

	installed := make(chan error, 1)
	go func() { installed <- c.a.Install(c.in.Authority) }()
	waitChange(t, c.a)
	select {
	case err := <-installed:
		t.Fatalf("installed under a capture: %v", err)
	default:
	}
	close(hung)
	if err := <-passed; !errors.Is(err, errAuthorityChange) {
		t.Fatalf("the capture went on: %v", err)
	}
	if err := <-installed; err != nil {
		t.Fatal(err)
	}
	if _, ok := c.current("changed"); ok || c.a.snapshot.held(holdCheckpoint) {
		t.Fatalf("published %v, or holds the gate", ok)
	}
	if after := c.wantFull("counted anew", 15); after != before {
		t.Fatalf("reserve %+v, counted anew %+v", before, after)
	}
}
