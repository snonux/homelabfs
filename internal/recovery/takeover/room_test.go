package takeover

import (
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// A node says itself what it lacks for its own part. The controller says one line for a place, with the whole number, and keeps every other
// block of that name.
func TestOneLineForAPlace(t *testing.T) {
	w := newWorld(t)
	c := &w.nodes[id(nodeC)].facts
	w.nodes[id(nodeB)].facts.Space, c.Space = roomOf(200<<20), roomOf(0)
	c.Space.Places[0].Free = 10 << 20
	own := RoomReason(c.Space.Places[0], 0)
	c.Blocks = []Line{{Name: BlockRoom, Reason: own}, {Name: BlockRoom, Reason: "16 files"}}
	at := "node " + id(nodeC).String() + ": "
	whole := at + RoomReason(c.Space.Places[0], 200<<20)
	for _, x := range []struct {
		here, there *record.FactsSpace
		want        []string
	}{
		{w.nodes[id(nodeB)].facts.Space, c.Space, []string{whole, at + "16 files"}},
		{nil, c.Space, []string{at + own, at + "16 files"}},
		{roomOf(0), nil, []string{at + own, at + "16 files"}},
	} {
		w.nodes[id(nodeB)].facts.Space, c.Space = x.here, x.there
		_, l, err := w.atB().look(t.Context(), w.command(), record.UUID{})
		if got := roomLines(l); err != nil || !slices.Equal(got, x.want) {
			t.Errorf("%q, want %q (%v)", got, x.want, err)
		}
	}
}

// A node whose promise closed the authority is asked for no space any more. What it has still counts for the other one.
func TestAClosedNodeStillBrings(t *testing.T) {
	b, c := Facts{By: launch(nodeB, lifeB), Space: roomOf(200 << 20)}, Facts{By: launch(nodeC, lifeC), Space: roomOf(0)}
	b.Space.Places = nil
	var l lines
	if l.rooms(b, c); len(l) != 1 {
		t.Fatalf("%+v", l)
	}
}

// The base has a place for each slot, beside the authority file too, and journals count one by one: what this node has more of one does not
// pay for another.
func TestWhatTheOtherNodeBrings(t *testing.T) {
	stream := func(n byte) record.OriginStream { return record.OriginStream{Journal: id(n)} }
	here := &record.FactsSpace{Slots: 5, Journals: []record.JournalWork{{Stream: stream(1), Bytes: 100}, {Stream: stream(2), Bytes: 7}}}
	there := &record.FactsSpace{Slots: 8, Report: 1000, Journals: []record.JournalWork{{Stream: stream(1), Bytes: 40}, {Stream: stream(2), Bytes: 10}, {Stream: stream(3), Bytes: 20}}}
	for place, want := range map[uint8][2]uint64{record.PlaceJournals: {3<<10 + 1023, 60}, record.PlaceControl: {3 << 10, 0}, record.PlaceBeside: {3 << 10, 0}} {
		if got := [2]uint64{Brought(place, here, there), Brought(place, there, here)}; got != want {
			t.Errorf("%s: %v, want %v", PlaceName(place), got, want)
		}
	}
	if Brought(record.PlaceJournals, nil, there)+Brought(record.PlaceJournals, here, nil) != 0 {
		t.Error("a part was compared")
	}
}

// It goes over the wire and back.
func TestTheRoomOfAnAnswer(t *testing.T) {
	w := newWorld(t)
	f := w.nodes[id(nodeC)].facts
	f.Space = roomOf(3)
	got, err := factsOf(f.Message(id(99)))
	if err != nil || got.Space == nil || got.Space.Places[0] != f.Space.Places[0] || !slices.Equal(got.Space.Journals, f.Space.Journals) {
		t.Fatalf("%+v %v", got.Space, err)
	}
}
