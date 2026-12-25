package sequencer

import "context"

// NewWithRuns builds the Machine of one authority with runs, and with it what goes over it: the
// phase engine, or the transaction service around it. over gets the Machine to build that;
// nobody else has it before NewWithRuns returns. So a successor's first run, which its
// constructor submits, is queued before any other request, and it goes first.
//
// Runs begin only after B's word (PartnerSays). normalnode's RoleConfig.runs is the one caller,
// which no daemon sets.
//
// If over fails, whatever it may have kept is over a poisoned Machine, which grants nothing.
func NewWithRuns(ctx context.Context, c Config, in RunInputs, over func(*Machine) error) (*Machine, error) {
	m, err := New(c)
	if err != nil {
		return nil, err
	}
	if err := m.allowRuns(ctx, in); err != nil {
		return nil, err
	}
	if err := over(m); err != nil {
		m.poisoned = true
		return nil, err
	}
	return m, nil
}
