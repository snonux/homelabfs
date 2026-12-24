package origintxn

import (
	"errors"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/selection"
)

// Adopter is the Planner of a successor. NewSuccessor calls Adopt instead of
// Plan for a transaction whose outcome is fixed, before it returns. It holds the
// closure until the result is protected again. A reader may already have seen
// the effect of a COMMIT, so until Publish the view must admit no reader; an
// ABORT ends in Discard and has no effect to prepare.
type Adopter interface {
	Planner
	Adopt(id record.TxnID, plan Plan, commit bool) error
	// Abandon gives up an adopted ABORT whose first run was taken back: nothing holds the
	// closure for it any more, and the next Recover aborts it again.
	Abandon(id record.TxnID)
}

// adopted is the outcome a predecessor chain fixed for a transaction.
type adopted struct{ commit bool }

// NewSuccessor returns A of the authority r was recovered for. It answers the
// finished transactions from their old results, and protects again, ahead of
// every new request, the sessions with their floors, the affinity and the open
// transaction.
//
// The old chain cannot be continued. Its selections and acceptances were RAM,
// a graph accepts a phase only behind fully protected parents, and a slot names
// one authority. The successor therefore issues each record again in its own
// chain, with the claimed identity, the operation, the bound plan, the prepared
// redo and the decided outcome unchanged, in a term above every term seen. It
// is their origin itself, so resumption waits for no third node; replies keep
// naming the original one. The chain's Baseline binds the history it rests on.
//
// A history starts one successor, also if that fails below: ErrStarted refuses
// a second one, which would not know what the first has answered.
func NewSuccessor(cfg Config, r *Recovered) (*Sequencer, error) {
	if r == nil {
		return nil, errors.New("origintxn: a successor needs its recovered history")
	}
	cfg.Baseline = r.baseline
	s, err := NewSequencer(cfg)
	if err != nil {
		return nil, err
	}
	if s.hash != r.successor {
		return nil, fmt.Errorf("%w: the history was recovered for another authority", ErrRole)
	}
	if cfg.Order != nil && cfg.Order.Base() < r.generation {
		return nil, fmt.Errorf("%w: the order's generations do not go on from the recovered one", ErrUnsupported)
	}
	if !r.started.CompareAndSwap(false, true) {
		return nil, ErrStarted
	}
	s.generation, s.past = r.generation, r.frames
	if n := len(r.predecessors); n > 0 {
		s.predecessors = slices.Clone(r.predecessors[n-1:])
	}
	self := cfg.Authority.Sequencer
	for _, x := range r.sessions {
		if len(x.floors) > 0 || x.closed != nil {
			s.retired[x.id] = &retirement{floor: x.floor(), target: x.floor(), closing: x.closed != nil, closed: x.closed != nil}
		}
	}
	for _, old := range r.transactions {
		if retired, _ := s.unusable(old.ID.Request); retired {
			continue
		}
		t := newTxn(Request{Origin: self, Operation: old.Operation, Original: old.Original, Credentials: old.Creds}, old.ID)
		t.origin, t.recovered = old.Origin, true
		s.txns[old.ID.Request] = t
		if old.Outcome != nil {
			t.outcome, t.result = *old.Outcome, &protected{ref: old.Result}
			continue
		}
		t.term = old.Term + 1
		if old.Action != selection.TxnContinue {
			t.adopt(old)
			planner, ok := cfg.Planner.(Adopter)
			if !ok {
				return nil, fmt.Errorf("%w: the planner cannot adopt an outcome", ErrUnsupported)
			}
			if err := planner.Adopt(old.ID, t.plan, old.Commit); err != nil {
				return nil, fmt.Errorf("adopt request %d: %w", old.ID.Request.Number, err)
			}
		}
		s.resuming = append(s.resuming, t)
	}
	// All of it is one run and the first turn of the closure.
	if err := s.together(true, func() error { return s.protectAgain(r) }); err != nil {
		return nil, err
	}
	return s, s.err
}

func (s *Sequencer) protectAgain(r *Recovered) error {
	self := s.cfg.Authority.Sequencer
	for _, x := range r.sessions {
		if err := s.OpenSession(self, x.operation, x.id, x.creds); err != nil {
			return err
		}
		for _, f := range x.floors {
			if err := s.queueFloor(self, f.operation, x.id, f.floor); err != nil {
				return err
			}
		}
		if x.closed != nil {
			if err := s.queueClose(self, *x.closed, x.id); err != nil {
				return err
			}
		}
	}
	if len(r.affinity) > 0 {
		if err := s.PublishAffinity(self, r.affinity); err != nil {
			return err
		}
	}
	for _, t := range s.resuming {
		if err := s.enqueue(t); err != nil {
			return err
		}
	}
	return nil
}

func (t *txn) adopt(old *RecoveredTransaction) {
	t.adopted = &adopted{commit: old.Commit}
	t.planned, t.plan, t.participants = true, old.Plan, slices.Clone(old.Plan.Participants)
	if !old.Commit {
		t.code = old.Code
	}
}

// Resuming reports whether an adopted transaction is still open. Until it is
// false the successor must not serve reads of the closure.
func (s *Sequencer) Resuming() bool {
	return slices.ContainsFunc(s.resuming, func(t *txn) bool { return t.result == nil })
}
