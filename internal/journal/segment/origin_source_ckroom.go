package segment

import "git.buetow.org/homelabfs/internal/journal/record"

// The room for receiver checkpoints (tasks ib5 and qb5; docs/spec/
// Checkpoints-W3-cleanup.md, "Room for receiver checkpoints"). A node writes
// its checkpoints of other nodes' streams into its own stream, and a trim
// anywhere waits for them: the other node's release is discharged by one, and
// this stream's own pins move on by one. So a stream without room for new work
// must still take some of them, else full streams block each other for good.
//
// The room is counted per origin, not per stream: an origin writes to one
// stream at a time. It is held for every peer, an origin that the caller names,
// before that has any checkpoint here, and for every other origin with one.

const (
	// checkpointRoomFrames checkpoints per origin fit behind new work between
	// two trims: one moves the pin, one discharges the origin's release, and
	// two are for a release that a new closure checkpoint replaces and for the
	// re-assertion of a restarted receiver.
	checkpointRoomFrames = 4
	// CheckpointRoomBytes is at least the size of one receiver checkpoint.
	CheckpointRoomBytes = 2048
)

// coveredOrigin is an origin with a checkpoint in this stream: the sequence of
// the newest, and how many took held-back room since the last trim.
type coveredOrigin struct {
	last uint64
	used int
}

func checkpointFrames(n int) demand {
	return demand{n, int64(n) * CheckpointRoomBytes, CheckpointRoomBytes}
}

// ExpectPeers replaces the peers: the origins other than this one whose
// streams this node may have to checkpoint. The caller takes them from the
// committed policy, at ReserveRelease and after every change of it. Nil means
// that they are not known. The new set holds at once, also one there is no room
// for: until a trim or a higher bound made it, new work is refused. New work is
// also refused while the peers are unknown, and while there are more than the
// limits allow; Reserve tells these apart. Without ReserveRelease it does
// nothing.
func (s *OriginSource) ExpectPeers(peers []record.UUID) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.reserve {
		s.peers = peerSet(s.stream.Origin, peers)
	}
}

func peerSet(self record.UUID, peers []record.UUID) map[record.UUID]bool {
	if peers == nil {
		return nil
	}
	set := map[record.UUID]bool{}
	for _, p := range peers {
		if p != self {
			set[p] = true
		}
	}
	return set
}

// covers returns the origin whose stream f is a checkpoint of, if any.
func (s *OriginSource) covers(f slotFrame) (record.UUID, bool) {
	return f.about.Origin, f.about != (record.OriginStream{}) && f.about.Origin != s.stream.Origin
}

// expects reports whether room is held for checkpoints of o's streams.
func (s *OriginSource) expects(o record.UUID) bool {
	_, covered := s.covered[o]
	return covered || s.peers[o]
}

// unlisted counts the origins with a checkpoint here that are no peers.
func (s *OriginSource) unlisted() int {
	n := 0
	for o := range s.covered {
		if !s.peers[o] {
			n++
		}
	}
	return n
}

// checkpointOrigins counts the origins that room is held for, with the one that
// f begins.
func (s *OriginSource) checkpointOrigins(f slotFrame) int {
	n := len(s.peers) + s.unlisted()
	if o, ok := s.covers(f); ok && !s.expects(o) {
		n++
	}
	return n
}

// checkpointRoom is what every frame but a trim's and a slot's leaves for
// checkpoints, f's own origin included.
func (s *OriginSource) checkpointRoom(f slotFrame) demand {
	used := 0
	for _, o := range s.covered {
		used += o.used
	}
	return checkpointFrames(s.checkpointOrigins(f)*checkpointRoomFrames - used)
}

// holdsCheckpoints reports whether the limits allow the room of n origins: from
// an empty stream on, new work must be able to seal an instance before it
// stops, or nothing could ever be trimmed. The frame that seals it is the first
// of the next instance, so it counts too.
func (s *OriginSource) holdsCheckpoints(n int) bool {
	return checkpointFrames(n*checkpointRoomFrames).and(s.releaseRoom()).and(releaseFrames(1)).fresh(s.limit) < uint64(s.instances)
}

// closed reports whether new work is refused however much room there is.
func (s *OriginSource) closed(f slotFrame) bool {
	return s.peers == nil || !s.holdsCheckpoints(s.checkpointOrigins(f))
}

// takesCheckpoint reports whether f may use the room of its origin, the first
// checkpoint of a peer included. What open slots are owed and one release frame
// go first.
func (s *OriginSource) takesCheckpoint(f slotFrame) bool {
	o, ok := s.covers(f)
	return ok && f.size <= CheckpointRoomBytes && s.expects(o) && s.covered[o].used < checkpointRoomFrames && s.leavesRelease(f.size)
}

func (s *OriginSource) leavesRelease(size int64) bool {
	return s.takes(size, s.owed().and(releaseFrames(1)))
}

// noteCheckpoint accounts for one written frame.
func (s *OriginSource) noteCheckpoint(f slotFrame) {
	if o, ok := s.covers(f); ok {
		c := s.covered[o]
		c.last = f.ref.Sequence
		if f.heldBack {
			c.used++
		}
		s.covered[o] = c
	}
}

// renewCheckpointRoom starts the count again after a trim: what it freed is
// held back anew. An origin without a retained checkpoint is forgotten; for a
// peer the room stays.
func (s *OriginSource) renewCheckpointRoom() {
	for o, c := range s.covered {
		if c.last < s.first {
			delete(s.covered, o)
			continue
		}
		s.covered[o] = coveredOrigin{last: c.last}
	}
}
