package record

import "crypto/sha256"

// validateTxn applies the context-free field rules of the transaction kinds
// (Normal-format.md, "Transaction kinds 40 to 54"). handled is false for any
// other type. Rules that need the record stream are in txnContext; rules that
// need the graph are in VerifyTxnGraph.
func validateTxn(value any) (err error, handled bool) {
	valid, handled, err := validTxnAnchorKinds(value)
	if !handled {
		valid, handled, err = validTxnPhaseKinds(value)
	}
	if !handled || err != nil {
		return err, handled
	}
	if !valid {
		return failure("normal transaction field/state invariant"), true
	}
	return nil, true
}

// validTxnAnchorKinds covers the header, the outcome and the anchor kinds
// 40-44.
func validTxnAnchorKinds(value any) (valid, handled bool, err error) {
	switch v := value.(type) {
	case TxnSlot:
		return validTxnSlot(v), true, nil
	case TxnOutcome:
		return validTxnOutcome(v), true, nil
	case TxnSession:
		valid = (v.State == TxnSessionOpen) == (v.Previous == nil) && (v.State != TxnSessionOpen || v.Floor == 0)
		return valid && (v.Previous == nil || v.Previous.Kind == TxnSessionKind || v.Previous.Kind == TxnFloorKind), true, nil
	case TxnFloor:
		valid = v.Session.Kind == TxnSessionKind && (v.Previous.Kind == TxnSessionKind || v.Previous.Kind == TxnFloorKind) && refKinds(v.Terminal, TxnResultKind)
		return valid && v.NewFloor > v.PreviousFloor && v.NewFloor-v.PreviousFloor <= 1024, true, nil
	case TxnClaim:
		b, err := marshal(v.Original)
		return v.Original.ID == v.ID.Request && v.ID.Digest == sha256.Sum256(b) && v.Session.Kind == TxnSessionKind, true, err
	case TxnBind:
		valid = v.Claim.Kind == TxnClaimKind && v.Affinity.Kind == TxnAffinityKind && contains(v.Participants, v.Coordinator) && contains(v.Participants, v.ID.Request.Session.Anchor)
		return valid && (v.Intent.Kind == 7 || v.Intent.Kind == 4), true, nil
	case TxnResult:
		rejected := v.Outcome.Outcome == TxnRejected
		valid = v.Claim.Kind == TxnClaimKind && (rejected == (v.Bind == nil)) && (rejected == (v.Complete == nil))
		return valid && (v.Bind == nil || v.Bind.Kind == TxnBindKind) && (v.Complete == nil || v.Complete.Kind == TxnCompleteKind), true, nil
	}
	return false, false, nil
}

// validTxnPhaseKinds covers the kinds 45-53.
func validTxnPhaseKinds(value any) (valid, handled bool, err error) {
	switch v := value.(type) {
	case TxnAffinity:
		return validTxnAffinity(v), true, nil
	case TxnHome:
		return v.Install.Kind == TxnInstallKind, true, nil
	case TxnLifetime:
		return validTxnLifetime(v), true, nil
	case TxnBegin:
		valid = v.Bind.Kind == TxnBindKind && v.Affinity.Kind == TxnAffinityKind && contains(v.Participants, v.Coordinator)
		return valid && (v.Role == TxnRoleCoordinator) == (v.Begin == nil) && (v.Begin == nil || v.Begin.Kind == TxnBeginKind), true, nil
	case TxnPrepared:
		b, err := marshal(v.Redo)
		valid = v.Begin.Kind == TxnBeginKind && v.RedoSHA256 == sha256.Sum256(b)
		for _, s := range v.Staging {
			valid = valid && (s.Kind == NormalGrantKind || s.Kind == NormalFragmentKind)
		}
		return valid, true, err
	case TxnDecision:
		return validTxnDecision(v), true, nil
	case TxnInstall:
		valid = v.Decision.Kind == TxnDecisionKind && v.DecisionResult.Kind == NormalResultKind && (v.Outcome != TxnCommit || v.Prepared != nil)
		return valid && (v.Prepared == nil || v.Prepared.Kind == TxnPreparedKind), true, nil
	case TxnViewBarrier:
		valid = v.Decision.Kind == TxnDecisionKind
		for _, i := range v.Installs {
			valid = valid && i.Install.Kind == TxnInstallKind
		}
		return valid, true, nil
	case TxnComplete:
		return v.Decision.Kind == TxnDecisionKind && v.Barrier.Kind == TxnViewBarrierKind && v.Outcome.Outcome != TxnRejected, true, nil
	}
	return false, false, nil
}

// validTxnSlot keeps the NormalGrant rules of the same name for the header.
func validTxnSlot(v TxnSlot) bool {
	a, o := v.Authority, v.Origin
	h, err := NormalAuthorityHash(a)
	if err != nil {
		return false
	}
	valid := v.Slot.Authority == h && v.Slot.Sequencer == a.Sequencer && validPredecessor(v.Slot, v.Predecessor)
	valid = valid && o.Cluster == a.Cluster && contains(a.Admitted, o.Origin) && v.OriginLaunch.Node == o.Origin && validRecipient(a, o.Origin, v.Recipient)
	found := false
	for _, volume := range a.Volumes {
		if volume.Volume == o.Volume {
			found = volume.Generation == o.Generation && volume.Configuration == o.Configuration && volume.Epoch == o.Epoch
		}
	}
	empty := func(r GrantResult) bool { return r.AcceptedBytes == 0 && len(r.Objects) == 0 && len(r.Data) == 0 }
	return valid && found && empty(v.Result) && v.Result.Code == 0 && empty(v.NoEffectResult) && v.NoEffectResult.Code != 0
}

// txnAbortCode reports whether code may end a transaction: a preflight code
// 1-14 or AbortRequested (17). IDConflict and UnknownID are lookup replies.
func txnAbortCode(code uint16) bool {
	return code >= 1 && code <= 14 || code == txnAbortRequested
}

func validTxnOutcome(v TxnOutcome) bool {
	switch v.Outcome {
	case TxnRejected:
		return v.Code >= 1 && v.Code <= 14 && v.Source == nil && v.Replacement == nil && len(v.Committed) == 0 && v.Generation == 0
	case TxnCommitted:
		return v.Code == 0 && v.Source != nil && len(v.Committed) > 0 && v.Generation >= 1
	}
	return txnAbortCode(v.Code) && v.Source == nil && v.Replacement == nil && len(v.Committed) == 0 && v.Generation >= 1
}

func validTxnAffinity(v TxnAffinity) bool {
	a := v.Header.Authority
	valid := v.Closure == a.Closure && len(v.Members) == len(a.Volumes) && len(v.Cuts) == len(v.Members)
	for i := range v.Members {
		valid = valid && i < len(a.Volumes) && v.Members[i] == a.Volumes[i].Volume && v.Cuts[i].Volume == v.Members[i]
	}
	return valid && (v.Previous == nil) == (v.ManifestVersion == 1) && (v.Previous == nil || v.Previous.Kind == TxnAffinityKind)
}

func validTxnLifetime(v TxnLifetime) bool {
	valid := (v.State == TxnLinked) == (v.Nlink >= 1)
	if v.State == TxnPinned {
		valid = valid && len(v.Pins)+len(v.Holds) > 0
	}
	if v.State == TxnReclaimable {
		valid = valid && len(v.Pins) == 0 && len(v.Holds) == 0
	}
	cause := v.Cause.Kind == TxnHomeKind || v.Cause.Kind == TxnLifetimeKind || v.Cause.Kind == TxnInstallKind
	return valid && cause && (v.Previous == nil || v.Previous.Kind == TxnLifetimeKind)
}

func validTxnDecision(v TxnDecision) bool {
	commit := v.Outcome == TxnCommit
	valid := v.Begin.Kind == TxnBeginKind && (v.Code == 0) == commit && (commit || txnAbortCode(v.Code)) && (!commit || len(v.Prepares) > 0)
	for _, p := range v.Prepares {
		valid = valid && p.Prepared.Kind == TxnPreparedKind
	}
	return valid && (v.Adopted == nil || v.Adopted.Kind == TxnDecisionKind)
}

// txnContext binds a phase grant to its record: A creates it in its stream
// for a member volume, and Origin is O's stream for that volume history. The
// stream-volume rules of each kind follow.
func txnContext(r NormalRecord, p txnPhase) error {
	h := p.txnHeader()
	if r.Creator != h.Slot.Sequencer || !sameOriginHistory(r.Stream, h.Origin) {
		return failure("normal phase grant creator/stream binding")
	}
	if !txnStreamRules(r.Stream.Volume, r.Payload) {
		return failure("normal transaction stream volume binding")
	}
	return nil
}

func txnStreamRules(volume UUID, payload any) bool {
	switch v := payload.(type) {
	case TxnSession:
		return v.Anchor == volume
	case TxnClaim:
		return v.ID.Request.Session.Anchor == volume
	case TxnBind:
		return v.ID.Request.Session.Anchor == volume
	case TxnResult:
		return v.ID.Request.Session.Anchor == volume
	case TxnAffinity:
		return contains(v.Members, volume)
	case TxnHome:
		valid := v.Install.Stream.Volume == volume
		for _, e := range v.Edits {
			valid = valid && e.Object.Home == volume && e.Volume != volume
		}
		return valid
	case TxnLifetime:
		return v.Object.Home == volume
	case TxnBegin:
		return contains(v.Participants, volume) && (v.Role == TxnRoleCoordinator) == (volume == v.Coordinator)
	case TxnPrepared:
		return v.Begin.Stream.Volume == volume && txnLocalRedo(v.Redo, volume)
	case TxnDecision:
		return v.Begin.Stream.Volume == volume
	case TxnInstall:
		return v.Prepared == nil || v.Prepared.Stream.Volume == volume
	case TxnViewBarrier:
		return v.Decision.Stream.Volume == volume
	case TxnComplete:
		return v.Decision.Stream.Volume == volume && v.Barrier.Stream.Volume == volume
	}
	return true
}

// txnLocalRedo requires every edited object, ledger, entry parent and parent
// directory to live in volume; entry targets may be foreign.
func txnLocalRedo(redo Redo, volume UUID) bool {
	valid := true
	for _, e := range redo.Objects {
		valid = valid && e.Object.Home == volume
	}
	for _, e := range redo.Ledgers {
		valid = valid && e.Object.Home == volume
	}
	for _, e := range redo.Entries {
		valid = valid && e.Parent.Home == volume
	}
	for _, e := range redo.Parents {
		valid = valid && e.Directory.Home == volume
	}
	return valid
}

// txnSortKey is the set key of the transaction helper types.
func txnSortKey(value any) (key []byte, err error, ok bool) {
	switch v := value.(type) {
	case TxnPrepareRef:
		key, err = marshal(v.Volume)
	case TxnInstallRef:
		key, err = marshal(v.Volume)
	case TxnDomain:
		key, err = marshal(v.Domain)
	case HomeEdit:
		key, err = marshal(struct {
			Object ObjectID
			Volume UUID
			Parent ObjectID
			Name   string
		}{v.Object, v.Volume, v.Parent, v.Name})
	default:
		return nil, nil, false
	}
	return key, err, true
}
