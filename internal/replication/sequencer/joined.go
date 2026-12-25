package sequencer

import (
	"context"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
)

// Held is the Machine for the one who takes the stream lock by itself around each call: the
// transaction service. Its phase frames go to the Ledger with the context that holder gives,
// which names the holder of the lock; the Machine's own SubmitRun and PlaceFrame name nobody,
// so a Ledger that checks the holder refuses them.
//
// The context names whoever has the lock now, not the goroutine that calls. So a call through
// this handle from a second goroutine, while the service has the lock, is taken. That each
// call comes under the lock is the rule of the one that has the handle, and nothing here can
// check it: so nobody but the service's own configuration gets one, and nobody passes it on
// (TestNoProductionPathAllowsRuns lists each HeldBy).
type Held struct {
	m      *Machine
	holder func() context.Context
}

var _ origintxn.Order = Held{}

// HeldBy gives the Machine to one holder. Its contexts must have no end.
func (m *Machine) HeldBy(holder func() context.Context) Held { return Held{m, holder} }

// SubmitRun implements origintxn.Order.
func (h Held) SubmitRun(r origintxn.RunRequest) (origintxn.Turn, error) {
	return h.m.submitRun(r, h.holder)
}

// Head implements origintxn.Order.
func (h Held) Head() *record.SelectedRef { return h.m.Head() }

// Base implements origintxn.Order.
func (h Held) Base() uint64 { return h.m.Base() }

// PlaceFrame is Machine.PlaceFrame for this holder.
func (h Held) PlaceFrame(volume record.UUID, encode origintxn.Encode) error {
	_, err := h.m.place(h.holder(), volume, encode)
	return err
}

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
