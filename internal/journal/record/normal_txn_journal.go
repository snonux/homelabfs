package record

import "slices"

// VerifyJournalTxnGraph is VerifyTxnGraph over the frames that journals can hold. For work
// of the sequencer A's own the memory holder is its partner B, and B's acceptances are only
// in B's RAM: no journal ever has them. Two frames of A prove that they were given, since A
// writes neither before it has B's word:
//
//   - A's certificate of a slot proves that B accepted the choice (phase 2), and A's own
//     choice proves that B accepted the grant if it names that acceptance (phase 1);
//   - any later grant of the same authority proves that B accepted the result (phase 3),
//     since A grants the next slot only behind a protected one.
//
// Such an acceptance may be absent, and the rules then see it as those frames state it.
// Nothing else may be: not an acceptance of A as the holder of another origin, which is in
// A's journal, and not the result at the end of the chain as a protected one. A frame of B
// that is there counts by its own bytes.
func VerifyJournalTxnGraph(recovery NormalRecovery, frames map[NormalRef][]byte) error {
	decoded, err := decodeNormalGraph(recovery, frames)
	if err != nil {
		return err
	}
	absent, err := impliedAcceptances(recovery.Authority, decoded)
	if err != nil {
		return err
	}
	recovery.Graph = slices.Clone(recovery.Graph)
	for ref, r := range absent {
		decoded[ref] = r
		recovery.Graph = append(recovery.Graph, RecoveryNode{Frame: ref, Dependencies: r.Payload.(MemoryAcceptance).Dependencies})
	}
	sortBySetKey(recovery.Graph)
	if _, err := marshal(recovery); err != nil { // complete, acyclic and in bounds
		return err
	}
	if err := verifyDecodedGraph(recovery, decoded, nil); err != nil {
		return err
	}
	x := newTxnIndex(decoded)
	x.acceptedBefore(recovery.Authority)
	return verifyTxnRules(x)
}

// ownGrant returns the grant of ref if it is for work of A's own, whose holder is B.
func ownGrant(a NormalAuthority, graph map[NormalRef]NormalRecord, ref NormalRef) (NormalGrant, bool) {
	g, ok := grantOf(graph[ref])
	return g, ok && ref.Creator == a.Sequencer && g.Slot.Sequencer == a.Sequencer && g.OriginLaunch == a.Sequencer &&
		g.Origin.Origin == a.Sequencer.Node && g.Recipient == a.OwnerPartner
}

// impliedAcceptances lists B's acceptances that A's choices and certificates name and that
// are not in the graph, as those frames state them.
func impliedAcceptances(a NormalAuthority, graph map[NormalRef]NormalRecord) (map[NormalRef]NormalRecord, error) {
	absent := map[NormalRef]NormalRecord{}
	imply := func(by NormalRecord, ref, grant NormalRef, phase uint8, target NormalRef) error {
		if _, there := graph[ref]; there || by.Creator != a.Sequencer {
			return nil
		}
		g, own := ownGrant(a, graph, grant)
		if !own || ref.Kind != NormalAcceptanceKind || ref.Creator != a.OwnerPartner || ref.Stream.Origin != a.OwnerPartner.Node {
			return nil // it stays missing, and the graph incomplete
		}
		if _, twice := absent[ref]; twice {
			return failure("normal graph names one absent acceptance for two phases")
		}
		m := MemoryAcceptance{Grant: grant, Slot: g.Slot, Origin: g.Origin, Recipient: g.Recipient, Phase: phase, Target: target, Dependencies: []NormalRef{target}}
		if phase > 1 {
			m.DurableThrough = target.Sequence
		}
		absent[ref] = NormalRecord{Stream: ref.Stream, Sequence: ref.Sequence, Creator: ref.Creator, Operation: g.Operation, Payload: m}
		return nil
	}
	for _, r := range graph {
		var err error
		switch p := r.Payload.(type) {
		case OriginChoice:
			if p.Prepared != nil {
				err = imply(r, *p.Prepared, p.Grant, 1, p.Grant)
			}
		case SlotSelection:
			err = imply(r, p.Acceptance, p.Grant, 2, p.Choice)
		}
		if err != nil {
			return nil, err
		}
	}
	return absent, nil
}

// acceptedBefore counts the result of each slot of A's own as accepted by B if the same
// authority has a later grant.
func (x txnIndex) acceptedBefore(a NormalAuthority) {
	last := map[Hash]uint64{}
	for ref, r := range x.graph {
		if g, ok := grantOf(r); ok && ref.Creator == a.Sequencer && g.Slot.Sequencer == a.Sequencer {
			last[g.Slot.Authority] = max(last[g.Slot.Authority], g.Slot.Serial)
		}
	}
	for grant, result := range x.result {
		if g, own := ownGrant(a, x.graph, grant); own && g.Slot.Serial < last[g.Slot.Authority] {
			x.accepted[result] = true
		}
	}
}
