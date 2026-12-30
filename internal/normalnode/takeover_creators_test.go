package normalnode

import (
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/takeover"
)

// The creators are the launches of all frames that this node has under the authority, of whichever node. It is an error if
// one frame cannot be read, and a look that goes on reads nothing twice.
func TestTheCreatorsOfTheFramesHere(t *testing.T) {
	u := newUnopened(t)
	u.n.takeover.fence = &fenceSide{}
	defer func() { u.n.takeover.fence = nil }() // it has no stores, which the end of the node would close
	creators := func() ([]record.Launch, error) { return u.n.TakeoverCreators()(t.Context(), u.auth) }
	ofB := record.Launch{Node: id(4), Incarnation: id(97)}
	u.write(u.at(u.b, 3), ownFrameOf(t, u.b, 3, ofB)) // a later launch of B wrote it, and nobody confirmed it
	own := record.Launch{Node: id(2), Incarnation: id(21)}
	for range 2 {
		got, err := creators()
		if err != nil || !slices.Contains(got, u.auth.Sequencer) || !slices.Contains(got, ofB) || !slices.Contains(got, own) || len(got) != 4 {
			t.Fatalf("%+v, %v", got, err)
		}
	}
	d := u.n.planDisk(t.Context(), u.auth, u.hash())
	next := u.auth
	next.Volumes = slices.Clone(next.Volumes)
	next.Volumes[0].Epoch++
	if got, err := d.creatorsUnder(next); err != nil || len(got) != 0 {
		t.Fatalf("journals of an earlier authority: %+v, %v", got, err)
	}
	if got, err := d.creatorsUnder(u.auth); err != nil || !slices.Equal(got, takeover.Distinct(got)) {
		t.Fatalf("%+v, %v", got, err)
	}
	if got, err := (planDisk{}).creatorsUnder(u.auth); err == nil {
		t.Fatalf("no journal at all: %+v", got)
	}
	u.n.takeover.looks.kept = planKept{} // as an hour later: what was read once is not read again before
	u.flip(u.at(u.a, 2))
	if got, err := creators(); err == nil {
		t.Fatalf("a damaged frame: %+v", got)
	}
}
