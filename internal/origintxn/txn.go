package origintxn

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// firstTerm is the coordinator term of a new transaction. Only a fenced
// closure recovery raises it (NewSuccessor).
const firstTerm uint64 = 1

// txn is one transaction's protected records, in A's RAM.
type txn struct {
	req          Request
	id           record.TxnID
	origin       record.Launch // the original durable origin, across recoveries
	recovered    bool          // a predecessor chain holds the claim
	term         uint64
	code         uint16   // of an ABORT
	adopted      *adopted // set when a predecessor chain fixed the outcome
	claim        *protected
	planned      bool
	plan         Plan
	reject       uint16
	participants []record.UUID
	skip         *record.UUID // BugPrepare: the participant left out
	bind, coord  *protected
	begins       map[record.UUID]*protected
	prepares     map[record.UUID]*protected
	decided      bool
	commit       bool
	cancel       bool
	decision     *protected
	installs     map[record.UUID]*protected
	asked        bool
	acks         map[record.UUID]record.Hash
	barrier      *protected
	generation   uint64
	cuts         []record.NormalCut
	complete     *protected
	result       *protected
	outcome      record.TxnOutcome
	tries        int
}

func txnID(original record.OriginalRequest) (record.TxnID, error) {
	b, err := record.EncodeOriginal(original)
	if err != nil {
		return record.TxnID{}, err
	}
	return record.TxnID{Request: original.ID, Digest: sha256.Sum256(b)}, nil
}

// Execute takes one request from the origin that received it. A known
// identity is answered from the anchor's index before any path resolution:
// the same bytes get the result or PENDING, other bytes ID_CONFLICT, and the
// original origin and effect stay fixed. A new identity under an OPEN
// session queues for the closure reservation.
func (s *Sequencer) Execute(r Request) {
	id, err := txnID(r.Original)
	if err != nil {
		s.reply(r.Origin, Reply{ID: record.TxnID{Request: r.Original.ID}, State: Unknown})
		return
	}
	retired, pending := s.unusable(id.Request)
	if retired {
		s.reply(r.Origin, Reply{ID: id, State: Retired})
		return
	}
	if t, ok := s.txns[id.Request]; ok {
		s.reply(r.Origin, t.lookup(id))
		return
	}
	if pending || !s.SessionOpen(id.Request.Session) {
		s.reply(r.Origin, Reply{ID: id, State: Unknown})
		return
	}
	t := newTxn(r, id)
	s.txns[id.Request] = t
	_ = s.submit(t) // refused answers it
}

func newTxn(r Request, id record.TxnID) *txn {
	return &txn{req: r, id: id, origin: r.Origin, term: firstTerm, code: uint16(fsapi.AbortRequested), begins: map[record.UUID]*protected{}, prepares: map[record.UUID]*protected{},
		installs: map[record.UUID]*protected{}, acks: map[record.UUID]record.Hash{}}
}

// lookup answers a retry from the transaction's protected state.
func (t *txn) lookup(id record.TxnID) Reply {
	reply := Reply{ID: t.id, State: Pending, Origin: t.origin}
	if id.Digest != t.id.Digest {
		reply.State = Conflict
		return reply
	}
	if t.result == nil {
		return reply
	}
	outcome := t.outcome
	reply.Outcome, reply.Result = &outcome, t.result.ref
	reply.State = map[uint8]State{record.TxnRejected: Rejected, record.TxnCommitted: Committed, record.TxnAborted: Aborted}[outcome.Outcome]
	return reply
}

func (s *Sequencer) reply(to record.Launch, r Reply) {
	s.out = append(s.out, Message{Kind: MsgReply, From: s.cfg.Authority.Sequencer, To: to, ID: r.ID, Reply: &r})
}

// Cancel asks for ABORT. It wins only before the decision candidate is
// fixed; afterwards the request waits for its outcome.
func (s *Sequencer) Cancel(id record.RequestID) bool {
	t, ok := s.txns[id]
	if !ok || t.decided || t.adopted != nil || t.reject != 0 || t.result != nil {
		return false
	}
	t.cancel = true
	return true
}

// AckDomain records one domain's positive barrier evidence for a
// transaction whose installs are all protected.
func (s *Sequencer) AckDomain(id record.RequestID, domain record.UUID, evidence record.Hash) error {
	t, ok := s.txns[id]
	known := slices.ContainsFunc(s.cfg.Domains, func(d Domain) bool { return d.ID == domain })
	if !ok || !known || !t.asked {
		return fmt.Errorf("origintxn: barrier acknowledgement for an unknown domain or transaction")
	}
	t.acks[domain] = evidence
	s.pump()
	return nil
}

// phase issues one phase grant of the transaction through its original
// origin and stores it once protected. NO_EFFECT leaves the phase unissued,
// so the next step issues the same content in a later slot.
func (t *txn) phase(s *Sequencer, volume record.UUID, build func(record.TxnSlot) any, store func(*protected)) (stepState, error) {
	if t.tries++; t.tries > s.phaseLimit() {
		return stepWait, fmt.Errorf("origintxn: transaction phases declined too often")
	}
	err := s.issue(t.req.Origin, volume, t.req.Operation, func(h record.TxnSlot) (any, error) { return build(h), nil }, func(p protected, committed bool) error {
		if committed {
			store(&p)
		}
		return nil
	})
	if s.waits(err) {
		t.tries--
	}
	return stepIssued, err
}

// step issues the next phase the protected records allow (the "Requires
// protected first" table of the phase rule).
func (t *txn) step(s *Sequencer) (stepState, error) {
	anchor := t.id.Request.Session.Anchor
	switch {
	case t.claim == nil:
		return t.phase(s, anchor, func(h record.TxnSlot) any {
			return record.TxnClaim{Header: h, ID: t.id, Session: s.sessions[t.id.Request.Session], Original: t.req.Original, Credentials: t.req.Credentials}
		}, func(p *protected) { t.claim = p })
	case !t.planned:
		t.resolve(s)
		return t.step(s)
	case t.reject != 0:
		return t.rejected(s)
	case t.bind == nil:
		return t.phase(s, anchor, func(h record.TxnSlot) any {
			return t.bindGrant(s, h)
		}, func(p *protected) { t.bound(s, p) })
	case t.decision == nil:
		return t.prepare(s)
	}
	return t.finish(s)
}

func (t *txn) bindGrant(s *Sequencer, h record.TxnSlot) record.TxnBind {
	return record.TxnBind{Header: h, ID: t.id, Claim: t.claim.ref, Affinity: s.affinity[t.id.Request.Session.Anchor], Coordinator: s.members()[0], Participants: t.participants,
		Intent: t.plan.Intent, Authorizations: t.plan.Authorizations, Credentials: t.req.Credentials}
}

// resolve runs the single path resolution after the protected claim. A
// request outside the installed closure or its affinity is a placement
// conflict: the first engine admits no closure join.
func (t *txn) resolve(s *Sequencer) {
	t.planned = true
	plan, code := s.cfg.Planner.Plan(t.id, t.req.Original, t.req.Credentials)
	members := s.members()
	if code == 0 {
		for _, v := range plan.Participants {
			if !slices.Contains(members, v) {
				code = fsapi.PlacementConflict
			}
		}
		if !s.affine(t) {
			code = fsapi.PlacementConflict
		}
	}
	if code != 0 {
		t.reject = uint16(code)
		return
	}
	t.plan = plan
	t.participants = slices.Clone(plan.Participants)
	for _, v := range []record.UUID{members[0], t.id.Request.Session.Anchor} {
		if !slices.Contains(t.participants, v) {
			t.participants = append(t.participants, v)
		}
	}
	slices.SortFunc(t.participants, func(a, b record.UUID) int { return bytes.Compare(a[:], b[:]) })
	if !t.fits(s) {
		t.reject = uint16(fsapi.ResourceLimit)
		return
	}
	if s.cfg.Bug == BugPrepare {
		t.skip = &t.participants[len(t.participants)-1]
	}
}

// affine reports that the closure's affinity is protected, for the session of t too.
func (s *Sequencer) affine(t *txn) bool {
	_, ok := s.affinity[t.id.Request.Session.Anchor]
	return ok && len(s.affinity) == len(s.members())
}

// rejected protects the REJECTED result of a preflight failure; no bind
// exists and nothing was staged.
func (t *txn) rejected(s *Sequencer) (stepState, error) {
	if t.result != nil {
		return stepDone, nil
	}
	t.outcome = record.TxnOutcome{Outcome: record.TxnRejected, Code: t.reject}
	return t.phase(s, t.id.Request.Session.Anchor, func(h record.TxnSlot) any {
		return record.TxnResult{Header: h, ID: t.id, Claim: t.claim.ref, Outcome: t.outcome}
	}, func(p *protected) { t.terminal(s, p) })
}

func (t *txn) bound(s *Sequencer, p *protected) {
	t.bind = p
	if s.cfg.Bug == BugResult {
		source := t.plan.Source
		s.reply(t.req.Origin, Reply{ID: t.id, State: Committed, Origin: t.req.Origin, Outcome: &record.TxnOutcome{Outcome: record.TxnCommitted, Source: &source}})
	}
}

func (t *txn) begin(s *Sequencer, volume record.UUID) (stepState, error) {
	coordinator := s.members()[0]
	return t.phase(s, volume, func(h record.TxnSlot) any {
		b := record.TxnBegin{Header: h, ID: t.id, Bind: t.bind.ref, Role: record.TxnRoleCoordinator, Coordinator: coordinator, Term: t.term,
			Participants: t.participants, Affinity: s.affinity[t.id.Request.Session.Anchor], Authorizations: t.plan.Authorizations}
		if volume != coordinator {
			b.Role, b.Begin = record.TxnRoleParticipant, &t.coord.ref
		}
		return b
	}, func(p *protected) {
		t.begins[volume] = p
		if volume == coordinator {
			t.coord = p
		}
	})
}

// prepare issues the begins, each participant's prepare and the decision.
// A cancel seen before the decision is issued turns it into ABORT; once the
// candidate is fixed, a reissue keeps its term and outcome.
func (t *txn) prepare(s *Sequencer) (stepState, error) {
	if t.coord == nil {
		return t.begin(s, s.members()[0])
	}
	for _, v := range t.participants {
		if t.begins[v] == nil {
			return t.begin(s, v)
		}
	}
	if t.adopted != nil && !t.adopted.commit {
		t.decided = true // no participant prepares for an ABORT
	}
	for _, v := range t.participants {
		if t.decided || t.cancel || t.prepares[v] != nil || t.skip != nil && *t.skip == v {
			continue
		}
		redo := t.plan.Redo[v]
		digest, err := record.TxnRedoDigest(redo)
		if err != nil {
			return stepWait, err
		}
		return t.phase(s, v, func(h record.TxnSlot) any {
			return record.TxnPrepared{Header: h, ID: t.id, Begin: t.begins[v].ref, Coordinator: s.members()[0], Term: t.term, Redo: redo, RedoSHA256: digest}
		}, func(p *protected) { t.prepares[v] = p })
	}
	if !t.decided {
		t.decided, t.commit = true, !t.cancel
	}
	return t.decide(s)
}

func (t *txn) decide(s *Sequencer) (stepState, error) {
	d := record.TxnDecision{ID: t.id, Begin: t.coord.ref, Term: t.term, Outcome: record.TxnAbort, Code: t.code}
	if t.commit {
		d.Outcome, d.Code = record.TxnCommit, 0
		for _, v := range t.participants {
			p := t.prepares[v]
			if p == nil {
				continue
			}
			digest, err := record.TxnRedoDigest(t.plan.Redo[v])
			if err != nil {
				return stepWait, err
			}
			d.Prepares = append(d.Prepares, record.TxnPrepareRef{Volume: v, Prepared: p.ref, Selected: p.selected, RedoSHA256: digest})
		}
	}
	return t.phase(s, s.members()[0], func(h record.TxnSlot) any {
		d.Header = h
		return d
	}, func(p *protected) { t.decision = p })
}
