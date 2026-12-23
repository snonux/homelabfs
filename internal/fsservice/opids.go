package fsservice

import "git.buetow.org/homelabfs/internal/fsapi"

// The operation-ID set s.ids (task q65; docs/spec/Durability/
// 03-reuse-trim-performance.md, "Operation IDs under Trim").
//
// The set keeps newUUID from issuing an ID that the journal or a
// reservation file already carries. It is not what stops a second apply:
// that is the receipt of a retained operation, and the per-kind
// precondition of one whose receipt was trimmed (Storage-core.md 6.1, D3).
//
// With Trim on the set is exactly what a restart builds from the retained
// journal and the reservation files (discover, scanReservations): the
// operation of every retained frame and of every reservation. An ID enters
// it when its frame is appended or its reservation is made, and leaves it
// when the last frame that carries it leaves the window (syncWindow), unless
// a reservation file still carries it. IDs that no frame header carries (a
// pin, a segment, a command refused before its first append) never enter:
// nothing would ever take them out. So the set holds at most
// Apply.MaxFrames + Limits.Reservations IDs, below newUUID's budget.
//
// With Trim off every issued ID stays, except those of a command refused
// before its first append (unused, task 2c5).

// issuedID records an ID newUUID hands out.
func (s *Service) issuedID(id fsapi.UUID) {
	if !s.config.Storage.Trim {
		s.ids[id] = true
	}
}

// journaledID records the operation of a frame appended to the journal.
func (s *Service) journaledID(id fsapi.UUID) {
	if s.config.Storage.Trim {
		s.ids[id] = true
	}
}

// reservedID records the reservation file of id by its operation. A file
// normally goes with its create (reservation_release.go, task vb5), but one
// whose unlink failed can outlive the frames, and a start refuses two files
// with one operation, so a trim must not forget it.
func (s *Service) reservedID(op fsapi.UUID, id fsapi.ObjectID) {
	s.ids[op] = true
	s.reserved[op] = reservation{id: id}
}

// forgetIDs drops operations that no retained frame carries, or no longer.
func (s *Service) forgetIDs(dropped []fsapi.UUID) {
	for _, id := range dropped {
		if _, held := s.reserved[id]; !held {
			delete(s.ids, id)
		}
	}
}
