package origin

import (
	"bytes"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// Outcome is what a Replied operation did. Cut is its selected slot; Result is
// the durable result; After holds the objects it changed, as A granted them.
type Outcome struct {
	Cut      record.SelectedRef
	Result   record.GrantResult
	NoEffect bool
	After    []record.ObjectEdit
}

// Outcome returns the outcome of a Replied operation, else false: before that
// nothing may be reported as done. The caller must not change it.
func (o *Origin) Outcome(id record.UUID) (Outcome, bool) {
	o.mu.Lock()
	defer o.mu.Unlock()
	op := o.ops[id]
	if op == nil || op.state != Replied {
		return Outcome{}, false
	}
	return Outcome{Cut: *op.selected, Result: op.result, NoEffect: op.choiceKind == choiceDecline, After: op.grant.Mutation.Redo.Objects}, true
}

// OwnResult returns the result that this origin has on its disk, and whether it is of a DECLINE. It may not be published, so under the
// authority of the operation nobody may be told it: only one that came of a takeover, whose history has every such result, may (LabMount.earlier).
func (o *Origin) OwnResult(id record.UUID) (value record.GrantResult, noEffect, ok bool) {
	o.mu.Lock()
	defer o.mu.Unlock()
	op := o.ops[id]
	if op == nil || op.state != Resulted && op.state != Replied {
		return record.GrantResult{}, false, false
	}
	return op.result, op.choiceKind == choiceDecline, true
}

// Unanswered returns the results of the operations that wait for PUBLISHED or for M's acceptance of them, in no order.
func (o *Origin) Unanswered() []record.NormalRef {
	o.mu.Lock()
	defer o.mu.Unlock()
	var out []record.NormalRef
	for _, op := range o.grants {
		if op.state == Resulted {
			out = append(out, *op.resultRef)
		}
	}
	return out
}

// Own returns this origin's durable frames of the operation that grant names, in stream
// order: its fragment, its choice and its result, as far as each is synced. It is nil for a
// grant that this origin does not know, and for an operation that has its reply. A sequencer
// that is its own origin reads them here as the evidence of its slot, and not from the wire.
func (o *Origin) Own(grant record.NormalRef) [][]byte {
	o.mu.Lock()
	defer o.mu.Unlock()
	op := o.grants[grant]
	if op == nil {
		return nil
	}
	out := make([][]byte, len(op.own))
	for i, frame := range op.own {
		out[i] = bytes.Clone(frame)
	}
	return out
}
