package record

import (
	"bytes"
	"sort"
)

// sortBySetKey orders items by their wire set key.
func sortBySetKey[T any](items []T) {
	sort.SliceStable(items, func(i, j int) bool {
		a, _ := sortKey(items[i])
		b, _ := sortKey(items[j])
		return bytes.Compare(a, b) < 0
	})
}

// txnBindOfDecision follows decision -> coordinator begin -> bind.
func txnBindOfDecision(x txnIndex, d TxnDecision) TxnBind {
	return payloadOf[TxnBind](x, payloadOf[TxnBegin](x, d.Begin).Bind)
}

// verifyTxnDecisions (G-T5, G-T7): a decision follows the protected
// coordinator begin; a COMMIT names one protected prepare per participant
// with that prepare's own selection and redo hash.
func verifyTxnDecisions(x txnIndex) error {
	if err := each(x, func(_ NormalRef, _ NormalRecord, d TxnDecision) error {
		b := payloadOf[TxnBegin](x, d.Begin)
		if b.Role != TxnRoleCoordinator || !x.protected(d.Begin) {
			return failure("normal transaction decision requires the protected coordinator begin")
		}
		if d.Outcome == TxnCommit && len(d.Prepares) != len(b.Participants) {
			return failure("normal transaction COMMIT requires every participant's prepare")
		}
		for i, entry := range d.Prepares {
			p := payloadOf[TxnPrepared](x, entry.Prepared)
			selected, ok := x.committed(entry.Prepared)
			valid := entry.Prepared.Stream.Volume == entry.Volume && p.ID == d.ID && p.RedoSHA256 == entry.RedoSHA256 && ok && selected == entry.Selected
			if d.Outcome == TxnCommit {
				valid = valid && entry.Volume == b.Participants[i] && x.protected(entry.Prepared)
			}
			if !valid {
				return failure("normal transaction COMMIT requires every participant's prepare")
			}
		}
		return nil
	}); err != nil {
		return err
	}
	return verifyTxnDecisionTerms(x)
}

type txnDecisionSlot struct {
	Coordinator UUID
	Request     RequestID
	Term        uint64
}

// verifyTxnDecisionTerms (G-T7): one decision per (coordinator, request,
// term), a term never proposes both values, and a later term after a
// protected COMMIT adopts it with the same outcome and prepares.
func verifyTxnDecisionTerms(x txnIndex) error {
	slots := map[txnDecisionSlot]NormalRef{}
	return each(x, func(ref NormalRef, _ NormalRecord, d TxnDecision) error {
		key := txnDecisionSlot{payloadOf[TxnBegin](x, d.Begin).Coordinator, d.ID.Request, d.Term}
		if old, ok := slots[key]; ok && old != ref {
			o := payloadOf[TxnDecision](x, old)
			if o.Outcome != d.Outcome || !x.noEffect(old) && !x.noEffect(ref) {
				return failure("normal transaction conflicting decisions in one term")
			}
		}
		slots[key] = ref
		if d.Adopted != nil {
			a := payloadOf[TxnDecision](x, *d.Adopted)
			if a.ID != d.ID || a.Term >= d.Term || a.Outcome != d.Outcome || !equalEncoding(a.Prepares, d.Prepares) {
				return failure("normal transaction adopted decision differs")
			}
		}
		return each(x, func(c NormalRef, _ NormalRecord, v TxnDecision) error {
			if v.ID == d.ID && v.Outcome == TxnCommit && v.Term < d.Term && x.protected(c) && d.Adopted == nil {
				return failure("normal transaction later decision does not adopt the protected COMMIT")
			}
			return nil
		})
	})
}

// verifyTxnInstalls (G-T5): an install follows the protected decision, names
// its own selection and result, repeats its outcome and, for COMMIT, names
// the decision's prepare for the install's volume.
func verifyTxnInstalls(x txnIndex) error {
	return each(x, func(ref NormalRef, r NormalRecord, i TxnInstall) error {
		d := payloadOf[TxnDecision](x, i.Decision)
		selected, ok := x.committed(i.Decision)
		valid := x.protected(i.Decision) && ok && selected == i.DecisionSelected && x.result[i.Decision] == i.DecisionResult && i.Outcome == d.Outcome
		var entry *NormalRef
		for _, p := range d.Prepares {
			if p.Volume == r.Stream.Volume {
				entry = &p.Prepared
			}
		}
		if d.Outcome == TxnCommit {
			valid = valid && entry != nil && i.Prepared != nil && *i.Prepared == *entry
		} else {
			valid = valid && (i.Prepared == nil || entry != nil && *i.Prepared == *entry)
		}
		if !valid {
			return failure("normal transaction install differs from its decision")
		}
		return nil
	})
}

// verifyTxnBarriers (G-T5): the barrier names every participant's protected
// install of its decision with that install's selection, and cuts every
// closure member of the bound affinity.
func verifyTxnBarriers(x txnIndex) error {
	return each(x, func(_ NormalRef, _ NormalRecord, v TxnViewBarrier) error {
		bind := txnBindOfDecision(x, payloadOf[TxnDecision](x, v.Decision))
		members := payloadOf[TxnAffinity](x, bind.Affinity).Members
		valid := len(v.Installs) == len(bind.Participants) && len(v.Cuts) == len(members)
		for i, entry := range v.Installs {
			install := payloadOf[TxnInstall](x, entry.Install)
			selected, ok := x.committed(entry.Install)
			valid = valid && entry.Volume == bind.Participants[i] && entry.Install.Stream.Volume == entry.Volume && install.Decision == v.Decision && x.protected(entry.Install) && ok && selected == entry.Selected
		}
		for i := range v.Cuts {
			valid = valid && i < len(members) && v.Cuts[i].Volume == members[i]
		}
		if !valid {
			return failure("normal transaction barrier misses a protected install or a member cut")
		}
		return nil
	})
}

// verifyTxnCompletes (G-T5): COMPLETE follows the protected barrier of the
// same decision and states exactly the decision's outcome and code and the
// barrier's generation and cuts.
func verifyTxnCompletes(x txnIndex) error {
	return each(x, func(_ NormalRef, _ NormalRecord, c TxnComplete) error {
		b := payloadOf[TxnViewBarrier](x, c.Barrier)
		d := payloadOf[TxnDecision](x, c.Decision)
		o := c.Outcome
		valid := x.protected(c.Barrier) && b.Decision == c.Decision && (o.Outcome == TxnCommitted) == (d.Outcome == TxnCommit)
		valid = valid && o.Code == d.Code && o.Generation == b.Generation && (o.Outcome != TxnCommitted || equalEncoding(o.Committed, b.Cuts))
		if !valid {
			return failure("normal transaction complete differs from its barrier or decision")
		}
		return nil
	})
}

// verifyTxnResults (G-T5): REJECTED follows the protected claim; any other
// result follows the protected COMPLETE of its own bind and repeats its
// outcome byte for byte.
func verifyTxnResults(x txnIndex) error {
	return each(x, func(_ NormalRef, _ NormalRecord, r TxnResult) error {
		if r.Outcome.Outcome == TxnRejected {
			if !x.protected(r.Claim) {
				return failure("normal transaction REJECTED result requires a protected claim")
			}
			return nil
		}
		c := payloadOf[TxnComplete](x, *r.Complete)
		begin := payloadOf[TxnBegin](x, payloadOf[TxnDecision](x, c.Decision).Begin)
		if !x.protected(*r.Complete) || begin.Bind != *r.Bind || payloadOf[TxnBind](x, *r.Bind).Claim != r.Claim {
			return failure("normal transaction result requires its own protected COMPLETE")
		}
		if !equalEncoding(r.Outcome, c.Outcome) {
			return failure("normal transaction result outcome differs from COMPLETE")
		}
		return nil
	})
}

// verifyTxnHomes (G-T10): a home ledger follows its protected install and
// equals the foreign entries of the installed prepare's ledgers; a lifetime
// follows its protected cause and chains on the same object.
func verifyTxnHomes(x txnIndex) error {
	if err := each(x, func(_ NormalRef, r NormalRecord, h TxnHome) error {
		i := payloadOf[TxnInstall](x, h.Install)
		if !x.protected(h.Install) || i.Prepared == nil || !equalEncoding(h.Edits, txnForeignEdits(payloadOf[TxnPrepared](x, *i.Prepared).Redo, r.Stream.Volume)) {
			return failure("normal transaction home edits differ from the install's foreign ledger entries")
		}
		return nil
	}); err != nil {
		return err
	}
	return each(x, func(_ NormalRef, _ NormalRecord, l TxnLifetime) error {
		if !x.protected(l.Cause) || l.Previous != nil && payloadOf[TxnLifetime](x, *l.Previous).Object != l.Object {
			return failure("normal transaction lifetime cause or previous object")
		}
		return nil
	})
}

// txnForeignEdits lists the ledger references whose parent lives outside
// home, sorted by the HomeEdit set key.
func txnForeignEdits(redo Redo, home UUID) []HomeEdit {
	edits := []HomeEdit{}
	add := func(object ObjectID, action uint8, refs []Reference) {
		for _, ref := range refs {
			if ref.Parent.Home != home {
				edits = append(edits, HomeEdit{object, action, ref.Parent.Home, ref.Parent, ref.Name, ref.EntryRevision})
			}
		}
	}
	for _, l := range redo.Ledgers {
		add(l.Object, TxnHomeAdd, l.Add)
		add(l.Object, TxnHomeRemove, l.Remove)
	}
	sortBySetKey(edits)
	return edits
}

type txnRoleKey struct {
	ID     TxnID
	Kind   uint16
	Volume UUID
	Term   uint64
	Op     UUID
}

// verifyTxnRoles (G-T11): at most one COMMIT-selected phase grant per (ID,
// kind, stream volume, term); kinds 40, 41 and 45-47 key by their operation
// UUID, as kind 3 does. A NO_EFFECT phase grant does not count.
func verifyTxnRoles(x txnIndex) error {
	roles := map[txnRoleKey]NormalRef{}
	for ref, r := range x.graph {
		if _, ok := r.Payload.(txnPhase); !ok {
			continue
		}
		if _, ok := x.committed(ref); !ok {
			continue
		}
		key := txnRoleKey{Kind: ref.Kind}
		if id, ok := txnIDOf(r.Payload); ok {
			key.ID, key.Volume, key.Term = id, r.Stream.Volume, txnTerm(x, r.Payload)
		} else {
			key.Op = r.Operation
		}
		if old, ok := roles[key]; ok && old != ref {
			return failure("normal transaction duplicate protected phase grant for one role")
		}
		roles[key] = ref
	}
	return nil
}

func txnTerm(x txnIndex, p any) uint64 {
	switch v := p.(type) {
	case TxnBegin:
		return v.Term
	case TxnPrepared:
		return v.Term
	case TxnDecision:
		return v.Term
	case TxnInstall:
		return payloadOf[TxnDecision](x, v.Decision).Term
	case TxnViewBarrier:
		return payloadOf[TxnDecision](x, v.Decision).Term
	case TxnComplete:
		return payloadOf[TxnDecision](x, v.Decision).Term
	}
	return 0
}
