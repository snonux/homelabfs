package record

import "fmt"

// VerifyTxnUnseen checks that a view that shows visible (nil: nothing yet) misses no
// effect of the slots after it, up to and including head: each of them is a protected
// phase slot under the authority with this hash and sequencer, and none is a protected
// COMMIT decision, or an install or COMPLETE of one. So a view at visible shows the
// image at head. The predecessors must lead from head exactly to visible, or to serial 1.
//
// An ordinary slot is refused, also a declined one: a view sees each of those. A
// transaction that committed is seen at its COMPLETE; one whose COMPLETE the view does
// not have yet is refused here. Like VerifyTxnCommitted this looks at the exchange of
// each slot and at what that names, not at the older history.
func VerifyTxnUnseen(authority Hash, sequencer Launch, head SelectedRef, visible *SelectedRef, frames TxnFrames) error {
	for at := &head; visible == nil || *at != *visible; {
		if at.Slot.Authority != authority || at.Slot.Sequencer != sequencer {
			return failure("normal slot above the visible cut is not under the installed authority")
		}
		if visible != nil && at.Slot.Serial <= visible.Slot.Serial {
			return failure("normal predecessors do not lead to the visible cut")
		}
		before, err := verifyUnseen(*at, frames)
		if err != nil {
			return fmt.Errorf("slot %d above the visible cut: %w", at.Slot.Serial, err)
		}
		if before == nil {
			if visible != nil || at.Slot.Serial != 1 {
				return failure("normal predecessors do not lead to the visible cut")
			}
			return nil
		}
		if before.Slot.Serial+1 != at.Slot.Serial {
			return failure("normal predecessor does not immediately precede its slot")
		}
		at = before
	}
	return nil
}

// verifyUnseen checks one slot and returns its predecessor.
func verifyUnseen(cut SelectedRef, frames TxnFrames) (*SelectedRef, error) {
	s := txnSpan{frames: frames, graph: map[NormalRef]NormalRecord{}, exchanged: map[NormalRef]bool{}}
	selection, err := loadTxn[SlotSelection](&s, cut.Certificate)
	if err != nil {
		return nil, err
	}
	selected, selection, err := s.exchange(selection.Grant)
	if err != nil {
		return nil, err
	}
	header := s.graph[selection.Grant].Payload.(txnPhase).txnHeader() // exchange checked it
	if selected != cut || header.Slot != cut.Slot || selection.Slot != cut.Slot {
		return nil, failure("normal phase result differs from its cut")
	}
	for ref := range s.exchanged {
		for _, dep := range normalDependencies(s.graph[ref].Payload) {
			if _, err := s.load(dep); err != nil {
				return nil, err
			}
		}
	}
	for ref := range s.exchanged {
		r := s.graph[ref]
		if err := verifyNormalTypedReferences(r.Payload, s.graph, nil, nil); err != nil {
			return nil, err
		}
		if err := verifyNormalLinks(ref, r, s.graph); err != nil {
			return nil, err
		}
	}
	if selection.Outcome == 1 && !withoutEffect(s.graph[selection.Grant].Payload) {
		return nil, failure("normal phase slot has an effect that the view does not show")
	}
	return header.Predecessor, nil
}

// withoutEffect lists the phases that leave the image as it is once they are selected.
// What is not listed counts as an effect.
func withoutEffect(payload any) bool {
	switch p := payload.(type) {
	case TxnSession, TxnFloor, TxnAffinity, TxnClaim, TxnBind, TxnBegin, TxnPrepared, TxnResult:
		return true
	case TxnViewBarrier: // of an ABORT too; the decision below it tells
		return true
	case TxnDecision:
		return p.Outcome == TxnAbort
	case TxnInstall:
		return p.Outcome == TxnAbort
	case TxnComplete:
		return p.Outcome.Outcome == TxnAborted
	}
	return false
}
