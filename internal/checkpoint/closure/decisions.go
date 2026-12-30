package closure

import (
	"bytes"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// RuleDecisions: a transaction ref (kinds 40-53) without the typed graph, a
// typed graph that record.VerifyJournalTxnGraph refuses or that is of another
// authority, or Decisions that are not exactly the selected phase grants of
// the open transactions at K.
const RuleDecisions Rule = "decisions"

// TxnGraph is the typed transaction graph of the committed view: the only
// input through which a manifest may name transaction frames (task SN24).
// Verify runs record.VerifyJournalTxnGraph on it, since a view of journals
// lacks what B accepted in RAM for A's own work. Like every graph check it
// proves byte-graph consistency only.
type TxnGraph struct {
	Recovery record.NormalRecovery
	Frames   map[record.NormalRef][]byte
	// Start is the start inside the authority that all Frames lie behind, nil for whole journals.
	Start *record.MixedClosureCheckpoint
}

func (g TxnGraph) verify() error {
	if g.Start != nil {
		return record.VerifyJournalTxnGraphBehind(g.Recovery, g.Frames, *g.Start)
	}
	return record.VerifyJournalTxnGraph(g.Recovery, g.Frames)
}

// txnIdentity returns the request a per-transaction phase belongs to (kinds
// 42-44 and 48-53). Sessions, floors, affinities, homes and lifetimes belong
// to no single transaction.
func txnIdentity(payload any) (record.RequestID, bool) {
	switch p := payload.(type) {
	case record.TxnClaim:
		return p.ID.Request, true
	case record.TxnBind:
		return p.ID.Request, true
	case record.TxnResult:
		return p.ID.Request, true
	case record.TxnBegin:
		return p.ID.Request, true
	case record.TxnPrepared:
		return p.ID.Request, true
	case record.TxnDecision:
		return p.ID.Request, true
	case record.TxnInstall:
		return p.ID.Request, true
	case record.TxnViewBarrier:
		return p.ID.Request, true
	case record.TxnComplete:
		return p.ID.Request, true
	}
	return record.RequestID{}, false
}

// Decisions returns the canonical Decisions set of a checkpoint at K: every
// phase grant, COMMIT-selected at or below K in K's lineage, of each
// transaction whose TxnResult is not selected at or below K. A terminal
// transaction is carried by the baseline ledgers instead. The result is in
// the wire set order.
func Decisions(g TxnGraph, k record.SelectedRef) ([]record.NormalRef, error) {
	selected := map[record.NormalRef]bool{}
	phases := map[record.NormalRef]record.RequestID{}
	for ref, raw := range g.Frames {
		r, err := record.DecodeNormal(raw)
		if err != nil {
			return nil, err
		}
		if s, ok := r.Payload.(record.SlotSelection); ok {
			inLineage := s.Slot.Authority == k.Slot.Authority && s.Slot.Sequencer == k.Slot.Sequencer && s.Slot.Serial <= k.Slot.Serial
			selected[s.Grant] = selected[s.Grant] || inLineage && s.Outcome == 1
		}
		if id, ok := txnIdentity(r.Payload); ok {
			phases[ref] = id
		}
	}
	terminal := map[record.RequestID]bool{}
	for ref, id := range phases {
		terminal[id] = terminal[id] || selected[ref] && ref.Kind == record.TxnResultKind
	}
	out := []record.NormalRef{}
	for ref, id := range phases {
		if selected[ref] && !terminal[id] {
			out = append(out, ref)
		}
	}
	slices.SortFunc(out, compareRefs)
	return out, nil
}

func compareRefs(a, b record.NormalRef) int {
	x, _ := record.EncodeNormalRef(a)
	y, _ := record.EncodeNormalRef(b)
	return bytes.Compare(x, y)
}

// txnRange is the transaction kind range 40-54 (54 is reserved without layout).
func txnRange(kind uint16) bool {
	return kind >= record.TxnSessionKind && kind <= record.TxnCompleteKind+1
}

// transactionRefs lists every ref of the manifest in the transaction range
// (kinds 40-54): slot grants, unresolved grants, graph nodes and Decisions.
func transactionRefs(m record.ClosureCheckpoint) []record.NormalRef {
	refs := slices.Concat(m.Unresolved, m.Decisions)
	for _, s := range m.Slots {
		refs = append(refs, s.Grant)
	}
	for _, n := range m.Graph {
		refs = append(append(refs, n.Frame), n.Dependencies...)
	}
	return slices.DeleteFunc(refs, func(r record.NormalRef) bool { return !txnRange(r.Kind) })
}

// checkTransactions admits transaction frames only through the typed graph:
// without it any transaction ref is refused; with it the graph must be of
// the manifest's authority and pass VerifyJournalTxnGraph, every transaction ref
// must be one of its frames, and Decisions must equal Decisions(graph, K)
// and lie inside the listed source cuts.
func checkTransactions(m record.ClosureCheckpoint, cuts sourceIndex, g *TxnGraph) error {
	refs := transactionRefs(m)
	if g == nil {
		if len(refs) != 0 {
			return refuse(RuleDecisions, "%d transaction refs without the typed transaction graph", len(refs))
		}
		return nil
	}
	if h, err := record.NormalAuthorityHash(g.Recovery.Authority); err != nil || h != m.Authority {
		return refuse(RuleDecisions, "typed graph is not of the manifest's authority")
	}
	if err := g.verify(); err != nil {
		return refuse(RuleDecisions, "typed graph: %v", err)
	}
	for _, r := range refs {
		if _, ok := g.Frames[r]; !ok {
			return refuse(RuleDecisions, "transaction frame %s:%d is not in the typed graph", r.Stream.Origin, r.Sequence)
		}
	}
	want, err := Decisions(*g, m.Cut)
	if err != nil {
		return refuse(RuleDecisions, "typed graph: %v", err)
	}
	if !slices.Equal(want, m.Decisions) {
		return refuse(RuleDecisions, "%d decisions, want exactly the %d selected phase grants of the open transactions", len(m.Decisions), len(want))
	}
	return cuts.require("decision", m.Decisions...)
}
