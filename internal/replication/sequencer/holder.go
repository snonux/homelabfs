package sequencer

import (
	"context"
	"errors"
	"fmt"
	"time"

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

// Abandon gives back every place in the budget that this Machine has, that of an open slot too, and ends the Machine. The budget may be
// that of a later Machine, which gets no turn as long as this one has it. The caller knows that nobody asks this one any more, and that
// what became of its open slot was decided elsewhere (a takeover in which A stayed, task n15). Nobody gets an answer. A Machine
// with runs is not abandoned.
func (m *Machine) Abandon() error {
	if m.runs.gave() {
		return fmt.Errorf("%s: a run keeps what it has", errPrefix)
	}
	m.poisoned, m.abandoned = true, true
	var errs []error
	for lease := range m.queued {
		if err := lease.Release(); err != nil {
			errs = append(errs, err)
			continue
		}
		delete(m.queued, lease)
	}
	for lease := range m.barriers {
		if err := lease.Release(); err != nil {
			errs = append(errs, err)
			continue
		}
		delete(m.barriers, lease)
	}
	if s := m.slot; s != nil {
		if err := s.lease.Release(); err != nil {
			errs = append(errs, err)
		} else {
			m.slot = nil
		}
	}
	if b := m.barrier; b != nil {
		if err := b.lease.Release(); err != nil {
			errs = append(errs, err)
		} else {
			m.barrier = nil
		}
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

// AnswerRoomWait bounds the wait for room in A's journal without runs.
// Hold the stream lock from reading now through this call. Count from
// the first look at this dispatched write. A withdrawal or a grant ends
// its wait, even when the next write will use the same serial.
func (m *Machine) AnswerRoomWait(ctx context.Context, now time.Time, limit time.Duration) error {
	s := m.slot
	if m.runs != nil || m.poisoned || s == nil || s.phase != planned || !s.waited || !s.full {
		return nil
	}
	if s.roomSince == nil {
		s.roomSince = new(now)
		return nil
	}
	if now.Sub(*s.roomSince) < limit {
		return nil
	}
	// The append itself can return ErrNoRoom before writing anything.
	// In that case the view holds a candidate. Drop it before replying.
	if err := m.unstage(); err != nil {
		return err
	}
	_, err := m.deny(ctx, fsapi.Busy)
	return errors.Join(err, m.DenyQueued(ctx, fsapi.Unavailable))
}
