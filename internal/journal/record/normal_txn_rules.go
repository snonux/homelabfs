package record

import "git.buetow.org/homelabfs/internal/fsapi"

// verifyTxnClaims (G-T3 and the claim part of G-T8): one claim per RequestID
// (a NO_EFFECT claim has no effect and does not count), naming the OPEN
// session of its own request, above every earlier floor and not after a
// CLOSED session.
func verifyTxnClaims(x txnIndex) error {
	claims := map[RequestID]NormalRef{}
	return each(x, func(ref NormalRef, _ NormalRecord, c TxnClaim) error {
		s := x.session(c.Session)
		if s.State != TxnSessionOpen || txnSessionID(s) != c.ID.Request.Session {
			return failure("normal transaction claim names a foreign session")
		}
		if err := txnClaimAfterFloors(x, ref, c); err != nil {
			return err
		}
		if x.noEffect(ref) {
			return nil
		}
		if old, ok := claims[c.ID.Request]; ok && old != ref {
			if payloadOf[TxnClaim](x, old).ID.Digest != c.ID.Digest {
				return failure("normal transaction ID_CONFLICT: second claim with another digest")
			}
			return failure("normal transaction duplicate claim")
		}
		claims[c.ID.Request] = ref
		return nil
	})
}

func txnSessionID(s TxnSession) fsapi.SessionID {
	return fsapi.SessionID{Principal: s.Principal, Anchor: s.Anchor, Nonce: s.Nonce}
}

// txnClaimAfterFloors refuses a claim ordered after a floor that retires its
// number or after a CLOSED session of its session.
func txnClaimAfterFloors(x txnIndex, ref NormalRef, c TxnClaim) error {
	for other, r := range x.graph {
		if x.noEffect(other) || !x.before(other, ref) {
			continue
		}
		switch p := r.Payload.(type) {
		case TxnFloor:
			if p.Session == c.Session && p.NewFloor >= c.ID.Request.Number {
				return failure("normal transaction claim at or below a retired floor")
			}
		case TxnSession:
			if p.State == TxnSessionClosed && txnSessionID(p) == c.ID.Request.Session {
				return failure("normal transaction claim after a CLOSED session")
			}
		}
	}
	return nil
}

// txnFloorOf is the floor a session-chain frame states.
func txnFloorOf(x txnIndex, ref NormalRef) (fsapi.SessionID, uint64) {
	switch p := x.graph[ref].Payload.(type) {
	case TxnSession:
		return txnSessionID(p), p.Floor
	case TxnFloor:
		return txnSessionID(x.session(p.Session)), p.NewFloor
	}
	return fsapi.SessionID{}, 0
}

// verifyTxnSessions (G-T8): floors and CLOSED sessions chain from the OPEN
// session; each floor repeats the previous floor and holds exactly one
// result per claimed number it retires.
func verifyTxnSessions(x txnIndex) error {
	if err := each(x, func(_ NormalRef, _ NormalRecord, f TxnFloor) error {
		open := x.session(f.Session)
		id, previous := txnFloorOf(x, f.Previous)
		if x.from.has(f.Previous) {
			id, previous = x.from.floor(txnSessionID(open), f.PreviousFloor)
		}
		if open.State != TxnSessionOpen || id != txnSessionID(open) || previous != f.PreviousFloor {
			return failure("normal transaction session floor chain")
		}
		return txnFloorTerminal(x, f, id)
	}); err != nil {
		return err
	}
	return each(x, func(_ NormalRef, _ NormalRecord, s TxnSession) error {
		if s.State != TxnSessionClosed {
			return nil
		}
		id, floor := txnFloorOf(x, *s.Previous)
		if x.from.has(*s.Previous) {
			id, floor = x.from.floor(txnSessionID(s), s.Floor)
		}
		if id != txnSessionID(s) || floor != s.Floor {
			return failure("normal transaction CLOSED session does not repeat the latest floor")
		}
		return nil
	})
}

func txnFloorTerminal(x txnIndex, f TxnFloor, id fsapi.SessionID) error {
	numbers := map[uint64]NormalRef{}
	if err := x.from.terminal(f, id, numbers); err != nil {
		return err
	}
	for _, ref := range f.Terminal {
		if x.from.has(ref) {
			continue
		}
		r := payloadOf[TxnResult](x, ref)
		n := r.ID.Request.Number
		if r.ID.Request.Session != id || n <= f.PreviousFloor || n > f.NewFloor || numbers[n] != (NormalRef{}) {
			return failure("normal transaction floor terminal result outside its range")
		}
		numbers[n] = r.Claim
	}
	return each(x, func(ref NormalRef, _ NormalRecord, c TxnClaim) error {
		n := c.ID.Request.Number
		if c.ID.Request.Session == id && n > f.PreviousFloor && n <= f.NewFloor && !x.noEffect(ref) && numbers[n] != ref {
			return failure("normal transaction floor misses a claimed number's result")
		}
		return nil
	})
}

// txnAffinityBody is a TxnAffinity after its TxnSlot.
type txnAffinityBody struct {
	Closure         UUID
	ManifestVersion uint64
	Members         []UUID
	Cuts            []NormalCut
	Sources         []SourceCoverage
	Predecessors    []Hash
	Previous        *NormalRef
}

// verifyTxnAffinities (G-T9): member copies of one version are byte-equal
// after TxnSlot, and Previous is the same closure's version minus one.
func verifyTxnAffinities(x txnIndex) error {
	versions := map[struct {
		Closure UUID
		Version uint64
	}]TxnAffinity{}
	return each(x, func(_ NormalRef, _ NormalRecord, a TxnAffinity) error {
		key := struct {
			Closure UUID
			Version uint64
		}{a.Closure, a.ManifestVersion}
		if old, ok := versions[key]; ok && !equalEncoding(txnAffinityOf(old), txnAffinityOf(a)) {
			return failure("normal transaction affinity copies differ")
		}
		versions[key] = a
		if a.Previous != nil {
			p := payloadOf[TxnAffinity](x, *a.Previous)
			if p.Closure != a.Closure || p.ManifestVersion+1 != a.ManifestVersion {
				return failure("normal transaction affinity previous version")
			}
		}
		return nil
	})
}

func txnAffinityOf(a TxnAffinity) txnAffinityBody {
	return txnAffinityBody{a.Closure, a.ManifestVersion, a.Members, a.Cuts, a.Sources, a.Predecessors, a.Previous}
}

// verifyTxnBinds (G-T5, G-T6): a bind follows its protected claim and the
// protected affinity version on every member; the coordinator is the lowest
// member and the participants are members.
func verifyTxnBinds(x txnIndex) error {
	if err := verifyTxnBindRoles(x); err != nil {
		return err
	}
	return each(x, func(_ NormalRef, _ NormalRecord, b TxnBind) error {
		a := x.affinity(b.Affinity)
		for _, member := range a.Members {
			if x.from.has(b.Affinity) { // the start names only whole ones
				break
			}
			if !txnAffinityProtected(x, a, member) {
				return failure("normal transaction bind requires the affinity on every member")
			}
		}
		return nil
	})
}

// verifyTxnBindRoles is the part of the bind rule that needs only the affinity
// copy the bind names.
func verifyTxnBindRoles(x txnIndex) error {
	return each(x, func(_ NormalRef, _ NormalRecord, b TxnBind) error {
		if !x.protected(b.Claim) {
			return failure("normal transaction bind requires a protected claim")
		}
		a := x.affinity(b.Affinity)
		if len(a.Members) == 0 || b.Coordinator != a.Members[0] {
			return failure("normal transaction coordinator is not the lowest affinity member")
		}
		for _, p := range b.Participants {
			if !contains(a.Members, p) {
				return failure("normal transaction bind participant outside the affinity members")
			}
		}
		return nil
	})
}

func txnAffinityProtected(x txnIndex, a TxnAffinity, member UUID) bool {
	for ref, r := range x.graph {
		if p, ok := r.Payload.(TxnAffinity); ok && r.Stream.Volume == member && p.Closure == a.Closure && p.ManifestVersion == a.ManifestVersion && x.protected(ref) {
			return true
		}
	}
	return false
}

// verifyTxnBegins (G-T5, G-T6): the coordinator begin follows the protected
// bind and copies its coordinator, participants and affinity; a participant
// begin follows the protected coordinator begin of the same bind and term.
func verifyTxnBegins(x txnIndex) error {
	return each(x, func(_ NormalRef, _ NormalRecord, b TxnBegin) error {
		bind := payloadOf[TxnBind](x, b.Bind)
		if b.Coordinator != bind.Coordinator || !equalEncoding(b.Participants, bind.Participants) || b.Affinity != bind.Affinity {
			return failure("normal transaction begin differs from its bind coordinator, participants or affinity")
		}
		if b.Role == TxnRoleCoordinator {
			if !x.protected(b.Bind) {
				return failure("normal transaction coordinator begin requires a protected bind")
			}
			return nil
		}
		c := payloadOf[TxnBegin](x, *b.Begin)
		if c.Role != TxnRoleCoordinator || c.Bind != b.Bind || c.Term != b.Term || !x.protected(*b.Begin) {
			return failure("normal transaction participant begin differs from its protected coordinator begin")
		}
		return nil
	})
}

// verifyTxnPrepares (G-T5): a prepare follows its volume's protected begin,
// repeats its coordinator and term, and never follows a protected decision of
// its transaction.
func verifyTxnPrepares(x txnIndex) error {
	return each(x, func(ref NormalRef, _ NormalRecord, p TxnPrepared) error {
		b := payloadOf[TxnBegin](x, p.Begin)
		if !x.protected(p.Begin) {
			return failure("normal transaction prepared requires its volume's protected begin")
		}
		if p.Coordinator != b.Coordinator || p.Term != b.Term {
			return failure("normal transaction prepared differs from its begin coordinator or term")
		}
		return each(x, func(d NormalRef, _ NormalRecord, v TxnDecision) error {
			if v.ID == p.ID && x.protected(d) && x.before(d, ref) {
				return failure("normal transaction prepared after a protected decision")
			}
			return nil
		})
	})
}
