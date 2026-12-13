package selection

import (
	"bytes"
	"fmt"
	"sort"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// Transaction decision recovery (task SN24; docs/spec/Takeover.md, "Promise
// and history-selection rules", the per-slot rules for a transaction
// DECISION, and "SN24 implementation decisions").
//
// In the all-origin format every transaction record is one phase grant in
// one slot (normal3 kinds 40-53). Select resolves those slots exactly like
// ordinary ones: PhaseOf adapts a phase grant, a durable COMMIT choice is
// adopted and an unchosen grant is NO_EFFECT only under its origin's own
// sealed report. SelectTransactions then reads the resolved cut per
// transaction. It is pure and never chooses by a timeout, a vote, a newest
// timestamp or a largest position.

// TxnPhase is one verified transaction phase grant of the survey. Payload is
// the decoded record payload (a record.Txn* value).
type TxnPhase struct {
	Ref     record.NormalRef
	Serial  uint64
	Payload any
}

// PhaseOf adapts a verified phase-grant frame of kinds 40-53: the Grant for
// Select and the TxnPhase for SelectTransactions. ok is false for every
// other record, including a kind 3 grant.
func PhaseOf(ref record.NormalRef, rec record.NormalRecord) (Grant, TxnPhase, bool) {
	h, ok := phaseHeader(rec.Payload)
	if !ok {
		return Grant{}, TxnPhase{}, false
	}
	g := Grant{Ref: ref, Serial: h.Slot.Serial, Origin: h.OriginLaunch, Dependencies: h.Dependencies}
	if h.Predecessor != nil {
		g.Predecessor = h.Predecessor.Slot.Serial
	}
	return g, TxnPhase{Ref: ref, Serial: h.Slot.Serial, Payload: rec.Payload}, true
}

func phaseHeader(payload any) (record.TxnSlot, bool) {
	switch p := payload.(type) {
	case record.TxnSession:
		return p.Header, true
	case record.TxnFloor:
		return p.Header, true
	case record.TxnClaim:
		return p.Header, true
	case record.TxnBind:
		return p.Header, true
	case record.TxnResult:
		return p.Header, true
	case record.TxnAffinity:
		return p.Header, true
	case record.TxnHome:
		return p.Header, true
	case record.TxnLifetime:
		return p.Header, true
	case record.TxnBegin:
		return p.Header, true
	case record.TxnPrepared:
		return p.Header, true
	case record.TxnDecision:
		return p.Header, true
	case record.TxnInstall:
		return p.Header, true
	case record.TxnViewBarrier:
		return p.Header, true
	case record.TxnComplete:
		return p.Header, true
	}
	return record.TxnSlot{}, false
}

// txnLink is what a phase states about its transaction: the ID, the parent
// phases it follows, and its coordinator term (0 when it carries none).
type txnLink struct {
	id      record.TxnID
	parents []record.NormalRef
	term    uint64
}

// linkOf returns the link of a per-transaction phase (kinds 42-44, 48-53).
func linkOf(payload any) (txnLink, bool) {
	switch p := payload.(type) {
	case record.TxnClaim:
		return txnLink{id: p.ID}, true
	case record.TxnBind:
		return txnLink{id: p.ID, parents: []record.NormalRef{p.Claim}}, true
	case record.TxnBegin:
		l := txnLink{id: p.ID, parents: []record.NormalRef{p.Bind}, term: p.Term}
		if p.Begin != nil {
			l.parents = append(l.parents, *p.Begin)
		}
		return l, true
	case record.TxnPrepared:
		return txnLink{id: p.ID, parents: []record.NormalRef{p.Begin}, term: p.Term}, true
	case record.TxnDecision:
		return txnLink{id: p.ID, parents: []record.NormalRef{p.Begin}, term: p.Term}, true
	case record.TxnInstall:
		return txnLink{id: p.ID, parents: []record.NormalRef{p.Decision}}, true
	case record.TxnViewBarrier:
		return txnLink{id: p.ID, parents: []record.NormalRef{p.Decision}}, true
	case record.TxnComplete:
		return txnLink{id: p.ID, parents: []record.NormalRef{p.Decision, p.Barrier}}, true
	case record.TxnResult:
		l := txnLink{id: p.ID, parents: []record.NormalRef{p.Claim}}
		for _, r := range []*record.NormalRef{p.Bind, p.Complete} {
			if r != nil {
				l.parents = append(l.parents, *r)
			}
		}
		return l, true
	}
	return txnLink{}, false
}

// TxnInput is the resolved cut and every transaction phase grant of the
// survey. Phases at or below Base were installed by the predecessor manifest
// (its checkpoint Decisions name them) and count as selected.
type TxnInput struct {
	Base   uint64
	Cut    []Slot
	Phases []TxnPhase
}

// TxnAction is what the successor does with one transaction.
type TxnAction uint8

const (
	// TxnNone: no claim is selected, so nothing was reserved; a retry is a
	// new request.
	TxnNone TxnAction = iota
	// TxnContinue: the claim is selected but no bind fixed a redo; the
	// successor continues from the claim with the same identity.
	TxnContinue
	// TxnAbort: bound, possibly prepared, and no decision is selected. The
	// cut proves the absence of a decision, so the successor decides ABORT in
	// Term, a term above every term seen, and keeps the prepares as evidence.
	TxnAbort
	// TxnResume: a decision is selected. Its outcome is fixed; the successor
	// resumes INSTALL, the view barrier, COMPLETE and the result.
	TxnResume
	// TxnKeep: the anchor's TxnResult is selected; a retry is answered from it.
	TxnKeep
)

// TxnVerdict is the recovery selection of one transaction. Outcome is
// record.TxnCommit or record.TxnAbort, or 0 while no decision exists
// (TxnNone, TxnContinue) and for a REJECTED result. Term is the adopted
// decision's term, or the term the successor's ABORT must use. Retained
// lists every selected phase grant in serial order: old evidence is kept.
type TxnVerdict struct {
	ID       record.TxnID
	Action   TxnAction
	Outcome  uint8
	Term     uint64
	Stage    uint16
	Claim    *record.NormalRef
	Decision *record.NormalRef
	Prepares []record.TxnPrepareRef
	Result   *record.NormalRef
	Retained []record.NormalRef
}

// TxnDecision is SelectTransactions' result: verdicts only when nothing
// blocks.
type TxnDecision struct {
	Transactions []TxnVerdict
	Blocks       []Block
}

// Ready reports whether every transaction has a verdict.
func (d TxnDecision) Ready() bool { return len(d.Blocks) == 0 }

// Quarantined reports whether a contradiction quarantines the closure.
func (d TxnDecision) Quarantined() bool { return Decision{Blocks: d.Blocks}.Quarantined() }

// txnPhase is one per-transaction phase with its link and cut state.
type txnPhase struct {
	TxnPhase
	link     txnLink
	selected bool
}

type txnState struct {
	in     TxnInput
	blocks map[Block]bool
	phases map[record.NormalRef]*txnPhase
}

// SelectTransactions applies the per-slot DECISION rules to the resolved
// cut. Verdicts are ordered by each transaction's first phase serial.
func SelectTransactions(in TxnInput) TxnDecision {
	s := &txnState{in: in, blocks: map[Block]bool{}, phases: map[record.NormalRef]*txnPhase{}}
	groups := s.index()
	var out []TxnVerdict
	for _, g := range groups {
		if v, ok := s.verdict(g); ok {
			out = append(out, v)
		}
	}
	if len(s.blocks) == 0 {
		return TxnDecision{Transactions: out}
	}
	return TxnDecision{Blocks: (&state{blocks: s.blocks}).sortedBlocks()}
}

func (s *txnState) block(reason Reason, p TxnPhase, detail string) {
	s.blocks[Block{Reason: reason, Serial: p.Serial, Origin: p.Ref.Creator, Detail: detail}] = true
}

// index resolves each per-transaction phase against the cut and groups the
// phases by request identity, each group in serial order.
func (s *txnState) index() [][]*txnPhase {
	outcome := map[record.NormalRef]Outcome{}
	for _, slot := range s.in.Cut {
		outcome[slot.Grant] = slot.Outcome
	}
	byRequest := map[record.RequestID][]*txnPhase{}
	var order []record.RequestID
	phases := append([]TxnPhase(nil), s.in.Phases...)
	sort.SliceStable(phases, func(i, j int) bool { return phases[i].Serial < phases[j].Serial })
	for _, p := range phases {
		link, ok := linkOf(p.Payload)
		if !ok {
			continue // session, floor, affinity, home, lifetime: no transaction
		}
		o, resolved := outcome[p.Ref]
		if p.Serial > s.in.Base && !resolved {
			s.block(ReasonUnknownDependency, p, "phase grant is not resolved by the cut")
		}
		x := &txnPhase{TxnPhase: p, link: link, selected: p.Serial <= s.in.Base || o == OutcomeCommit}
		s.phases[p.Ref] = x
		if _, seen := byRequest[link.id.Request]; !seen {
			order = append(order, link.id.Request)
		}
		byRequest[link.id.Request] = append(byRequest[link.id.Request], x)
	}
	out := make([][]*txnPhase, 0, len(order))
	for _, r := range order {
		out = append(out, byRequest[r])
	}
	return out
}

// verdict resolves one transaction; ok is false when it blocks.
func (s *txnState) verdict(group []*txnPhase) (TxnVerdict, bool) {
	v := TxnVerdict{ID: group[0].link.id}
	var claim, bind, result *txnPhase
	var decisions []*txnPhase
	ok := true
	for _, p := range group {
		v.Term = max(v.Term, p.link.term)
		if !p.selected {
			continue
		}
		ok = s.checkLinks(p, claim) && ok
		v.Retained, v.Stage = append(v.Retained, p.Ref), p.Ref.Kind
		switch p.Payload.(type) {
		case record.TxnClaim:
			if claim != nil {
				s.block(ReasonContradiction, p.TxnPhase, "two selected claims for one request identity")
				ok = false
			}
			claim, v.ID = p, p.link.id
		case record.TxnBind:
			bind = p
		case record.TxnDecision:
			decisions = append(decisions, p)
		case record.TxnResult:
			result = p
		}
	}
	adopted, decided := s.adopt(decisions)
	if !ok || !decided {
		return v, false
	}
	return s.finish(v, claim, bind, adopted, result)
}

// checkLinks applies rule 1 to one selected phase: it repeats the claimed
// identity, and every parent it names is a selected phase of the survey.
func (s *txnState) checkLinks(p, claim *txnPhase) bool {
	ok := true
	if _, isClaim := p.Payload.(record.TxnClaim); !isClaim {
		switch {
		case claim == nil:
			s.block(ReasonUnknownDependency, p.TxnPhase, "selected phase without its selected claim")
			ok = false
		case claim.link.id != p.link.id:
			s.block(ReasonContradiction, p.TxnPhase, "phase repeats another digest for the claimed identity")
			ok = false
		}
	}
	for _, ref := range p.link.parents {
		switch parent := s.phases[ref]; {
		case parent == nil:
			s.block(ReasonUnknownDependency, p.TxnPhase, "parent phase is not in the survey")
			ok = false
		case !parent.selected:
			s.block(ReasonContradiction, p.TxnPhase, "selected phase follows a NO_EFFECT parent")
			ok = false
		}
	}
	return ok
}

// adopt applies rule 2: the selected decision of the highest term, unless
// two selected decisions conflict (one term twice, or a selected COMMIT
// followed by an ABORT). A COMMIT needs every prepare it names selected.
func (s *txnState) adopt(decisions []*txnPhase) (*txnPhase, bool) {
	var adopted *txnPhase
	ok := true
	for _, p := range decisions {
		d := p.Payload.(record.TxnDecision)
		if adopted != nil {
			a := adopted.Payload.(record.TxnDecision)
			if d.Term == a.Term || d.Outcome != a.Outcome {
				s.block(ReasonContradiction, p.TxnPhase, "conflicting selected decisions")
				ok = false
			}
			if d.Term < a.Term {
				continue
			}
		}
		adopted = p
	}
	if adopted == nil || !ok {
		return nil, ok
	}
	d := adopted.Payload.(record.TxnDecision)
	if d.Outcome != record.TxnCommit {
		return adopted, true
	}
	parent := s.phases[d.Begin]
	if parent == nil {
		return adopted, false // checkLinks already blocked the missing begin
	}
	begin, _ := parent.Payload.(record.TxnBegin)
	if len(d.Prepares) != len(begin.Participants) {
		s.block(ReasonContradiction, adopted.TxnPhase, "COMMIT does not name one prepare per participant")
		ok = false
	}
	for _, e := range d.Prepares {
		if prepared := s.phases[e.Prepared]; prepared == nil || !prepared.selected {
			s.block(ReasonUnknownDependency, adopted.TxnPhase, "COMMIT names a prepare that is not selected")
			ok = false
		}
	}
	return adopted, ok
}

// finish maps the selected records onto the action.
func (s *txnState) finish(v TxnVerdict, claim, bind, decision, result *txnPhase) (TxnVerdict, bool) {
	if claim == nil {
		v.Term = 0
		return v, true // TxnNone
	}
	v.Claim = &claim.Ref
	if decision != nil {
		d := decision.Payload.(record.TxnDecision)
		v.Decision, v.Outcome, v.Term, v.Prepares = &decision.Ref, d.Outcome, d.Term, d.Prepares
	}
	switch {
	case result != nil:
		return s.keep(v, decision, result)
	case decision != nil:
		v.Action = TxnResume
	case bind != nil:
		v.Action, v.Outcome, v.Term = TxnAbort, record.TxnAbort, v.Term+1
	default:
		v.Action, v.Term = TxnContinue, 0
	}
	return v, true
}

// keep checks a selected result against the adopted decision.
func (s *txnState) keep(v TxnVerdict, decision, result *txnPhase) (TxnVerdict, bool) {
	r := result.Payload.(record.TxnResult)
	v.Action, v.Result = TxnKeep, &result.Ref
	if r.Outcome.Outcome == record.TxnRejected {
		if decision != nil {
			s.block(ReasonContradiction, result.TxnPhase, "REJECTED result beside a selected decision")
			return v, false
		}
		v.Term = 0
		return v, true
	}
	if decision == nil {
		s.block(ReasonUnknownDependency, result.TxnPhase, "result without its selected decision")
		return v, false
	}
	if (r.Outcome.Outcome == record.TxnCommitted) != (v.Outcome == record.TxnCommit) {
		s.block(ReasonContradiction, result.TxnPhase, "result reverses the selected decision")
		return v, false
	}
	return v, true
}

// Canonical is a deterministic byte form of a verdict, for binding it into
// recovery evidence: identity, action, outcome, term, stage and every ref.
// It is not a wire format.
func (v TxnVerdict) Canonical() []byte {
	var b bytes.Buffer
	r := v.ID.Request
	fmt.Fprintf(&b, "%x/%q/%x/%x/%d/", r.Session.Principal.Realm[:], r.Session.Principal.Subject, r.Session.Anchor[:], r.Session.Nonce[:], r.Number)
	b.Write(v.ID.Digest[:])
	b.Write([]byte{byte(v.Action), v.Outcome, byte(v.Term >> 8), byte(v.Term), byte(v.Stage >> 8), byte(v.Stage)})
	refs := append([]record.NormalRef(nil), v.Retained...)
	for _, r := range []*record.NormalRef{v.Claim, v.Decision, v.Result} {
		if r != nil {
			refs = append(refs, *r)
		}
	}
	for _, r := range refs {
		b.Write(r.SHA256[:])
	}
	return b.Bytes()
}
