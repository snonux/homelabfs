package origintxn

import (
	"git.buetow.org/homelabfs/internal/journal/record"
)

// stageOrder is the progression of the semantic records of one transaction.
var stageOrder = []uint16{record.TxnClaimKind, record.TxnBindKind, record.TxnBeginKind, record.TxnPreparedKind, record.TxnDecisionKind,
	record.TxnInstallKind, record.TxnViewBarrierKind, record.TxnCompleteKind, record.TxnResultKind}

// Evidence is what one origin's durable journal alone proves about one
// transaction. A phase counts as protected there when the journal holds the
// fragment that encloses its grant, O's COMMIT choice and the NormalResult
// that binds A's selection. Chosen lists the kinds with a durable COMMIT
// choice, protected or not: a chosen but unprotected decision is unresolved
// and belongs to closure takeover; it is never read as ABORT.
type Evidence struct {
	ID       record.TxnID
	Stage    uint16
	Chosen   map[uint16]bool
	Redo     map[record.UUID]record.Redo
	Complete *record.TxnComplete
	Result   *record.TxnResult
}

// Committed reports a durable protected COMPLETE with outcome COMMITTED:
// the transaction's effects are visible after any recovery.
func (e Evidence) Committed() bool {
	return e.Complete != nil && e.Complete.Outcome.Outcome == record.TxnCommitted
}

// surveyed is one grant the journal encloses and what follows it.
type surveyed struct {
	payload        any
	volume         record.UUID
	chosen, result bool
}

// Survey reads one origin's durable frames. It decodes them only: it proves
// neither their sync nor A's selection bytes, which lived in RAM.
func Survey(durable [][]byte) (map[record.RequestID]Evidence, error) {
	grants := map[record.NormalRef]*surveyed{}
	var later []record.NormalRecord
	for _, raw := range durable {
		rec, err := record.DecodeNormal(raw)
		if err != nil {
			return nil, err
		}
		f, ok := rec.Payload.(record.OriginFragment)
		if !ok {
			later = append(later, rec)
			continue
		}
		g, err := decodeGrant(f.GrantBytes)
		if err != nil {
			return nil, err
		}
		grants[g.ref] = &surveyed{payload: g.rec.Payload, volume: g.rec.Stream.Volume}
	}
	for _, rec := range later {
		switch p := rec.Payload.(type) {
		case record.OriginChoice:
			if g := grants[p.Grant]; g != nil && p.Choice == 1 {
				g.chosen = true
			}
		case record.NormalResult:
			if g := grants[p.Grant]; g != nil {
				g.result = true
			}
		}
	}
	out := map[record.RequestID]Evidence{}
	for ref, g := range grants {
		if id, ok := idOf(g.payload); ok {
			e := out[id.Request]
			if e.Chosen == nil {
				e = Evidence{ID: id, Chosen: map[uint16]bool{}, Redo: map[record.UUID]record.Redo{}}
			}
			out[id.Request] = e.add(ref.Kind, g)
		}
	}
	return out, nil
}

func (e Evidence) add(kind uint16, g *surveyed) Evidence {
	if !g.chosen {
		return e
	}
	e.Chosen[kind] = true
	if !g.result {
		return e
	}
	if stageIndex(kind) > stageIndex(e.Stage) {
		e.Stage = kind
	}
	switch p := g.payload.(type) {
	case record.TxnPrepared:
		e.Redo[g.volume] = p.Redo
	case record.TxnComplete:
		e.Complete = &p
	case record.TxnResult:
		e.Result = &p
	}
	return e
}

func stageIndex(kind uint16) int {
	for i, k := range stageOrder {
		if k == kind {
			return i
		}
	}
	return -1
}

// idOf returns the transaction a semantic record belongs to.
func idOf(payload any) (record.TxnID, bool) {
	switch p := payload.(type) {
	case record.TxnClaim:
		return p.ID, true
	case record.TxnBind:
		return p.ID, true
	case record.TxnBegin:
		return p.ID, true
	case record.TxnPrepared:
		return p.ID, true
	case record.TxnDecision:
		return p.ID, true
	case record.TxnInstall:
		return p.ID, true
	case record.TxnViewBarrier:
		return p.ID, true
	case record.TxnComplete:
		return p.ID, true
	case record.TxnResult:
		return p.ID, true
	}
	return record.TxnID{}, false
}
