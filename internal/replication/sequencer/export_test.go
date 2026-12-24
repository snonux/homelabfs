package sequencer

import (
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// AllowRuns is the switch of the runs. Only this package's tests can turn it before
// part 4d of the one order.
func (m *Machine) AllowRuns(t *testing.T, ledgers map[record.UUID]Ledger, base uint64) error {
	return m.allowRuns(t.Context(), ledgers, base)
}
