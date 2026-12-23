package sequencer

import (
	"context"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// Quiescent reports that no accepted work is left: nothing queued, no grant
// or barrier outstanding and no PUBLISHED still to be handed to the network.
// Only Submit and SubmitBarrier end it.
func (m *Machine) Quiescent() bool {
	return m.slot == nil && m.barrier == nil && len(m.queued) == 0 && len(m.barriers) == 0
}

// InUse reports whether operation is queued or outstanding.
func (m *Machine) InUse(operation record.UUID) bool { return m.inUse(operation) }

// Coverage returns the durable origin coverage behind the visible cut, one
// entry per stream in the codec's set order (see cover for its limits).
func (m *Machine) Coverage() []record.SourceCoverage { return m.coverage() }

// DenyWaiting answers BUSY the dispatched request that waits for room in the
// ledger, and reports whether there was one. Nothing of it was granted or
// staged; its identity stays reserved, so it comes again as a new operation, as
// after any BUSY. A closed closure needs this: room comes only from a trim, a
// trim needs a checkpoint, and a checkpoint needs a Quiescent Machine.
func (m *Machine) DenyWaiting(ctx context.Context) (bool, error) {
	if s := m.slot; m.poisoned || s == nil || s.phase != planned || !s.waited || s.staged {
		return false, nil
	}
	_, err := m.deny(ctx, fsapi.Busy)
	return true, err
}
