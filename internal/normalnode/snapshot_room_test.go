package normalnode

import (
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
)

// The records of the snapshot barrier (task bb5) in a stream that keeps
// retention's reserve (task ib5). They are new work: a set's REQUESTED holds no
// room for its end, so the end can be refused, with nothing written. The room
// for release frames stays, and a closure checkpoint covers and archives the
// records like other frames, so that a trim can make room again
// (docs/spec/Checkpoints-W3-cleanup.md, "Not done" 9).
func TestSnapshotRecordsInAFullStream(t *testing.T) {
	c := newBoundedCheckpointWorld(t, boundedInstances)
	c.create("one", "two")
	link, set := c.a.SnapshotLink(c.in), c.in.Authority.Registry
	b := record.SnapshotBarrier{Closure: c.id, Set: set, Phase: record.SnapshotRequested, Request: record.Hash{1}, GateMS: 1, CutMS: 1, HoldMS: 1}
	frame, err := link.Place(t.Context(), set, b)
	if err != nil {
		t.Fatal(err)
	}
	requested, err := record.NormalReference(frame)
	if err != nil {
		t.Fatal(err)
	}
	for n := byte(1); !c.ownSource().Reserve().Full; n++ {
		other := b
		other.Set = record.UUID{15: n}
		if _, err := link.Place(t.Context(), other.Set, other); err != nil {
			t.Fatalf("record %d: %v", n, err)
		}
	}
	c.wantFull("records", 15)

	end := b
	end.Phase, end.Previous, end.Reason = record.SnapshotAborted, &requested, 1
	if frame, err := link.Place(t.Context(), set, end); !errors.Is(err, segment.ErrNoRoom) || frame != nil {
		t.Fatalf("the end of the set: frame of %d bytes, %v", len(frame), err)
	}
	c.wantFull("the end was refused", 15)

	c.pass()
	m, ok := c.current("records")
	if !ok {
		t.Fatal("no checkpoint")
	}
	var archived uint64
	for _, a := range m.Archive {
		if a.Stream == requested.Stream {
			archived = max(archived, a.Last)
		}
	}
	// The records begin at 11, and only sealed instances are archived: 13 to 15
	// are the open one.
	if requested.Sequence != 11 || archived != 12 || len(m.Unresolved) != 0 {
		t.Fatalf("archived through %d, unresolved %d", archived, len(m.Unresolved))
	}
}
