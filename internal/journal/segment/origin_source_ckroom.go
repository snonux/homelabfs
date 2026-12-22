package segment

import "git.buetow.org/homelabfs/internal/journal/record"

// The room for receiver checkpoints (tasks ib5 and qb5; docs/spec/
// Checkpoints-W3-cleanup.md, "Room for receiver checkpoints"). A node writes
// its checkpoints of other nodes' streams into its own stream, and a trim
// anywhere waits for them: the other node's release is discharged by one, and
// this stream's own pins move on by one. So a stream without room for new work
// must still take some of them, else full streams block each other for good.

const (
	// checkpointRoomFrames checkpoints per foreign stream fit behind new work
	// between two trims: one moves the pin, one discharges the origin's
	// release, and two are for a release that a new closure checkpoint
	// replaces and for the re-assertion of a restarted receiver.
	checkpointRoomFrames = 4
	// CheckpointRoomBytes is at least the size of one receiver checkpoint.
	CheckpointRoomBytes = 2048
)

// foreignStream is a stream that a checkpoint in this one covers: the sequence
// of the newest, and how many took held-back room since the last trim.
type foreignStream struct {
	last uint64
	used int
}

func checkpointFrames(n int) demand {
	return demand{n, int64(n) * CheckpointRoomBytes, CheckpointRoomBytes}
}

// covers returns the foreign stream f is a checkpoint of; zero for none.
func (s *OriginSource) covers(f slotFrame) (record.OriginStream, bool) {
	return f.about, f.about != (record.OriginStream{}) && f.about != s.stream
}

// checkpointRoom is what new work leaves for checkpoints of the foreign
// streams that have one here already, and of the one that f begins. It is
// nothing when the limits are too small for it: new work must be able to seal
// an instance before it stops, or nothing could ever be trimmed.
func (s *OriginSource) checkpointRoom(f slotFrame) demand {
	n, used := len(s.foreign), 0
	for _, o := range s.foreign {
		used += o.used
	}
	if about, ok := s.covers(f); ok {
		if _, known := s.foreign[about]; !known {
			n++
		}
	}
	if !s.holdsCheckpoints(n) {
		return demand{}
	}
	return checkpointFrames(n*checkpointRoomFrames - used)
}

// holdsCheckpoints reports whether the limits allow the room of n streams.
func (s *OriginSource) holdsCheckpoints(n int) bool {
	return checkpointFrames(n*checkpointRoomFrames).and(s.releaseRoom()).fresh(s.limit) < uint64(s.instances)
}

// takesCheckpoint reports whether f may use the room of its foreign stream.
// What open slots are owed and one release frame go first.
func (s *OriginSource) takesCheckpoint(f slotFrame) bool {
	about, ok := s.covers(f)
	if !ok || f.size > CheckpointRoomBytes || !s.holdsCheckpoints(len(s.foreign)) {
		return false
	}
	o, known := s.foreign[about]
	return known && o.used < checkpointRoomFrames && s.takes(f.size, s.owed().and(releaseFrames(1)))
}

// noteCheckpoint accounts for one written frame.
func (s *OriginSource) noteCheckpoint(f slotFrame) {
	if about, ok := s.covers(f); ok {
		o := s.foreign[about]
		o.last = f.ref.Sequence
		if f.heldBack {
			o.used++
		}
		s.foreign[about] = o
	}
}

// renewCheckpointRoom starts the count again after a trim: what it freed is
// held back anew. A stream without a retained checkpoint is new again.
func (s *OriginSource) renewCheckpointRoom() {
	for about, o := range s.foreign {
		if o.last < s.first {
			delete(s.foreign, about)
			continue
		}
		s.foreign[about] = foreignStream{last: o.last}
	}
}
