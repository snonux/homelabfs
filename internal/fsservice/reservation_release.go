package fsservice

import (
	"context"
	"log"

	"git.buetow.org/homelabfs/internal/failpoint"
	"git.buetow.org/homelabfs/internal/fsapi"
)

// Removal of reservation files (task vb5; the argument for every crash point
// is docs/spec/Durability/02-journal-verification-and-limits.md, "Removal of
// reservation files").
//
// A reservation file keeps the identity of a create from being drawn again
// until something durable names it. Once the create's frames are synced the
// journal does, and once they are applied the catalog does too, for good:
// as an object or as a retired descriptor. The file is then unlinked at
// once. That unlink is not synced on its own: the next reserve syncs the
// directory, and a file a crash brings back is removed by the next start.
//
// This holds in the disposable validation profile only, where the local
// journal is the one copy. With a Protocol a partner may hold a frame the
// local journal lost, so every file stays, as before.

// reservation is one complete reservation file.
type reservation struct {
	id fsapi.ObjectID
	// journaled: a retained frame carries the operation.
	journaled bool
}

// releasesReservations reports whether this service removes reservations.
func (s *Service) releasesReservations() bool { return s.config.Validation != nil }

// released is called when the create that reserved op ended without blocking
// the service: journaled when its MUTATION and COMMIT are synced and applied,
// not journaled when it was refused before its first frame. A failed unlink
// leaves the file for the next start and counts until then; the create's
// own outcome stands.
func (s *Service) released(ctx context.Context, op fsapi.UUID, journaled bool) {
	r, ok := s.reserved[op]
	if !ok || !s.releasesReservations() || s.State() == Blocked {
		return
	}
	r.journaled = journaled
	s.reserved[op] = r
	if journaled && s.config.Storage.Trim {
		// The catalog holds the identity now and reserve asks it, so memory
		// does not grow with the creates. With Trim off the journal, which
		// bounds this set, names every identity.
		delete(s.allocations, r.id)
	}
	if err := s.unlinkReservation(ctx, r.id); err != nil {
		s.kept.Add(1)
		s.logReservation("fsservice: reservation %s kept until the next start: %v", reservationName(r.id), err)
		return
	}
	s.forgetReservation(op)
}

// releaseReservations removes every reservation file a start found, in one
// pass with one directory sync (at most Limits.Reservations files). New
// calls it when the journal it read is synced (segment.NewWriter) and the
// catalog is open, before the first command: no create is in flight, so
// each identity is in the journal, in the catalog, or was never used.
//
// A failed unlink or directory sync does not refuse the start: the file
// harms nothing. It is logged and counted, and its identity and operation
// stay taken until a start removes it. Until the directory is synced no
// removal is proven, so a failed sync keeps every one of them; a later sync
// does not prove an earlier failed one. Only an ended context is an error.
func (s *Service) releaseReservations(ctx context.Context) error {
	if len(s.reserved) == 0 || !s.releasesReservations() {
		return nil
	}
	var unlinked []fsapi.UUID
	var failed error
	for op, r := range s.reserved {
		if err := s.unlinkReservation(ctx, r.id); err != nil {
			failed = err
			continue
		}
		unlinked = append(unlinked, op)
	}
	if len(unlinked) != 0 {
		if err := s.syncReservations(ctx); err != nil {
			failed, unlinked = err, nil
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	for _, op := range unlinked {
		s.forgetReservation(op)
	}
	if failed != nil {
		s.kept.Store(int64(len(s.reserved)))
		s.logReservation("fsservice: start: %d reservation files kept until the next start, the last error: %v", len(s.reserved), failed)
	}
	return nil
}

func (s *Service) logReservation(format string, args ...any) {
	logf := s.config.Logf
	if logf == nil {
		logf = log.Printf
	}
	logf(format, args...)
}

// unlinkReservation removes the file of id.
func (s *Service) unlinkReservation(ctx context.Context, id fsapi.ObjectID) error {
	if err := s.point(ctx, failpoint.ReservationBeforeRemove); err != nil {
		return err
	}
	if err := s.config.Reservations.Unlink(ctx, reservationName(id)); err != nil {
		return err
	}
	return s.point(ctx, failpoint.ReservationAfterRemove)
}

// forgetReservation drops what only a removed file kept in memory, so the
// sets stay what the next start builds.
func (s *Service) forgetReservation(op fsapi.UUID) {
	r := s.reserved[op]
	delete(s.reserved, op)
	if !r.journaled {
		// No retained frame carries the operation or the identity: the
		// catalog holds the identity, or it was never used.
		delete(s.ids, op)
		delete(s.allocations, r.id)
	}
}

// syncReservations makes the reservation directory's names durable: a new
// file and every removal before it.
func (s *Service) syncReservations(ctx context.Context) error {
	if err := s.config.Reservations.SyncDir(ctx, "."); err != nil {
		return err
	}
	return s.point(ctx, failpoint.ReservationDirSynced)
}
