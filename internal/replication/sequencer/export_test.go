package sequencer

import (
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// AllowRuns is the switch of the runs. Only this package's tests can turn it before
// part 4d of the one order.
func (m *Machine) AllowRuns(t *testing.T, ledgers map[record.UUID]Ledger, base uint64) error {
	if err := m.allowRuns(t.Context(), ledgers, base); err != nil {
		return err
	}
	return m.PartnerKnowsOrder(m.config.Authority.OwnerPartner)
}

// AllowRunsAlone leaves out B's word.
func (m *Machine) AllowRunsAlone(t *testing.T, ledgers map[record.UUID]Ledger, base uint64) error {
	return m.allowRuns(t.Context(), ledgers, base)
}
