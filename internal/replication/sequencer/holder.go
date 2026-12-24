package sequencer

import (
	"context"
	"errors"
	"fmt"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// Holder is the origin of the outstanding grant: only it can end the slot.
type Holder struct {
	Slot   record.OrderedSlot
	Launch record.Launch
}

// Holder returns who holds the closure's one slot, or false while no grant is
// outstanding.
func (m *Machine) Holder() (Holder, bool) {
	if m.runs.holds() && m.runs.held.granted > 0 {
		return Holder{Slot: m.runs.held.slot, Launch: m.runs.held.request.Origin}, true
	}
	s := m.slot
	if s == nil || s.phase < granted {
		return Holder{}, false
	}
	return Holder{Slot: s.stage.Slot, Launch: s.request.Launch}, true
}

// DenyQueued answers every queued request with code. None of them was granted,
// so none had an effect. The outstanding slot is not touched: that a caller does
// not want to wait for it any longer proves nothing about it. A reply that
// cannot be sent does not keep the others waiting. Queued runs are taken back too;
// their engine answers for them.
func (m *Machine) DenyQueued(ctx context.Context, code fsapi.Errno) error {
	errs := []error{m.denyRuns()}
	for lease, r := range m.queued {
		if err := lease.Release(); err != nil {
			errs = append(errs, fmt.Errorf("%s: release denied lease: %w", errPrefix, err))
			continue
		}
		delete(m.queued, lease)
		errs = append(errs, m.config.Network.Reply(ctx, r.Launch, record.RequestReply{Operation: r.Wire.Operation, State: replyDenied, Code: uint16(code)}))
	}
	return errors.Join(errs...)
}
