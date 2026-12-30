package record

// VerifyNormalGraphAuthorities is VerifyNormalGraph with the installed
// authority objects as explicit input: the exact HFSNOBJ bytes from the
// control root. A LifetimeSeal verifies only against one of them, so an EMPTY
// seal never depends on a graph record that embeds its authority.
func VerifyNormalGraphAuthorities(recovery NormalRecovery, frames map[NormalRef][]byte, authorities [][]byte) error {
	return VerifyNormalGraphAbove(recovery, frames, authorities, nil)
}

// VerifyNormalGraphAbove is VerifyNormalGraphAuthorities for a graph that starts at base.
func VerifyNormalGraphAbove(recovery NormalRecovery, frames map[NormalRef][]byte, authorities [][]byte, base GraphBase) error {
	installed := make(map[Hash]NormalAuthority, len(authorities))
	for _, b := range authorities {
		a, err := DecodeNormalAuthority(b)
		if err != nil {
			return err
		}
		h, err := NormalAuthorityHash(a)
		if err != nil {
			return err
		}
		installed[h] = a
	}
	return verifyNormalGraph(recovery, frames, installed, base)
}

// verifyLifetimeSeals applies the seal graph rules: the creator is the
// installed authority's Sequencer, every report agrees with the seal, every
// Torn entry is its report's Torn, the grants belong to the Old launch, and
// the retained acceptances are the seal creator's for grants of the Old
// launch. Every listed ref has bytes because validateNormalRecovery already
// requires each typed dependency to be a graph node, and each node has bytes.
func verifyLifetimeSeals(graph map[NormalRef]NormalRecord, installed map[Hash]NormalAuthority, base GraphBase) error {
	for _, frame := range graph {
		s, ok := frame.Payload.(LifetimeSeal)
		if !ok {
			continue
		}
		// Without found, the zero authority's Sequencer would still reject the
		// creator; the branch keeps the missing-evidence error distinct.
		a, found := installed[s.Authority]
		if !found {
			return failure("normal lifetime seal missing installed authority evidence")
		}
		if frame.Creator != a.Sequencer {
			return failure("normal lifetime seal creator is not the sequencer")
		}
		if err := verifyLifetimeSealRefs(s, frame.Creator, graph, base); err != nil {
			return err
		}
	}
	return nil
}

func verifyLifetimeSealRefs(s LifetimeSeal, creator Launch, graph map[NormalRef]NormalRecord, base GraphBase) error {
	proved := func(ref NormalRef) bool { // before the graph's base
		_, held := graph[ref]
		return !held && base.below(ref)
	}
	for _, ref := range s.Grants {
		if proved(ref) {
			continue
		}
		g, ok := graph[ref].Payload.(NormalGrant)
		if !ok || g.OriginLaunch != s.Old {
			return failure("normal lifetime seal grant is not the old launch's")
		}
	}
	for _, ref := range s.Retained {
		if proved(ref) {
			continue
		}
		frame := graph[ref]
		m, ok := frame.Payload.(MemoryAcceptance)
		if !ok || frame.Creator != creator {
			return failure("normal lifetime seal acceptance is not the seal creator's")
		}
		// The acceptance's grant is its typed dependency, so it is in the graph.
		if g, ok := graph[m.Grant].Payload.(NormalGrant); !ok || g.OriginLaunch != s.Old {
			return failure("normal lifetime seal acceptance is not for the old launch")
		}
	}
	torn := make(map[TornTail]bool, len(s.Reports))
	// r.Successor == s.Successor is already implied by both creator rules
	// (report creator == its Successor, seal report creator == s.Successor);
	// it stays as the spec's literal agreement rule.
	for _, ref := range s.Reports {
		r, ok := graph[ref].Payload.(LifetimeReport)
		if !ok || r.Old != s.Old || r.Successor != s.Successor || r.Attempt != s.Attempt || r.Authority != s.Authority || r.Exclusion != s.Exclusion {
			return failure("normal lifetime seal report differs from seal")
		}
		if r.Torn != nil {
			torn[*r.Torn] = true
		}
	}
	for _, t := range s.Torn {
		if !torn[t] {
			return failure("normal lifetime seal torn evidence differs from report")
		}
	}
	return nil
}

// lifetimeDecline is the narrow R17 exception to the OriginChoice creator
// rule: a successor may DECLINE an old-lifetime grant that a seal lists as
// unresolved, after that seal's report in the same stream. It never admits a
// COMMIT. s.Old == g.OriginLaunch is also implied by Unresolved ⊆ Grants and
// the seal grant rule; it is kept so this rule stands on its own. The scan is
// O(graph) per non-origin choice, bounded by the recovery graph limit.
func lifetimeDecline(ref NormalRef, r NormalRecord, p OriginChoice, g NormalGrant, graph map[NormalRef]NormalRecord) bool {
	return p.Choice == 2 && lifetimeUnresolved(ref, r, p.Grant, g, graph)
}

// verifyFragmentOrigin lets a successor stage a grant of the earlier launch only under
// the same seal (Takeover part 2, stage-then-DECLINE).
func verifyFragmentOrigin(ref NormalRef, r NormalRecord, p OriginFragment, graph map[NormalRef]NormalRecord) error {
	grant, err := NormalReference(p.GrantBytes)
	if err != nil {
		return err
	}
	frame, err := DecodeNormal(p.GrantBytes)
	if err != nil {
		return err
	}
	g, ok := grantOf(frame)
	if !ok || r.Creator != g.OriginLaunch && !lifetimeUnresolved(ref, r, grant, g, graph) {
		return failure("normal fragment origin binding")
	}
	return nil
}

// lifetimeUnresolved: a seal names r's creator as the successor for grant, and the
// report of that seal is before r in the same stream.
func lifetimeUnresolved(ref NormalRef, r NormalRecord, grant NormalRef, g NormalGrant, graph map[NormalRef]NormalRecord) bool {
	h, err := NormalAuthorityHash(g.Authority)
	if err != nil {
		return false
	}
	for _, frame := range graph {
		s, ok := frame.Payload.(LifetimeSeal)
		if !ok || s.Old != g.OriginLaunch || s.Successor != r.Creator || s.Authority != h || !containsRef(s.Unresolved, grant) {
			continue
		}
		for _, report := range s.Reports {
			// The report has bytes: every seal ref is a graph node (see above).
			if report.Stream == r.Stream && report.Sequence < ref.Sequence {
				return true
			}
		}
	}
	return false
}
