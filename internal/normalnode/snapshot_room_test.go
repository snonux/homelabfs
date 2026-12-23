package normalnode

import (
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
)

// The records of the snapshot barrier (task bb5) in a stream that keeps
// retention's reserve (task hc5; docs/spec/Checkpoints-W3-cleanup.md, "Room for
// a snapshot set"). A set that began writes its CUT, its end and its release
// into a stream that is full by then. One without room for all of that does not
// begin. A closure checkpoint covers and archives the records like others.
func TestSnapshotRecordsInAFullStream(t *testing.T) {
	c := newBoundedCheckpointWorld(t, 92) // 276 frames; a set needs 261
	c.create("one", "two")
	link, set := c.a.SnapshotLink(c.in), c.in.Authority.Registry
	place := func(b record.SnapshotBarrier) (record.NormalRef, error) {
		frame, err := link.Place(t.Context(), b.Set, b)
		if err != nil {
			return record.NormalRef{}, err
		}
		return record.NormalReference(frame)
	}
	b := record.SnapshotBarrier{Closure: c.id, Set: set, Phase: record.SnapshotRequested, Request: record.Hash{1}, GateMS: 1, CutMS: 1, HoldMS: 1}
	requested, err := place(b)
	if err != nil {
		t.Fatal(err)
	}
	other := b
	other.Set = record.UUID{15: 1}
	if _, err := place(other); !errors.Is(err, segment.ErrNoRoom) {
		t.Fatalf("a second set: %v", err)
	}
	// Ends of sets of other streams take what new work leaves for finishing.
	other.Phase, other.Previous, other.Reason = record.SnapshotAborted, &requested, 1
	for err == nil {
		other.Set[14]++
		_, err = place(other)
	}
	if !errors.Is(err, segment.ErrNoRoom) || !c.ownSource().Reserve().Full {
		t.Fatalf("filling: %v, %+v", err, c.ownSource().Reserve())
	}

	end := b
	end.Phase, end.Previous, end.Reason = record.SnapshotAborted, &requested, 1
	aborted, err := place(end)
	if err != nil {
		t.Fatalf("the end of the set: %v", err)
	}
	if st := c.ownSource().Reserve(); st.Sets != 0 || st.Owed != 0 {
		t.Fatalf("after the end: %+v", st)
	}
	c.pass()
	m, ok := c.current("records")
	if !ok {
		t.Fatal("no checkpoint")
	}
	wantArchived(t, m, aborted)
}

// wantArchived fails unless m archives the sealed instances of three frames
// before last, the last frame of its stream.
func wantArchived(t *testing.T, m record.ClosureCheckpoint, last record.NormalRef) {
	t.Helper()
	var archived uint64
	for _, a := range m.Archive {
		if a.Stream == last.Stream {
			archived = max(archived, a.Last)
		}
	}
	if want := (last.Sequence - 1) / 3 * 3; archived != want || len(m.Unresolved) != 0 {
		t.Fatalf("archived through %d, want %d, unresolved %d", archived, want, len(m.Unresolved))
	}
}
