package receiver

import (
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/segment"
)

// A checkpoint that a write waits for comes with the next flush, within the interval and above the budget. The others keep both,
// and so does the next one of the same stream.
func TestAnUrgedCheckpointWaitsForNothing(t *testing.T) {
	l := newLab(t, segment.OriginLimits{Instance: segment.Limits{Segments: 16}}) // a budget of 2 checkpoints
	l.step = 0
	f, other := newForeign(t, origins[0]), newForeign(t, origins[1])
	through := func(f *foreign) uint64 { return l.rcv.Status(f.stream).CheckpointThrough }
	l.ingest(f.next())
	l.ingest(other.next())
	l.flush()
	l.ingest(f.next())
	l.ingest(other.next())
	l.rcv.Urge(f.stream)
	l.flush()
	if through(f) != 2 || through(other) != 1 {
		t.Fatalf("the checkpoints reach %d and %d", through(f), through(other))
	}
	l.ingest(f.next())
	l.flush()
	if through(f) != 2 {
		t.Fatal("one call urged two checkpoints")
	}
	l.advance(time.Second)
	l.flush()
	if st := l.rcv.Status(f.stream); st.CheckpointThrough != 2 || !st.Blocked {
		t.Fatalf("not held to the budget any more: %+v", st)
	}
	l.rcv.Urge(f.stream)
	l.flush()
	if through(f) != 3 {
		t.Fatal("the budget stopped an urged one")
	}
	before := len(l.ownFrames())
	l.rcv.Urge(f.stream) // nothing is due
	l.rcv.Urge(newForeign(t, origins[2]).stream)
	l.flush()
	if len(l.ownFrames()) != before {
		t.Fatal("a checkpoint that says nothing new")
	}
}
