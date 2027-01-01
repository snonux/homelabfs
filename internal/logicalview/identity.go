package logicalview

import (
	"context"
	"git.buetow.org/homelabfs/internal/fsapi"
)

// ReserveIdentity permanently reserves one immutable operation identity and,
// for creation, its chosen home allocation in the logical ledger. It performs
// no backing disk I/O. Recovery must preserve these reservations, even when no
// grant was selected. Exhaustion gates planning before publishing any effect.
func (s *Store) ReserveIdentity(ctx context.Context, claim fsapi.UUID, allocation fsapi.ObjectID) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.reservable(ctx, claim, allocation); err != nil {
		return err
	}
	s.reserve(claim, allocation)
	return nil
}

// PlanIdentity is what a planner calls for its plan's identities. With a permanent
// ledger it only checks them: Stage enters them, as the last step of a candidate that
// has passed every check, so a refused request costs no entry, however often it comes.
// Nothing is granted in between, and the caller stages one plan at a time. Otherwise it
// is ReserveIdentity.
func (s *Store) PlanIdentity(ctx context.Context, claim fsapi.UUID, allocation fsapi.ObjectID) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.reservable(ctx, claim, allocation); err != nil {
		return err
	}
	if s.config.Limits.Ledger == 0 {
		s.reserve(claim, allocation)
	}
	return nil
}

// AskLedger is the first question of a plan with a permanent ledger. A known ID is
// Stale whatever the request says now, so that a repeated CREATE does not end as
// Exists. A full ledger is NoSpace for every mutation, deletes included. Without a
// permanent ledger it says nothing.
func (s *Store) AskLedger(claim fsapi.UUID) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch l := s.config.Limits; {
	case l.Ledger == 0:
		return nil
	case s.ledger.state(claim) != 0:
		return fsapi.Stale
	case s.ledger.full(l.Ledger):
		return fsapi.NoSpace
	}
	return nil
}

// reservable reports whether claim and allocation are new and there is room for them.
func (s *Store) reservable(ctx context.Context, claim fsapi.UUID, allocation fsapi.ObjectID) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if s.closed || !claim.Valid() {
		return fsapi.Invalid
	}
	if s.replayed {
		return errReplayed
	}
	if s.ledger.state(claim) != 0 {
		return fsapi.Stale
	}
	if s.ledger.full(s.config.Limits.ledger()) {
		return fsapi.NoSpace
	}
	if allocation == (fsapi.ObjectID{}) {
		return nil
	}
	if !allocation.Valid() {
		return fsapi.Invalid
	}
	if s.config.namesObjects() && allocation.Allocation != claim { // here already, as what fails at Stage is tried again and holds up all others
		return errObjectName
	}
	if _, ok := s.visible.images[allocation.Home]; !ok {
		return fsapi.CrossDevice
	}
	if _, used := s.ledger.claimOf(allocation); used {
		return fsapi.Stale
	}
	return nil
}

func (s *Store) reserve(claim fsapi.UUID, allocation fsapi.ObjectID) {
	s.ledger.put(claim, 1)
	if allocation != (fsapi.ObjectID{}) {
		s.ledger.use(allocation, claim)
	}
}
