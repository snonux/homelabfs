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
	// StartupWaiting: etcd is unreachable; WAITING(coordination).
	StartupWaiting
	// StartupQuarantined: the stream evidence is above the control root, the
	// grant is crossed with the floor, or the floor is damaged.
	StartupQuarantined
)

// Startup completes a volume's startup floor from its loaded control-root
// floor, the Promise of every close report and equivalent in the node's own
// verified origin streams (stream), and one linearizable grant read. Only
// after StartupReady or StartupRecoveryOnly do Promise and Closed admit the
// volume. It may be called again (for example after WAITING).
func (s *Store) Startup(ctx context.Context, l Lineage, stream []record.TransitionPromise, grants GrantReader) (StartupState, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.usable(); err != nil {
		return StartupWaiting, err
	}
	if l.Cluster != s.cfg.Cluster || l.Generation != s.cfg.Generation || !l.valid() {
		return StartupWaiting, ErrForeignGeneration
	}
	v := s.volume(l)
	if v.quarantined != nil {
		return StartupQuarantined, v.quarantined
	}
	if err := streamAboveRoot(l, v.floor, stream); err != nil {
		v.quarantined, v.complete = err, false
		return StartupQuarantined, err
	}
	if grants == nil {
		return StartupWaiting, nil
	}
	a, err := grants.GetGrant(ctx, l.Volume)
	if errors.Is(err, coord.ErrNotFound) {
		v.complete = true
		return StartupReady, nil
	}
	if err != nil {
		return StartupWaiting, nil
	}
	return s.applyGrant(ctx, l, v, a)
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
		return StartupQuarantined, v.quarantined
	}
	ef, tf := v.floor.Effective()
	switch {
	case h.Epoch <= ef && h.CoordinatorTerm <= tf:
		v.complete = true
		return StartupReady, nil
	case h.Epoch <= ef || h.CoordinatorTerm <= tf:
		v.quarantined = quarantine(l, "grant counters crossed with the floor")
		return StartupQuarantined, v.quarantined
	}
	c := Counter{Lineage: l, Configuration: h.Configuration, Epoch: h.Epoch, Term: h.CoordinatorTerm,
		GrantRevision: uint64(a.Revision), PolicyRevision: uint64(g.PolicyRevision)}
	b, err := encodeCounterFile(c)
	if err != nil {
		v.quarantined = quarantine(l, err.Error())
		return StartupQuarantined, v.quarantined
	}
	if err := s.writeEntry(ctx, l, counterName(c.Epoch, c.Term), b); err != nil {
		return StartupWaiting, s.fail(err)
	}
	v.floor.Counter, v.complete = &c, true
	return StartupRecoveryOnly, nil
}
