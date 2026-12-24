package origintxn

import (
	"git.buetow.org/homelabfs/internal/journal/record"
)

// finish drives a decided transaction: every participant's install, the
// view barrier over positive evidence of every domain, COMPLETE, the one
// visibility advance, and the anchor's result.
func (t *txn) finish(s *Sequencer) (stepState, error) {
	for _, v := range t.participants {
		if t.installs[v] == nil && (t.skip == nil || *t.skip != v) {
			return t.install(s, v)
		}
	}
	switch {
	case t.barrier == nil:
		return t.viewBarrier(s)
	case t.complete == nil:
		return t.completed(s)
	case t.result == nil:
		bind, complete := t.bind.ref, t.complete.ref
		return t.phase(s, t.id.Request.Session.Anchor, func(h record.TxnSlot) any {
			return record.TxnResult{Header: h, ID: t.id, Claim: t.claim.ref, Bind: &bind, Complete: &complete, Outcome: t.outcome}
		}, func(p *protected) { t.terminal(s, p) })
	}
	return stepDone, nil
}

// install protects one participant's INSTALL and, for COMMIT, stages its
// redo in A's logical RAM projection. Nothing becomes visible here.
func (t *txn) install(s *Sequencer, volume record.UUID) (stepState, error) {
	i := record.TxnInstall{ID: t.id, Decision: t.decision.ref, DecisionSelected: t.decision.selected, DecisionResult: t.decision.result, Outcome: record.TxnAbort}
	if t.commit {
		i.Outcome, i.Prepared = record.TxnCommit, &t.prepares[volume].ref
	}
	return t.phase(s, volume, func(h record.TxnSlot) any {
		i.Header = h
		return i
	}, func(p *protected) {
		t.installs[volume] = p
		if !t.commit {
			return
		}
		s.cfg.Planner.Install(t.id, volume, t.plan.Redo[volume])
		if s.cfg.Bug == BugVisibility {
			s.cfg.Planner.Publish(t.id, s.generation+1)
		}
	})
}

// viewBarrier asks every domain once, waits for all positive evidence, then
// protects VIEW_BARRIER over the installs and the member cuts.
func (t *txn) viewBarrier(s *Sequencer) (stepState, error) {
	if !t.asked {
		t.asked = true
		for _, d := range s.cfg.Domains {
			s.out = append(s.out, Message{Kind: MsgDomain, From: s.cfg.Authority.Sequencer, Domain: d.ID, ID: t.id})
		}
	}
	if len(t.acks) < len(s.cfg.Domains) {
		return stepWait, nil
	}
	b := record.TxnViewBarrier{ID: t.id, Decision: t.decision.ref}
	for _, v := range t.participants {
		if p := t.installs[v]; p != nil {
			b.Installs = append(b.Installs, record.TxnInstallRef{Volume: v, Install: p.ref, Selected: p.selected})
		}
	}
	for _, v := range s.members() {
		cut := record.NormalCut{Volume: v, Selected: *s.prev}
		if p := t.installs[v]; p != nil {
			cut.Selected = p.selected
		}
		b.Cuts = append(b.Cuts, cut)
	}
	for _, d := range s.cfg.Domains {
		b.Domains = append(b.Domains, record.TxnDomain{Domain: d.ID, Kind: d.Kind, Evidence: t.acks[d.ID]})
	}
	t.cuts = b.Cuts
	return t.phase(s, s.members()[0], func(h record.TxnSlot) any {
		b.Header, b.Generation = h, s.visibility(h.Slot)
		t.generation = b.Generation // of this slot: a reissue has another one
		return b
	}, func(p *protected) { t.barrier = p })
}

// completed protects COMPLETE with the fixed outcome and only then advances
// the closure's visibility generation: the result-before-publication rule.
func (t *txn) completed(s *Sequencer) (stepState, error) {
	t.outcome = record.TxnOutcome{Outcome: record.TxnAborted, Code: t.code, Generation: t.generation}
	if t.commit {
		source := t.plan.Source
		t.outcome = record.TxnOutcome{Outcome: record.TxnCommitted, Source: &source, Replacement: t.plan.Replacement, Committed: t.cuts, Generation: t.generation}
	}
	return t.phase(s, s.members()[0], func(h record.TxnSlot) any {
		return record.TxnComplete{Header: h, ID: t.id, Decision: t.decision.ref, Barrier: t.barrier.ref, Outcome: t.outcome}
	}, func(p *protected) {
		t.complete = p
		s.generation = t.generation
		if t.commit {
			s.cfg.Planner.Publish(t.id, t.generation)
		} else {
			s.cfg.Planner.Discard(t.id)
		}
	})
}

// terminal records the protected anchor result and replies to the original
// origin. The reservation ends with the next step.
func (t *txn) terminal(s *Sequencer, p *protected) {
	t.result = p
	s.reply(t.req.Origin, t.lookup(t.id))
}
