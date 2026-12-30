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
func (x *activated) many(m int, name string) {
	x.t.Helper()
	p := x.p
	before, _ := p.serves[m].node.CheckpointObservation()
	file := p.must(2, createCommand(p.root(2), name)).Attr.Object
	for i := range moreThanAView {
		p.must(2, fsapi.Command{Operation: fsapi.Write, Object: file, Data: []byte("write " + itoa(1000+i))})
	}
	if got, want := p.reads(2, name), "write "+itoa(1000+moreThanAView-1); got != want {
		x.t.Errorf("%s has %q, and not %q", name, got, want)
	}
	now, _ := p.serves[m].node.CheckpointObservation()
	if now.Published < before.Published+3 {
		x.t.Errorf("daemon %d published %d checkpoints, and had %d before: %v", m, now.Published, before.Published, now.Err)
	}
	x.t.Logf("daemon %d published %d checkpoints meanwhile", m, now.Published-before.Published)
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
	first := p.certificateOf(1, x.asks[2].Authority)
	p.published = true
	p.stopOne(1)
	q := x.behind()
	y := q.leads(1, 70, first, x.asks[2].Attempt)
	y.serves(2)
	y.serves(1)
	y.awaitsPair()
	y.many(1, "behind the second takeover")
	want := "write " + itoa(1000+moreThanAView-1)
	for _, name := range []string{"with A away", "with A back"} {
		if got := q.reads(2, name); got != want {
			t.Errorf("%s: A has %q", name, got)
		}
	}
}
