//go:build linux

package daemoncli

// Checkpoints behind a takeover (task ad5, T14).

import (
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// moreThanAView is more writes than A's view has room for claims, so without a checkpoint that lets it retire them they end.
const moreThanAView = 100

// many writes at the node with clients until the checkpoints of daemon m, the sequencer, let its view retire claims several times.
func (x *activated) many(m int, name string) { x.t.Helper(); x.p.many(m, name) }

func (p *proof) many(m int, name string) {
	p.t.Helper()
	before, _ := p.serves[m].node.CheckpointObservation()
	file := p.must(2, createCommand(p.root(2), name)).Attr.Object
	for i := range moreThanAView {
		p.must(2, fsapi.Command{Operation: fsapi.Write, Object: file, Data: []byte("write " + itoa(1000+i))})
	}
	if got, want := p.reads(2, name), "write "+itoa(1000+moreThanAView-1); got != want {
		p.t.Errorf("%s has %q, and not %q", name, got, want)
	}
	now, _ := p.serves[m].node.CheckpointObservation()
	if now.Published < before.Published+3 {
		p.t.Errorf("daemon %d published %d checkpoints, and had %d before: %v", m, now.Published, before.Published, now.Err)
	}
	p.t.Logf("daemon %d published %d checkpoints meanwhile", m, now.Published-before.Published)
}

// The volume goes on behind a takeover as before it: with A away, with A back, and behind a second takeover over checkpoints of the
// first successor.
func TestProofCheckpointsBehindATakeover(t *testing.T) {
	p := newServeProof(t)
	x := p.toI4()
	x.serves(2)
	x.serves(1)
	x.awaitsPair()
	x.many(1, "with A away")
	x.comesBack("behind")
	x.many(1, "with A back")
	p.showsItsCheckpoint(1, 2, 0)
	first := p.certificateOf(1, x.asks[2].Authority)
	p.published = true
	p.stopOne(1)
	q := x.behind()
	y := q.leads(1, 70, first, x.asks[2].Attempt)
	y.serves(2)
	y.serves(1)
	y.awaitsPair()
	y.many(1, "behind the second takeover")
	q.showsItsCheckpoint(1, 2)
	want := "write " + itoa(1000+moreThanAView-1)
	for _, name := range []string{"with A away", "with A back"} {
		if got := q.reads(2, name); got != want {
			t.Errorf("%s: A has %q", name, got)
		}
	}
}

// A published checkpoints as the first sequencer and was lost. B and then C are the sequencer after it, and the third takeover makes it A again:
// the first checkpoint of that authority follows the old one in the archive of A, and the volume goes on. Before that cure each pass there
// was refused, and the view was full after some writes.
func TestProofTheFirstSequencerLeadsAgain(t *testing.T) {
	p := newServeProof(t)
	p.ends() // beside them the view is full for moments, and a write is told to come later
	p.await("room in the view of A", func() bool {
		_, err := p.call(2, clientRoot, createCommand(p.root(2), "room"))
		return err == nil
	})
	p.often = true
	p.many(0, "under the first authority")
	p.published = true
	x := p.toI4()
	x.serves(2)
	x.serves(1)
	x.awaitsPair()
	x.comesBack("A is back")
	first := p.certificateOf(1, x.asks[2].Authority)
	p.stopOne(1)
	q := x.behind()
	y := q.leads(1, 70, first, x.asks[2].Attempt)
	y.serves(2)
	y.serves(1)
	y.awaitsPair()
	y.comesBack("B is back")
	first = q.certificateOf(1, y.asks[2].Authority)
	q.published = true
	q.stopOne(1)
	p.serveCluster.done[2] = nil // the same daemon, which that one ends else once more
	r := y.behind()
	z := r.leads(1, 75, first, y.asks[2].Attempt)
	z.serves(2)
	z.serves(1)
	z.awaitsPair()
	r.must(2, createCommand(r.root(2), "its first one"))
	r.showsAll(1, 2, "before its first checkpoint", 2) // beside the one of the first authority
	z.many(1, "A is the sequencer again")
	r.showsItsCheckpoint(1, 2)
	if got, want := r.reads(2, "under the first authority"), "write "+itoa(1000+moreThanAView-1); got != want {
		t.Errorf("B has %q", got)
	}
}
