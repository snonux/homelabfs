package logicalview

import (
	"context"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/storage"
)

// TransactionReservation is the single all-origin transaction of a view. A
// transaction occupies many slots of the closure's order and becomes visible
// at one of them (its protected COMPLETE), so it does not fit the one-slot
// Stage/Select/Publish path. The view has one pending thing: while a reservation
// exists, no ordinary candidate, second transaction or recovery export is admitted.
//
// The order is ReserveTransaction, Prepare, Gate, then Publish or Discard, and
// Release once the result of the request is protected.
// Everything that can fail for lack of capacity fails in the first two, before
// the caller admits the request. The caller owns the protocol: this type proves
// neither the decision nor its protection; the Verifier does, in the
// TransactionPublished phase.
type TransactionReservation struct {
	store      *Store
	claim      fsapi.UUID
	operations []storage.Operation
	next       *version
	gated      bool
	ended      bool // published or discarded: only Release is left
	drained    chan struct{}
}

// TransactionPublication is the evidence of one protected COMPLETE. Cut is
// COMPLETE's own selected certificate, Complete and Selection the exact
// creator bytes of its phase grant and of that certificate. Acks must equal
// the complete current domain inventory.
type TransactionPublication struct {
	Cut                 record.SelectedRef
	Complete, Selection []byte
	Acks                []Domain
}

// AdmitsTransactions says by name why this view can never reserve one, or nil.
func (s *Store) AdmitsTransactions() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch {
	case s.closed:
		return fsapi.Unavailable
	case s.config.NamelessEnd && !s.config.namesObjects():
		return errNamelessTransactions
	}
	return nil
}

// ReserveTransaction excludes every ordinary candidate and every other transaction of the
// view for claim; beside one of them it is Busy. Each needs the Machine's turn first, so
// they never meet: this is a second lock. Reads continue until Gate. It refuses
// a claim identity the view already knows. A full permanent ledger ends all writing,
// so then a full object part refuses it too, although it creates no object.
func (s *Store) ReserveTransaction(ctx context.Context, claim fsapi.UUID) (*TransactionReservation, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	switch {
	case s.closed || s.replayed:
		return nil, fsapi.Unavailable
	case s.config.NamelessEnd && !s.config.namesObjects():
		return nil, errNamelessTransactions
	case !claim.Valid():
		return nil, fsapi.Invalid
	case s.transaction != nil || s.pending != nil || s.selected != s.visible:
		return nil, fsapi.Busy
	case s.ledger.state(claim) != 0:
		return nil, fsapi.Stale
	}
	if err := s.fullForTransaction(); err != nil {
		return nil, err
	}
	if err := s.verify(ctx, ReadObservation, Stage{}, Evidence{}); err != nil {
		return nil, err
	}
	s.transaction = &TransactionReservation{store: s, claim: claim, drained: make(chan struct{})}
	return s.transaction, nil
}

func (s *Store) fullForTransaction() error {
	l := s.config.Limits
	switch {
	case s.ledger.operations() >= l.ledger() || l.Ledger > 0 && s.ledgerFull(l.Ledger):
		return fsapi.NoSpace
	case len(s.versions) >= l.Versions:
		return ErrFull
	}
	return nil
}

// RoomForTransaction says by name why ReserveTransaction would refuse for want of room,
// or nil. It does not ask about what has the view now: whoever has the Machine's turn
// finds nothing there, or its own reservation, and nobody uses up the room meanwhile.
// ErrReceipts is a hint: the transaction may fit, and who expects no retirement goes on.
func (s *Store) RoomForTransaction() error {
	if err := s.AdmitsTransactions(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.transaction != nil {
		return nil
	}
	if err := s.fullForTransaction(); err != nil {
		return err
	}
	if s.receiptsFill() {
		s.crowded, s.told = true, true
		return ErrReceipts
	}
	return nil
}

// Images returns owned copies of the visible images the transaction plans
// against. The reservation keeps them current until it ends.
func (r *TransactionReservation) Images(ctx context.Context) ([]storage.Image, error) {
	r.store.mu.Lock()
	defer r.store.mu.Unlock()
	if err := r.current(ctx); err != nil {
		return nil, err
	}
	var out []storage.Image
	for _, volume := range r.store.config.Authority.Volumes {
		out = append(out, storage.CopyImage(r.store.visible.images[volume.Volume].Image))
	}
	return out, nil
}

// Prepare projects the complete effect, at most one operation per home, and
// keeps the result unselected and invisible. It consumes the claim identity. A
// creation or a reclamation is no part of a rename or link and is refused.
func (r *TransactionReservation) Prepare(ctx context.Context, operations []storage.Operation) error {
	s := r.store
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := r.current(ctx); err != nil {
		return err
	}
	if r.next != nil {
		return fsapi.Stale
	}
	if err := r.bound(operations); err != nil {
		return err
	}
	s.pass = false // used, also by one that has no room
	next, err := s.project(ctx, operations)
	if err != nil {
		return err
	}
	for _, op := range operations {
		r.operations = append(r.operations, storage.CopyOperation(op))
	}
	r.next = next
	if s.ledger.tops == nil {
		s.ledger.put(r.claim, 3)
	} else { // it would be a row by itself. What keeps a request from coming twice is its session, as in the view of a successor
		s.ledger.entered++ // but A keeps its answer like any other
	}
	return nil
}

// bound limits the retained operations and, before anything is decided, the
// evidence that Publish will have to pass to the verifier.
func (r *TransactionReservation) bound(operations []storage.Operation) error {
	s, l := r.store, r.store.config.Limits
	authority, err := record.EncodeNormalAuthority(s.config.Authority)
	if err != nil {
		return err
	}
	if 2*int64(len(authority))+int64(len(s.config.Authority.Volumes))*1024+int64(len(s.config.Domains))*64+4096 > l.MaxClaimBytes {
		return fsapi.NoSpace
	}
	homes, total := map[fsapi.UUID]bool{}, int64(0)
	for _, op := range operations {
		if op.ID != r.claim || homes[op.Position.Volume] {
			return fsapi.Stale
		}
		homes[op.Position.Volume] = true
		total += int64(len(op.Data)) + int64(len(op.Objects)+len(op.Entries))*512
		for _, c := range op.Objects {
			if c.Before == 0 {
				return fsapi.Unsupported
			}
			total += int64(len(c.After.References))*512 + int64(len(c.After.Text))
		}
		if op.Kind == storage.Reclaim || op.Kind == storage.HandlePin || op.Kind == storage.HandleRelease {
			return fsapi.Unsupported
		}
		if total > l.MaxClaimBytes {
			return fsapi.NoSpace
		}
	}
	return nil
}

// Gate stops new observations and returns a channel that closes when the last
// open one has ended. It is idempotent. The gate stays shut until Publish
// succeeds or Discard.
func (r *TransactionReservation) Gate() <-chan struct{} {
	r.store.mu.Lock()
	defer r.store.mu.Unlock()
	if !r.ended {
		r.gated = true
		r.store.signalDrained()
	}
	return r.drained
}

// Publish makes the prepared effect visible at COMPLETE's cut, in one step, and
// reopens the gate. The reservation stays until Release.
// Any refusal leaves the previous cut in place and, once gated, unreadable.
func (r *TransactionReservation) Publish(ctx context.Context, p TransactionPublication) error {
	s := r.store
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := r.current(ctx); err != nil {
		return err
	}
	if r.next == nil || !r.gated || s.readers != 0 {
		return fsapi.Busy
	}
	if !validCut(p.Cut) || p.Cut.Slot.Authority != s.hash || p.Cut.Slot.Sequencer != s.config.Authority.Sequencer || s.selected.cut != nil && p.Cut.Slot.Serial <= s.selected.cut.Slot.Serial {
		return fsapi.Stale
	}
	if len(p.Complete) == 0 || len(p.Selection) == 0 || !sameDomains(p.Acks, s.config.Domains) {
		return fsapi.Unavailable
	}
	stage := Stage{Slot: p.Cut.Slot, Previous: s.selected.cut, Claim: r.claim, Operations: r.operations}
	if err := s.verify(ctx, TransactionPublished, stage, Evidence{Selected: p.Cut, Proof: p.Complete, Result: p.Selection, Acks: p.Acks}); err != nil {
		return err
	}
	r.next.cut = cloneCut(&p.Cut)
	s.versions = append(s.versions, r.next)
	s.selected, s.visible = r.next, r.next
	s.used.Store(s.visible.bytes + 1)
	s.frontiers.Selected, s.frontiers.Visible = cloneCut(&p.Cut), cloneCut(&p.Cut)
	s.shown.Store(cloneCut(&p.Cut))
	r.ended, r.gated = true, false
	return nil
}

// Discard drops the effect and reopens the gate. Only a rejected or a
// protected ABORT outcome allows it. The reservation stays until Release. After
// Publish it changes nothing in the view.
func (r *TransactionReservation) Discard() {
	r.store.mu.Lock()
	defer r.store.mu.Unlock()
	r.ended, r.gated, r.next, r.operations = true, false, nil, nil
}

// Release ends a published or discarded reservation. The caller has protected
// the request's result: until then the chain is not at rest, and neither an
// export nor the next transaction may start.
func (r *TransactionReservation) Release() error {
	r.store.mu.Lock()
	defer r.store.mu.Unlock()
	if r.store.transaction != r {
		return fsapi.Stale
	}
	if !r.ended {
		return fsapi.Busy
	}
	r.store.transaction = nil
	return nil
}

func (r *TransactionReservation) current(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if r.ended { // until then it is the store's one, which it keeps open
		return fsapi.Stale
	}
	return nil
}

// gated reports whether a transaction has stopped new observations.
func (s *Store) gated() bool { return s.transaction != nil && s.transaction.gated }

// signalDrained closes the gate's channel once no observation is open.
func (s *Store) signalDrained() {
	if s.gated() && s.readers == 0 {
		select {
		case <-s.transaction.drained:
		default:
			close(s.transaction.drained)
		}
	}
}

// AuthorityHash names the installed authority every cut of this view binds.
func (s *Store) AuthorityHash() record.Hash { return s.hash }
