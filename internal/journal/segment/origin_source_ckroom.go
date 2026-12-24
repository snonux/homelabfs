package segment

import (
	"sort"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// The room for receiver checkpoints (tasks ib5 and qb5; docs/spec/
// Checkpoints-W3-cleanup.md, "Room for receiver checkpoints"). A node writes
// its checkpoints of other nodes' streams into its own stream, and a trim
// anywhere waits for them: the other node's release is discharged by one, and
// this stream's own pins move on by one. So a stream without room for new work
// must still take some of them, else full streams block each other for good.
//
// The room is counted per foreign stream, since each one has its own pin, also
// those of an origin's earlier journals. A peer, an origin that the caller
// names, has room for its first stream before that has a checkpoint here, and
// spare room for the streams it begins while this one is full.

const (
	// checkpointRoomFrames checkpoints per stream fit behind new work between
	// two trims: one moves the pin, one discharges the origin's release, and
	// two are for a release that a new closure checkpoint replaces and for the
	// re-assertion of a restarted receiver.
	checkpointRoomFrames = 4
	// CheckpointRoomBytes is at least the size of one receiver checkpoint.
	CheckpointRoomBytes = 2048
	// maxStreams is how many streams one closure checkpoint can list. With more
	// none can be written, and nothing is trimmed any more.
	maxStreams = 4096
)

// foreignStream is a stream with a checkpoint here, or with a copy that the
// receiver will checkpoint: the sequence of the newest one, and how many took
// held-back room since the last trim. spare: it has no room of its own before
// the next trim and takes that of its peer, which spareUsed counts.
type foreignStream struct {
	last  uint64
	used  int
	spare bool
}

func checkpointFrames(n int) demand {
	return demand{n, int64(n) * CheckpointRoomBytes, CheckpointRoomBytes}
}

// ExpectPeers replaces the peers: the origins other than this one whose
// streams this node may have to checkpoint. The caller takes them from the
// committed policy, at ReserveRelease and after every change of it. Nil means
// that they are not known. The new set holds at once, also one there is no room
// for: until a trim or a higher bound made it, new work is refused. New work is
// also refused while the peers are unknown, and while the limits do not allow
// the room; Reserve tells these apart. Without ReserveRelease it does nothing.
func (s *OriginSource) ExpectPeers(peers []record.UUID) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.reserve {
		s.peers = peerSet(s.stream.Origin, peers)
	}
}

// ExpectCopies names the foreign streams that the receiver has a copy of, when
// it opens. Each will get a checkpoint here and has room for it from now on. It
// may be called before ReserveRelease, which remembers it.
func (s *OriginSource) ExpectCopies(streams []record.OriginStream) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.copies = map[record.OriginStream]bool{}
	for _, c := range streams {
		if c.Origin != s.stream.Origin {
			s.copies[c] = true
		}
	}
	if s.reserve {
		s.addCopies()
	}
}

func (s *OriginSource) addCopies() {
	for c := range s.copies {
		if _, known := s.foreign[c]; !known {
			s.foreign[c] = foreignStream{}
		}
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

// covers returns the foreign stream f is a checkpoint of, if any.
func (s *OriginSource) covers(f slotFrame) (record.OriginStream, bool) {
	return f.about, f.about != (record.OriginStream{}) && f.about.Origin != s.stream.Origin
}

// owns reports whether room is held for c alone.
func (s *OriginSource) owns(c record.OriginStream) bool {
	f, known := s.foreign[c]
	return known && !f.spare
}

// streamsOf counts the streams of o with room of their own.
func (s *OriginSource) streamsOf(o record.UUID) int {
	n := 0
	for c, f := range s.foreign {
		if c.Origin == o && !f.spare {
			n++
		}
	}
	return n
}

// isFirst reports whether c takes the room held for the first stream of a peer.
func (s *OriginSource) isFirst(c record.OriginStream) bool {
	return s.peers[c.Origin] && s.streamsOf(c.Origin) == 0
}

// checkpointRooms counts the rooms: one per stream, at least one for a peer,
// and a spare one per peer. f counts as new work, so its stream needs its own.
func (s *OriginSource) checkpointRooms(f slotFrame) int {
	n := len(s.peers)
	for p := range s.peers {
		n += max(1, s.streamsOf(p))
	}
	n += s.unlisted()
	if c, ok := s.covers(f); ok && !s.owns(c) && !s.isFirst(c) {
		n++
	}
	return n
}

// unlisted counts the streams with room whose origin is no peer.
func (s *OriginSource) unlisted() int {
	n := 0
	for c, f := range s.foreign {
		if !s.peers[c.Origin] && !f.spare {
			n++
		}
	}
	return n
}

// earlier counts the streams beyond one per peer: those of earlier journals,
// also the ones that have no room of their own yet.
func (s *OriginSource) earlier() int {
	n := s.waiting()
	for p := range s.peers {
		n += max(0, s.streamsOf(p)-1)
	}
	return n
}

// waiting counts the streams that only have the spare room of their peer. The
// next trim gives each its own, so the limits must have room for them too.
func (s *OriginSource) waiting() int {
	n := 0
	for _, f := range s.foreign {
		if f.spare {
			n++
		}
	}
	return n
}

// checkpointRoom is what every frame but a trim's and a slot's leaves for
// checkpoints, f's own stream included.
func (s *OriginSource) checkpointRoom(f slotFrame) demand {
	used := 0
	for _, c := range s.foreign {
		if !c.spare {
			used += c.used
		}
	}
	for p := range s.peers {
		used += s.spareUsed[p]
	}
	return checkpointFrames(s.checkpointRooms(f)*checkpointRoomFrames - used)
}

// usedUp counts the rooms of which nothing is left before the next trim.
func (s *OriginSource) usedUp() int {
	n := 0
	for _, c := range s.foreign {
		if c.used >= checkpointRoomFrames {
			n++
		}
	}
	for p := range s.peers {
		if s.spareUsed[p] >= checkpointRoomFrames {
			n++
		}
	}
	return n
}

// holdsCheckpoints reports whether the limits allow n rooms for so many peers:
// from an empty stream on, new work must be able to seal an instance before it
// stops, or nothing could ever be trimmed. The frame that seals it is the first
// of the next instance, so it counts too.
//
// The latest checkpoint of each stream stays. While all of them fit into one
// instance, those that move them leave whole instances free. With more streams
// they are always spread over the instances behind the open one, and moving
// them fills as much as a trim frees: then they and one more instance count.
func (s *OriginSource) holdsCheckpoints(n, peers int) bool {
	need, spread := checkpointFrames(n*checkpointRoomFrames).and(s.releaseRoom()).and(releaseFrames(1)), uint64(0)
	if latest := checkpointFrames(n - peers); latest.rolls(s.limit, 0, 0) > 0 {
		need, spread = need.and(latest), 1
	}
	return need.fresh(s.limit)+spread < uint64(s.instances)
}

// holds is holdsCheckpoints for the streams there are after the next trim, that
// of f and more ones.
func (s *OriginSource) holds(f slotFrame, more int) bool {
	n := s.checkpointRooms(slotFrame{}) + s.waiting() + more
	if c, ok := s.covers(f); ok && !s.isFirst(c) {
		if _, known := s.foreign[c]; !known {
			n++
		}
	}
	return s.holdsCheckpoints(n, len(s.peers))
}

// streamsLeft is how many more foreign streams the limits have room for.
func (s *OriginSource) streamsLeft() int {
	if s.peers == nil || !s.holds(slotFrame{}, 0) {
		return 0
	}
	most, rooms := max(0, maxStreams-1-len(s.foreign)), s.checkpointRooms(slotFrame{})+s.waiting()
	return sort.Search(most, func(n int) bool { return !s.holdsCheckpoints(rooms+n+1, len(s.peers)) })
}

// closed reports whether new work is refused however much room there is. It is
// not for the first frame of a stream (admit).
func (s *OriginSource) closed(f slotFrame) bool {
	return s.peers == nil || !s.holds(f, 0)
}

// takesCheckpoint reports whether f may use held-back room: that of its stream,
// or the spare one of its peer. What open slots are owed and one release frame
// go first. Where the limits do not hold all streams, no share is certain any
// more: then every stream gets as many as its room would be while one fits,
// since the trims of other nodes wait for them.
func (s *OriginSource) takesCheckpoint(f slotFrame) bool {
	c, ok := s.covers(f)
	if !ok || f.size > CheckpointRoomBytes || !s.leavesRelease(f.size) {
		return false
	}
	if s.owns(c) || s.isFirst(c) {
		return s.foreign[c].used < checkpointRoomFrames
	}
	return s.peers[c.Origin] && (s.spareUsed[c.Origin] < checkpointRoomFrames || s.foreign[c].used < checkpointRoomFrames && !s.holds(f, 0))
}

func (s *OriginSource) leavesRelease(size int64) bool {
	return s.takes(size, s.owed().and(releaseFrames(1)))
}

// noteCheckpoint accounts for one written frame.
func (s *OriginSource) noteCheckpoint(f slotFrame) {
	c, ok := s.covers(f)
	if !ok {
		return
	}
	n := s.foreign[c]
	n.last = f.ref.Sequence
	switch {
	case !f.heldBack:
		if n.spare { // new work left room for its own
			n = foreignStream{last: n.last}
		}
	case s.owns(c) || s.isFirst(c):
		n.used++
	default:
		n.spare = true
		n.used++
		s.spareUsed[c.Origin] = min(s.spareUsed[c.Origin]+1, checkpointRoomFrames)
	}
	s.foreign[c] = n
}

// renewCheckpointRoom starts the count again after a trim: what it freed is
// held back anew, for every stream its own. One without a retained checkpoint
// or a copy is forgotten.
func (s *OriginSource) renewCheckpointRoom() {
	clear(s.spareUsed)
	for c, f := range s.foreign {
		if f.last < s.first && !s.copies[c] {
			delete(s.foreign, c)
			continue
		}
		s.foreign[c] = foreignStream{last: f.last}
	}
}
