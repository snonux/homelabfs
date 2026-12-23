package origin

import "git.buetow.org/homelabfs/internal/journal/record"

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
