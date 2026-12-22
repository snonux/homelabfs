package segment

// The room a trim's release frame needs in a stream that is otherwise full
// (task ib5; docs/spec/Checkpoints-W3-cleanup.md).

const (
	// releaseRoomFrames release frames always fit: a trim writes one, and
	// another one only when its checkpoint or prefix moved on.
	releaseRoomFrames = 16
	// ReleaseRoomBytes is at least the size of one SourceRelease frame.
	ReleaseRoomBytes = 1024
)

// ReserveRelease makes every later Append refuse with ErrLimit while a trim
// could still append releaseRoomFrames release frames (AppendSpooled), or as
// many as one instance holds. Without it a stream whose instances are all
// full takes no release frame and can never be trimmed. It lasts for the
// lifetime of s, a Reopen included, and is off by default. A source of one
// instance is refused: it never seals, so nothing in it can be released.
func (s *OriginSource) ReserveRelease() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.instances < 2 {
		return ErrLimit
	}
	s.reserve = true
	return nil
}

// leavesRoom reports whether the reserve still fits after an ordinary frame
// of size bytes: in a further instance, or behind it in the last one.
func (s *OriginSource) leavesRoom(size int64) bool {
	seals, count, used := s.sealFiles(), s.next-s.openFirst, s.openBytes
	if !s.fitsOpen(size) {
		seals, count, used = seals+1, 0, 0
	}
	if seals+1 < s.instances {
		return true
	}
	return count+1+releaseRoomFrames <= uint64(s.limit.Segments) &&
		used+size+releaseRoomFrames*ReleaseRoomBytes <= s.limit.Bytes
}

// fitsOpen reports whether the open instance takes size more bytes.
func (s *OriginSource) fitsOpen(size int64) bool {
	return s.next-s.openFirst < uint64(s.limit.Segments) && size <= s.limit.Bytes-s.openBytes
}

// sealFiles counts the seal files in the directory. Every one counts against
// the instance bound, as it does on open: also the one of a partly unlinked
// instance (Remnant).
func (s *OriginSource) sealFiles() int {
	n := len(s.lower) + len(s.sealed)
	if s.partial {
		n++
	}
	return n
}
