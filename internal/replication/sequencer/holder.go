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
	if m.runs.granted() {
		return Holder{Slot: m.runs.held.slot, Launch: m.runs.held.request.Origin}, true
	}
	s := m.slot
	if s == nil || s.phase < granted {
		return Holder{}, false
	}
	return Holder{Slot: s.stage.Slot, Launch: s.request.Launch}, true
}

// RunSlot reports that the slot that Holder names is a phase slot of a run: its service ends
// it, and no origin. Also for a run that cannot end, which RunHolds denies.
func (m *Machine) RunSlot() bool { return m.runs.granted() }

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

// DenyUngranted is DenyQueued for an A that grants nothing more. It answers the dispatched
// request too, unless something of it is staged or it has its grant.
func (m *Machine) DenyUngranted(ctx context.Context, code fsapi.Errno) error {
	denied := m.DenyQueued(ctx, code)
	s := m.slot
	if s == nil || s.phase > planned || s.staged {
		return denied
	}
	m.slot = nil
	return errors.Join(denied, s.lease.Release(),
		m.config.Network.Reply(ctx, s.request.Launch, record.RequestReply{Operation: s.request.Wire.Operation, State: replyDenied, Code: uint16(code)}))
}
