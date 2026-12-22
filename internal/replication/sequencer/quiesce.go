package sequencer

import "git.buetow.org/homelabfs/internal/journal/record"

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
