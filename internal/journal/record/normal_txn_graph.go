package record

// VerifyTxnGraph accepts the transaction kinds 40-53, which no other graph entry
// point does but VerifyJournalTxnGraph, the same check for frames out of journals.
// It applies every VerifyNormalGraph rule (exact creator bytes, declared acyclic
// dependencies, typed references, the kinds 4-7/11 links, uniqueness) to kind 3
// grants and phase grants alike, then the graph rules
// G-T1..G-T11 of Normal-format.md. "Protected" means the complete P1-P7
// exchange of the phase rule is in the graph. Like every graph check it
// proves byte-graph consistency only, not sync, retention, authentication,
// positive exclusion or serving rights.
func VerifyTxnGraph(recovery NormalRecovery, frames map[NormalRef][]byte) error {
	if _, err := marshal(recovery); err != nil {
		return err
	}
	decoded, err := decodeNormalGraph(recovery, frames, nil)
	if err != nil {
		return err
	}
	if err := verifyDecodedGraph(recovery, decoded, nil, nil); err != nil {
		return err
	}
	return verifyTxnRules(newTxnIndex(decoded))
}

// verifyTxnRules applies the transaction rules to a graph whose links are checked.
func verifyTxnRules(x txnIndex) error {
	for _, rule := range []func(txnIndex) error{
		verifyTxnOrder, verifyTxnIdentity, verifyTxnClaims, verifyTxnSessions,
		verifyTxnAffinities, verifyTxnBinds, verifyTxnBegins, verifyTxnPrepares,
		verifyTxnDecisions, verifyTxnInstalls, verifyTxnBarriers, verifyTxnCompletes,
		verifyTxnResults, verifyTxnHomes, verifyTxnRoles,
	} {
		if err := rule(x); err != nil {
			return err
		}
	}
	return nil
}

// txnGraph reports whether a recovery graph names any kind of the 8w3 range,
// which VerifyNormalGraph refuses as Unsupported. Every typed dependency of a
// node is a declared node dependency, so a frame that names a phase grant is
// found too.
func txnGraph(recovery NormalRecovery) bool {
	for _, ref := range normalDependencies(recovery) {
		if txnRangeKind(ref.Kind) {
			return true
		}
	}
	return false
}

// txnIndex resolves the protection exchange of each grant.
type txnIndex struct {
	graph     map[NormalRef]NormalRecord
	selection map[NormalRef]NormalRef
	result    map[NormalRef]NormalRef
	accepted  map[NormalRef]bool
	from      *txnBelow // what lies below a start, nil for a whole graph
}

func newTxnIndex(graph map[NormalRef]NormalRecord) txnIndex {
	x := txnIndex{graph: graph, selection: map[NormalRef]NormalRef{}, result: map[NormalRef]NormalRef{}, accepted: map[NormalRef]bool{}}
	for ref, r := range graph {
		switch p := r.Payload.(type) {
		case SlotSelection:
			x.selection[p.Grant] = ref
		case NormalResult:
			x.result[p.Grant] = ref
		case MemoryAcceptance:
			if p.Phase == 3 {
				x.accepted[p.Target] = true
			}
		}
	}
	return x
}

// committed returns the COMMIT selection of grant.
func (x txnIndex) committed(grant NormalRef) (SelectedRef, bool) {
	ref, ok := x.selection[grant]
	if !ok {
		return SelectedRef{}, false
	}
	s := x.graph[ref].Payload.(SlotSelection)
	return SelectedRef{s.Slot, ref}, s.Outcome == 1
}

// noEffect reports a NO_EFFECT selection: the phase grant has no effect.
func (x txnIndex) noEffect(grant NormalRef) bool {
	ref, ok := x.selection[grant]
	return ok && x.graph[ref].Payload.(SlotSelection).Outcome == 2
}

// protected: COMMIT selection (which the links tie to a durable COMMIT choice,
// its fragment and both acceptances), the result and its RESULT_ACCEPT.
func (x txnIndex) protected(grant NormalRef) bool {
	_, ok := x.committed(grant)
	result, has := x.result[grant]
	return ok && has && x.accepted[result]
}

func (x txnIndex) slot(ref NormalRef) OrderedSlot {
	g, _ := grantOf(x.graph[ref])
	return g.Slot
}

// before reports that a precedes b in one closure serial chain.
func (x txnIndex) before(a, b NormalRef) bool {
	sa, sb := x.slot(a), x.slot(b)
	return sa.Authority == sb.Authority && sa.Sequencer == sb.Sequencer && sa.Serial < sb.Serial
}

// each calls f for every frame whose payload has type T.
func each[T any](x txnIndex, f func(NormalRef, NormalRecord, T) error) error {
	for ref, r := range x.graph {
		if p, ok := r.Payload.(T); ok {
			if err := f(ref, r, p); err != nil {
				return err
			}
		}
	}
	return nil
}

func payloadOf[T any](x txnIndex, ref NormalRef) T {
	p, _ := x.graph[ref].Payload.(T)
	return p
}

// verifyTxnOrder (G-T2): a typed ref into the same stream names an earlier
// frame, so creator order never closes a cycle.
func verifyTxnOrder(x txnIndex) error {
	for ref, r := range x.graph {
		for _, dep := range normalDependencies(r.Payload) {
			if dep.Stream == ref.Stream && dep.Sequence >= ref.Sequence {
				return failure("normal transaction graph ref is not earlier in its stream (cyclic order)")
			}
		}
	}
	return nil
}

// txnParent names the record whose ID, operation and origin a transaction
// record repeats; ok is false for the claim and the non-transaction kinds.
func txnParent(p any) (TxnID, NormalRef, bool) {
	switch v := p.(type) {
	case TxnBind:
		return v.ID, v.Claim, true
	case TxnResult:
		return v.ID, v.Claim, true
	case TxnBegin:
		return v.ID, v.Bind, true
	case TxnPrepared:
		return v.ID, v.Begin, true
	case TxnDecision:
		return v.ID, v.Begin, true
	case TxnInstall:
		return v.ID, v.Decision, true
	case TxnViewBarrier:
		return v.ID, v.Decision, true
	case TxnComplete:
		return v.ID, v.Decision, true
	}
	return TxnID{}, NormalRef{}, false
}

func txnIDOf(p any) (TxnID, bool) {
	if c, ok := p.(TxnClaim); ok {
		return c.ID, true
	}
	id, _, ok := txnParent(p)
	return id, ok
}

// verifyTxnIdentity (G-T4): ID, operation UUID and O are equal in every
// record of one transaction, down to its claim.
func verifyTxnIdentity(x txnIndex) error {
	for _, r := range x.graph {
		id, parentRef, ok := txnParent(r.Payload)
		if !ok {
			continue
		}
		parent := x.graph[parentRef]
		pid, _ := txnIDOf(parent.Payload)
		g, _ := grantOf(r)
		pg, _ := grantOf(parent)
		if id != pid || r.Operation != parent.Operation || g.Origin.Origin != pg.Origin.Origin {
			return failure("normal transaction identity differs from its claim (ID, operation or origin)")
		}
	}
	return nil
}
