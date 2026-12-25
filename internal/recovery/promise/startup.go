package promise

import (
	"bytes"
	"context"
	"errors"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// StartupState is the result of completing one volume's startup floor (P3).
type StartupState uint8

const (
	// StartupReady: the floor is complete and at least the grant.
	StartupReady StartupState = iota + 1
	// StartupRecoveryOnly: the grant was above the disk floor (an older disk
	// or a missed transition); a counter floor was written and every older
	// authority is closed. The node continues only as a recovery participant.
	StartupRecoveryOnly
	// StartupWaiting: etcd is unreachable; WAITING(coordination). With an
	// error it is not known to pass by itself (ErrGrantDenied, ErrGrantUnreadable).
	StartupWaiting
	// StartupQuarantined: the stream evidence is above the control root, the
	// grant is crossed with the floor, or the floor is damaged.
	StartupQuarantined
)

// Startup completes a volume's startup floor from its loaded control-root
// floor, the Promise of every close report and equivalent in the node's own
// verified origin streams (stream), and one linearizable grant read. Only
// after StartupReady or StartupRecoveryOnly do Promise and Closed admit the
// volume. It may be called again, after WAITING with or without an error. Its
// error is that of this one read; the name of a failure that needs a person
// stays in Unread and in ErrIncomplete until a read is answered. The grant read
// runs without the store lock; the floor checks are repeated after it.
func (s *Store) Startup(ctx context.Context, l Lineage, stream []record.TransitionPromise, grants GrantReader) (StartupState, error) {
	return s.startup(ctx, l, stream, grants, func() bool { s.mu.Lock(); return true })
}

// ErrWriting: another call has the store, most likely over a sync, and TryStartup does not wait.
var ErrWriting = errors.New("promise: the store is being written")

// TryStartup is Startup for a caller that waits for no other write (C69). It is ErrWriting where Startup
// would wait, and may be called again; a grant that it read is lost then.
func (s *Store) TryStartup(ctx context.Context, l Lineage, stream []record.TransitionPromise, grants GrantReader) (StartupState, error) {
	return s.startup(ctx, l, stream, grants, s.mu.TryLock)
}

func (s *Store) startup(ctx context.Context, l Lineage, stream []record.TransitionPromise, grants GrantReader, lock func() bool) (StartupState, error) {
	if !lock() {
		return StartupWaiting, ErrWriting
	}
	_, st, err := s.startupCheckLocked(l, stream)
	s.mu.Unlock()
	if st != 0 || err != nil {
		return st, err
	}
	if grants == nil {
		return StartupWaiting, nil
	}
	a, err := grants.GetGrant(ctx, l.Volume)
	missing := errors.Is(err, coord.ErrNotFound)
	waiting, unread := err != nil && !missing, grantError(l.Volume, err)
	if !lock() {
		return StartupWaiting, ErrWriting
	}
	defer s.mu.Unlock()
	v, st, err := s.startupCheckLocked(l, stream)
	if st != 0 || err != nil {
		return st, err
	}
	if v.unread != unread && (unread != nil || !waiting) { // a plain wait after a named error answers nothing
		v.unread = unread
		s.publish()
	}
	if waiting {
		return StartupWaiting, unread
	}
	if missing {
		v.complete = true
		s.publish()
		return StartupReady, nil
	}
	return s.applyGrant(ctx, l, v, a)
}

// startupCheckLocked validates the lineage and the stream evidence. A
// nonzero state is a final answer.
func (s *Store) startupCheckLocked(l Lineage, stream []record.TransitionPromise) (*volumeState, StartupState, error) {
	if err := s.usable(); err != nil {
		return nil, StartupWaiting, err
	}
	if l.Cluster != s.cfg.Cluster || l.Generation != s.cfg.Generation || !l.valid() {
		return nil, StartupWaiting, ErrForeignGeneration
	}
	v := s.volume(l)
	if v.quarantined != nil {
		return nil, StartupQuarantined, v.quarantined
	}
	if err := streamAboveRoot(l, v.floor, stream); err != nil {
		v.quarantined, v.complete = err, false
		s.publish()
		return nil, StartupQuarantined, err
	}
	return v, 0, nil
}

// streamAboveRoot quarantines when a stream evidence copy is above the root,
// or at the root's counters with different bytes: the write order (root
// before stream) rules both out unless the root was damaged or rolled back.
func streamAboveRoot(l Lineage, f Floor, stream []record.TransitionPromise) error {
	ef, tf := f.Effective()
	for _, p := range stream {
		if p.Epoch > ef || p.Term > tf {
			return quarantine(l, "stream promise above the control root")
		}
		if p.Epoch == ef && p.Term == tf {
			body, err := record.EncodeTransitionPromise(p)
			if err != nil || !f.promiseAtTop() || !bytes.Equal(body, f.PromiseBytes) {
				return quarantine(l, "stream promise differs from the control root")
			}
		}
	}
	return nil
}

// applyGrant compares a grant to the floor and writes a counter floor when
// the grant is strictly higher in both counters.
func (s *Store) applyGrant(ctx context.Context, l Lineage, v *volumeState, a coord.Allocation) (StartupState, error) {
	g, h := a.Grant, a.Grant.History
	if g.Cluster != l.Cluster || g.Volume != l.Volume || h.Generation != l.Generation || a.Revision <= 0 || g.PolicyRevision < 0 {
		v.quarantined = quarantine(l, "grant names another lineage")
		s.publish()
		return StartupQuarantined, v.quarantined
	}
	ef, tf := v.floor.Effective()
	switch {
	case h.Epoch <= ef && h.CoordinatorTerm <= tf:
		v.complete = true
		s.publish()
		return StartupReady, nil
	case h.Epoch <= ef || h.CoordinatorTerm <= tf:
		v.quarantined = quarantine(l, "grant counters crossed with the floor")
		s.publish()
		return StartupQuarantined, v.quarantined
	}
	c := Counter{Lineage: l, Configuration: h.Configuration, Epoch: h.Epoch, Term: h.CoordinatorTerm,
		GrantRevision: uint64(a.Revision), PolicyRevision: uint64(g.PolicyRevision)}
	b, err := encodeCounterFile(c)
	if err != nil {
		v.quarantined = quarantine(l, err.Error())
		s.publish()
		return StartupQuarantined, v.quarantined
	}
	if err := s.writeEntry(ctx, l, counterName(c.Epoch, c.Term), b); err != nil {
		return StartupWaiting, s.fail(err)
	}
	v.floor.Counter, v.complete = &c, true
	s.publish() // the counter file and its directory are synced
	return StartupRecoveryOnly, nil
}
