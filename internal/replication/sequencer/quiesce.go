package sequencer

import (
	"context"
	"slices"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// Quiescent reports that no accepted work is left: nothing queued, no grant
// or barrier outstanding and no PUBLISHED still to be handed to the network.
// Only Submit, SubmitBarrier and SubmitRun end it.
func (m *Machine) Quiescent() bool {
	return m.slot == nil && m.barrier == nil && len(m.queued) == 0 && len(m.barriers) == 0 && !m.runs.any()
}

// Between reports that the closure is between two slots: the view shows every
// slot that was ever granted. Unlike Quiescent it allows queued requests, and
// one at the head that waits for a plan or for room, and a run that has its turn but
// no grant (it waits for its gate, or for room), as none of them changed the
// view or A's stream. A poisoned Machine is never between: what its last frame
// left in the stream is unknown.
func (m *Machine) Between() bool {
	s := m.slot
	return !m.poisoned && m.barrier == nil && !m.runs.granted() && (s == nil || s.phase <= planned && !s.staged)
}

// InUse reports whether operation is queued or outstanding.
func (m *Machine) InUse(operation record.UUID) bool { return m.inUse(operation) }

// Coverage returns the durable origin coverage behind the visible cut, one
// entry per stream in the codec's set order (see cover for its limits).
func (m *Machine) Coverage() []record.SourceCoverage { return m.coverage() }

// Chosen is the durable origin coverage behind the outstanding slot once its certificate is on A's
// disk, and nil for no such slot. Coverage has it only when the slot is published.
func (m *Machine) Chosen() []record.SourceCoverage {
	if m.slot == nil || m.slot.phase != selected {
		return nil
	}
	return slices.Clone(m.slot.evidence.Sources)
}

// DenyWaiting answers BUSY the dispatched request that waits for room in the
// ledger, or for the proof of its predecessor above a run, and reports whether there was one. Nothing of it was granted or
// staged; its identity stays reserved, so it comes again as a new operation, as
// after any BUSY. A closed closure needs this: room comes only from a trim, a
// trim needs a checkpoint, and a checkpoint needs a Quiescent Machine. A run that has
// its turn and no grant is taken back in the same way; its engine answers for it.
func (m *Machine) DenyWaiting(ctx context.Context) (bool, error) {
	if denied, err := m.denyHeldRun(); denied {
		return true, err
	}
	if s := m.slot; m.poisoned || s == nil || s.phase != planned || !s.waited || s.staged {
		return false, nil
	}
	_, err := m.deny(ctx, fsapi.Busy)
	return true, err
}
