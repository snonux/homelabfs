package origintxn

import (
	"bytes"
	"slices"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// This file is A's read-only view for the service that embeds it (W7). It
// changes no phase rule.

// Cut returns a copy of the last selected cut, nil before the first slot.
// Inside Planner.Publish it is the protected COMPLETE's own cut.
func (s *Sequencer) Cut() *record.SelectedRef {
	if s.prev == nil {
		return nil
	}
	cut := *s.prev
	return &cut
}

// Frame returns a copy of one exact frame A retains, or of the receipt of a
// transaction that an earlier authority finished.
func (s *Sequencer) Frame(ref record.NormalRef) ([]byte, bool) {
	raw, ok := s.frames[ref]
	if !ok {
		raw, ok = s.past[ref]
	}
	return bytes.Clone(raw), ok
}

// SessionOpen reports a protected OPEN session that is not closing or CLOSED.
func (s *Sequencer) SessionOpen(session fsapi.SessionID) bool { return s.Session(session).Open }

// AffinityOpen reports a protected affinity on every member.
func (s *Sequencer) AffinityOpen() bool { return len(s.affinity) == len(s.members()) }

// AffinityOpening reports that records of the affinity are under way.
func (s *Sequencer) AffinityOpening() bool { return s.copies > 0 }

// Progress is how far one known request has come. Claimed is false until its
// claim is protected, by this chain or an earlier one. Stage is zero then and once the reply is terminal.
// Commit reports a protected COMMIT that is not terminal yet.
type Progress struct {
	Reply   Reply
	Claimed bool
	Stage   fsapi.TransactionStage
	Commit  bool
}

// Progress reads one request's state from A's index. It executes nothing.
func (s *Sequencer) Progress(id record.RequestID) (Progress, bool) {
	t, ok := s.txns[id]
	if !ok {
		return Progress{}, false
	}
	p := Progress{Reply: t.lookup(t.id), Claimed: t.claim != nil || t.recovered}
	switch {
	case t.result != nil:
	case t.adopted != nil:
		p.Claimed, p.Commit = true, t.adopted.commit
		p.Stage = fsapi.Deciding
		if p.Commit {
			p.Stage = fsapi.Installing
		}
	case t.claim == nil:
		if t.recovered {
			p.Stage = fsapi.Claimed
		}
	case t.decision != nil && t.commit:
		p.Stage, p.Commit = fsapi.Installing, true
	case t.decided:
		p.Stage = fsapi.Deciding
	case t.coord != nil:
		p.Stage = fsapi.Preparing
	case t.bind != nil:
		p.Stage = fsapi.Bound
	default:
		p.Stage = fsapi.Claimed
	}
	return p, true
}

// Members lists the closure's volumes in the authority's order; the first is
// the coordinator of every transaction.
func (s *Sequencer) Members() []record.UUID { return slices.Clone(s.members()) }
