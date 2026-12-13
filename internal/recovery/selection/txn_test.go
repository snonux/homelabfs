package selection

import (
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// txnScenario builds the phase grants of one transaction T over two
// volumes, one slot per phase, and the cut that Select would return for
// them. Every phase is COMMIT-selected unless noEffect names its serial.
type txnScenario struct {
	in      TxnInput
	id      record.TxnID
	volumes [2]record.UUID
	refs    map[string]record.NormalRef
}

func phaseRef(serial uint64, kind uint16) record.NormalRef { return ref(nodeA, serial, kind) }

func newTxnScenario() *txnScenario {
	s := &txnScenario{refs: map[string]record.NormalRef{}}
	s.volumes[0][0], s.volumes[1][0] = 0xF, 0xE
	s.id.Request.Number, s.id.Digest[0] = 7, 0xD
	return s
}

// add appends one phase in the next serial with the given cut outcome.
func (s *txnScenario) add(name string, kind uint16, outcome Outcome, payload func(record.NormalRef) any) record.NormalRef {
	serial := s.in.Base + uint64(len(s.in.Cut)) + 1
	r := phaseRef(serial, kind)
	s.refs[name] = r
	s.in.Phases = append(s.in.Phases, TxnPhase{Ref: r, Serial: serial, Payload: payload(r)})
	s.in.Cut = append(s.in.Cut, Slot{Serial: serial, Grant: r, Origin: o1, Outcome: outcome})
	return r
}

// through builds T up to and including the named stage, all selected:
// claim, bind, begin0, begin1, prepared0, prepared1, decision, install0,
// install1, barrier, complete, result.
func (s *txnScenario) through(stage string, decision uint8) *txnScenario {
	id := s.id
	final := record.TxnAborted
	if decision == record.TxnCommit {
		final = record.TxnCommitted
	}
	steps := []struct {
		name string
		kind uint16
		make func() any
	}{
		{"claim", record.TxnClaimKind, func() any { return record.TxnClaim{ID: id} }},
		{"bind", record.TxnBindKind, func() any {
			return record.TxnBind{ID: id, Claim: s.refs["claim"], Coordinator: s.volumes[0], Participants: s.volumes[:]}
		}},
		{"begin0", record.TxnBeginKind, func() any {
			return record.TxnBegin{ID: id, Bind: s.refs["bind"], Role: record.TxnRoleCoordinator, Coordinator: s.volumes[0], Term: 1, Participants: s.volumes[:]}
		}},
		{"begin1", record.TxnBeginKind, func() any {
			b := s.refs["begin0"]
			return record.TxnBegin{ID: id, Bind: s.refs["bind"], Role: record.TxnRoleParticipant, Coordinator: s.volumes[0], Term: 1, Participants: s.volumes[:], Begin: &b}
		}},
		{"prepared0", record.TxnPreparedKind, func() any { return record.TxnPrepared{ID: id, Begin: s.refs["begin0"], Term: 1} }},
		{"prepared1", record.TxnPreparedKind, func() any { return record.TxnPrepared{ID: id, Begin: s.refs["begin1"], Term: 1} }},
		{"decision", record.TxnDecisionKind, func() any { return s.decision(1, decision) }},
		{"install0", record.TxnInstallKind, func() any { return record.TxnInstall{ID: id, Decision: s.refs["decision"], Outcome: decision} }},
		{"install1", record.TxnInstallKind, func() any { return record.TxnInstall{ID: id, Decision: s.refs["decision"], Outcome: decision} }},
		{"barrier", record.TxnViewBarrierKind, func() any { return record.TxnViewBarrier{ID: id, Decision: s.refs["decision"]} }},
		{"complete", record.TxnCompleteKind, func() any {
			return record.TxnComplete{ID: id, Decision: s.refs["decision"], Barrier: s.refs["barrier"], Outcome: record.TxnOutcome{Outcome: final}}
		}},
		{"result", record.TxnResultKind, func() any {
			b, c := s.refs["bind"], s.refs["complete"]
			return record.TxnResult{ID: id, Claim: s.refs["claim"], Bind: &b, Complete: &c, Outcome: record.TxnOutcome{Outcome: final}}
		}},
	}
	for _, st := range steps {
		s.add(st.name, st.kind, OutcomeCommit, func(record.NormalRef) any { return st.make() })
		if st.name == stage {
			return s
		}
	}
	return s
}

func (s *txnScenario) decision(term uint64, outcome uint8) record.TxnDecision {
	d := record.TxnDecision{ID: s.id, Begin: s.refs["begin0"], Term: term, Outcome: outcome}
	if outcome == record.TxnCommit {
		d.Prepares = []record.TxnPrepareRef{{Volume: s.volumes[0], Prepared: s.refs["prepared0"]}, {Volume: s.volumes[1], Prepared: s.refs["prepared1"]}}
	}
	return d
}

// noEffect turns the named phase's slot into NO_EFFECT.
func (s *txnScenario) noEffect(name string) *txnScenario {
	for i := range s.in.Cut {
		if s.in.Cut[i].Grant == s.refs[name] {
			s.in.Cut[i].Outcome = OutcomeNoEffect
		}
	}
	return s
}

func oneVerdict(t *testing.T, d TxnDecision) TxnVerdict {
	t.Helper()
	if !d.Ready() || len(d.Transactions) != 1 {
		t.Fatalf("want one verdict, got %+v blocks %+v", d.Transactions, d.Blocks)
	}
	return d.Transactions[0]
}

func wantTxnBlock(t *testing.T, d TxnDecision, reason Reason) {
	t.Helper()
	if d.Ready() || len(d.Transactions) != 0 {
		t.Fatalf("not blocked, want %s: %+v", reason, d.Transactions)
	}
	for _, b := range d.Blocks {
		if b.Reason == reason {
			return
		}
	}
	t.Fatalf("missing block %s in %+v", reason, d.Blocks)
}

// A transaction PREPARED but undecided: the cut resolved every issued slot
// with proven absence of a decision, so the successor decides ABORT in the
// next term and keeps the prepares as evidence (rule 3).
func TestTxnPreparedUndecidedAbortsInNextTerm(t *testing.T) {
	s := newTxnScenario().through("prepared1", record.TxnCommit)
	v := oneVerdict(t, SelectTransactions(s.in))
	if v.Action != TxnAbort || v.Outcome != record.TxnAbort || v.Term != 2 || v.Decision != nil || v.Stage != record.TxnPreparedKind {
		t.Fatalf("verdict %+v", v)
	}
	if len(v.Retained) != 6 || v.Claim == nil || *v.Claim != s.refs["claim"] {
		t.Fatalf("retained %d refs, claim %v", len(v.Retained), v.Claim)
	}
}

// A staged decision that its origin never chose is NO_EFFECT in the cut:
// absence is proven, so it does not constrain; the abort uses a new term.
func TestTxnStagedDecisionIsAbsence(t *testing.T) {
	s := newTxnScenario().through("decision", record.TxnCommit).noEffect("decision")
	v := oneVerdict(t, SelectTransactions(s.in))
	if v.Action != TxnAbort || v.Term != 2 || v.Decision != nil {
		t.Fatalf("verdict %+v", v)
	}
}

// A durable COMMIT decision the cut adopted is never reversed (rules 2, 4):
// the successor resumes INSTALL with the exact prepares it names.
func TestTxnAdoptedCommitResumes(t *testing.T) {
	for _, stage := range []string{"decision", "install0", "install1", "barrier", "complete"} {
		s := newTxnScenario().through(stage, record.TxnCommit)
		v := oneVerdict(t, SelectTransactions(s.in))
		if v.Action != TxnResume || v.Outcome != record.TxnCommit || v.Term != 1 || v.Decision == nil || *v.Decision != s.refs["decision"] || len(v.Prepares) != 2 {
			t.Fatalf("%s: verdict %+v", stage, v)
		}
	}
	s := newTxnScenario().through("decision", record.TxnAbort)
	if v := oneVerdict(t, SelectTransactions(s.in)); v.Action != TxnResume || v.Outcome != record.TxnAbort {
		t.Fatalf("abort verdict %+v", v)
	}
}

// A selected TxnResult is terminal: a retry is answered from it.
func TestTxnResultIsKept(t *testing.T) {
	s := newTxnScenario().through("result", record.TxnCommit)
	v := oneVerdict(t, SelectTransactions(s.in))
	if v.Action != TxnKeep || v.Outcome != record.TxnCommit || v.Result == nil || *v.Result != s.refs["result"] {
		t.Fatalf("verdict %+v", v)
	}
}

// A claim without a bind fixed no redo: the successor continues from the
// claim. A claim that is NO_EFFECT reserved nothing.
func TestTxnClaimOnly(t *testing.T) {
	s := newTxnScenario().through("claim", record.TxnCommit)
	if v := oneVerdict(t, SelectTransactions(s.in)); v.Action != TxnContinue || v.Outcome != 0 {
		t.Fatalf("verdict %+v", v)
	}
	s = newTxnScenario().through("claim", record.TxnCommit).noEffect("claim")
	if v := oneVerdict(t, SelectTransactions(s.in)); v.Action != TxnNone || v.Claim != nil {
		t.Fatalf("verdict %+v", v)
	}
}

// Phases at or below Base were installed by the predecessor manifest and
// count as selected without a cut slot.
func TestTxnPhasesBelowBaseAreInstalled(t *testing.T) {
	s := newTxnScenario().through("decision", record.TxnCommit)
	s.in.Base, s.in.Cut = 6, s.in.Cut[6:]
	if v := oneVerdict(t, SelectTransactions(s.in)); v.Action != TxnResume || len(v.Retained) != 7 {
		t.Fatalf("verdict %+v", v)
	}
}

// Negative: a COMMIT decision whose prepare is not selected blocks; it never
// authorizes another outcome (rule 2).
func TestTxnCommitWithoutPrepareBlocks(t *testing.T) {
	s := newTxnScenario().through("decision", record.TxnCommit).noEffect("prepared1")
	wantTxnBlock(t, SelectTransactions(s.in), ReasonUnknownDependency)
}

// Negative: a phase grant above Base that the cut does not resolve blocks.
func TestTxnPhaseOutsideCutBlocks(t *testing.T) {
	s := newTxnScenario().through("decision", record.TxnCommit)
	s.in.Cut = s.in.Cut[:len(s.in.Cut)-1]
	wantTxnBlock(t, SelectTransactions(s.in), ReasonUnknownDependency)
}

// Negative: a selected phase whose parent is missing from the survey blocks;
// a parent that is NO_EFFECT contradicts.
func TestTxnParentRules(t *testing.T) {
	s := newTxnScenario().through("install0", record.TxnCommit)
	s.in.Phases = append(s.in.Phases[:6], s.in.Phases[7:]...) // drop the decision phase
	s.in.Cut = append(s.in.Cut[:6], s.in.Cut[7:]...)
	wantTxnBlock(t, SelectTransactions(s.in), ReasonUnknownDependency)

	// A COMMIT decision whose coordinator begin is missing blocks as well.
	s = newTxnScenario().through("decision", record.TxnCommit)
	s.in.Phases = append(s.in.Phases[:2:2], s.in.Phases[3:]...) // drop begin0
	s.in.Cut = append(s.in.Cut[:2:2], s.in.Cut[3:]...)
	wantTxnBlock(t, SelectTransactions(s.in), ReasonUnknownDependency)

	s = newTxnScenario().through("install0", record.TxnCommit).noEffect("decision")
	d := SelectTransactions(s.in)
	wantTxnBlock(t, d, ReasonContradiction)
	if !d.Quarantined() {
		t.Fatal("contradiction does not quarantine")
	}
}

// Negative: conflicting selected decisions quarantine: two outcomes in one
// term, and an ABORT in a later term after a selected COMMIT.
func TestTxnConflictingDecisionsQuarantine(t *testing.T) {
	for _, term := range []uint64{1, 2} {
		s := newTxnScenario().through("decision", record.TxnCommit)
		s.add("decision2", record.TxnDecisionKind, OutcomeCommit, func(record.NormalRef) any { return s.decision(term, record.TxnAbort) })
		wantTxnBlock(t, SelectTransactions(s.in), ReasonContradiction)
	}
}

// A later-term COMMIT after a NO_EFFECT first decision is adopted with its
// own term; the abort after it would use the term above every seen term.
func TestTxnHighestTermWins(t *testing.T) {
	s := newTxnScenario().through("decision", record.TxnCommit).noEffect("decision")
	s.add("decision2", record.TxnDecisionKind, OutcomeCommit, func(record.NormalRef) any { return s.decision(2, record.TxnCommit) })
	if v := oneVerdict(t, SelectTransactions(s.in)); v.Action != TxnResume || v.Term != 2 || *v.Decision != s.refs["decision2"] {
		t.Fatalf("verdict %+v", v)
	}
	s.noEffect("decision2")
	if v := oneVerdict(t, SelectTransactions(s.in)); v.Action != TxnAbort || v.Term != 3 {
		t.Fatalf("verdict %+v", v)
	}
}

// Negative: a phase that repeats another digest for the claimed request
// identity contradicts (rule 1: the claim fixes the original bytes).
func TestTxnIdentityDigestContradiction(t *testing.T) {
	s := newTxnScenario().through("bind", record.TxnCommit)
	other := s.id
	other.Digest[0] ^= 0xFF
	s.add("begin0", record.TxnBeginKind, OutcomeCommit, func(record.NormalRef) any {
		return record.TxnBegin{ID: other, Bind: s.refs["bind"], Role: record.TxnRoleCoordinator, Term: 1}
	})
	wantTxnBlock(t, SelectTransactions(s.in), ReasonContradiction)
}

// Negative: a result that contradicts the adopted decision quarantines, and
// a non-rejected result without a selected decision blocks.
func TestTxnResultAgainstDecision(t *testing.T) {
	s := newTxnScenario().through("complete", record.TxnCommit)
	s.add("result", record.TxnResultKind, OutcomeCommit, func(record.NormalRef) any {
		b, c := s.refs["bind"], s.refs["complete"]
		return record.TxnResult{ID: s.id, Claim: s.refs["claim"], Bind: &b, Complete: &c, Outcome: record.TxnOutcome{Outcome: record.TxnAborted}}
	})
	wantTxnBlock(t, SelectTransactions(s.in), ReasonContradiction)
}

// A REJECTED result needs only its claim.
func TestTxnRejectedResultIsKept(t *testing.T) {
	s := newTxnScenario().through("claim", record.TxnCommit)
	s.add("result", record.TxnResultKind, OutcomeCommit, func(record.NormalRef) any {
		return record.TxnResult{ID: s.id, Claim: s.refs["claim"], Outcome: record.TxnOutcome{Outcome: record.TxnRejected, Code: 7}}
	})
	if v := oneVerdict(t, SelectTransactions(s.in)); v.Action != TxnKeep || v.Outcome != 0 || v.Result == nil {
		t.Fatalf("verdict %+v", v)
	}
}

// PhaseOf adapts a phase grant for Select (serial, predecessor, origin) and
// refuses every record that is not a transaction phase grant.
func TestPhaseOf(t *testing.T) {
	h := record.TxnSlot{Slot: record.OrderedSlot{Serial: 5}, OriginLaunch: o2,
		Predecessor: &record.SelectedRef{Slot: record.OrderedSlot{Serial: 4}}, Dependencies: []record.NormalRef{ref(o1, 3, record.NormalChoiceKind)}}
	r := phaseRef(5, record.TxnDecisionKind)
	g, p, ok := PhaseOf(r, record.NormalRecord{Payload: record.TxnDecision{Header: h, Term: 1}})
	if !ok || g.Ref != r || g.Serial != 5 || g.Predecessor != 4 || g.Origin != o2 || len(g.Dependencies) != 1 || p.Ref != r || p.Serial != 5 {
		t.Fatalf("grant %+v phase %+v ok %v", g, p, ok)
	}
	if _, _, ok := PhaseOf(grantRef(1), record.NormalRecord{Payload: record.NormalGrant{}}); ok {
		t.Fatal("an ordinary grant is no phase")
	}
}

// Session and affinity phases carry no transaction: they give no verdict.
func TestTxnSessionAndAffinityGiveNoVerdict(t *testing.T) {
	s := newTxnScenario()
	s.add("session", record.TxnSessionKind, OutcomeCommit, func(record.NormalRef) any { return record.TxnSession{} })
	s.add("affinity", record.TxnAffinityKind, OutcomeCommit, func(record.NormalRef) any { return record.TxnAffinity{} })
	if d := SelectTransactions(s.in); !d.Ready() || len(d.Transactions) != 0 {
		t.Fatalf("decision %+v", d)
	}
}
