package normalnode

// The sequencer's gate of a node that serves (T6 slice 6f-1, task ad5;
// docs/spec/Takeover/14-the-rights-of-a-serving-node.md, "The sequencer's gate"). Every step on
// A's stream takes the right of A, inside the stream lock; SerialStream does it for them. This
// file has the exceptions, and what A says once a takeover stopped it.

import (
	"context"
	"errors"
	"fmt"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/fence"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
)

// ErrGateStopped reports that a takeover stopped the right of A. A grants, accepts, selects and
// publishes nothing from then on, and answers no read. The refused step wrote and sent nothing.
var ErrGateStopped = errors.New("normalnode: the sequencer's right is stopped")

// gateRight is the right of A under one authority. *fence.Participant satisfies it.
type gateRight interface {
	// Admit takes the right until done is called, or says that it is gone. It waits for nothing.
	Admit() (done func(), err error)
}

// enter takes the right of A until leave is called. A stream without one asks nobody.
func (s *SerialStream) enter() (leave func(), err error) {
	if s.gate == nil {
		return func() {}, nil
	}
	leave, err = s.gate.Admit()
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrGateStopped, err)
	}
	return leave, nil
}

// stopped is why the right of A is gone, or nil.
func (s *SerialStream) stopped() error {
	leave, err := s.enter()
	if err == nil {
		leave()
	}
	return err
}

// hold is Sequence for a step that sends more after the lock: the right is held until leave,
// which the caller calls in any case.
func (s *SerialStream) hold(ctx context.Context, fn func(context.Context) error) (leave func(), err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	leave, err = s.enter() // under the lock: a step that waited for it is stopped too
	if err != nil {
		return func() {}, err
	}
	token := new(holderToken)
	s.setHolder(token)
	defer s.setHolder(nil)
	return leave, fn(context.WithValue(ctx, holderKey{}, token))
}

// quiet runs fn under the stream lock without the right. Only for what takes back or denies a
// request that was never granted: no frame can be installed, with or without a right.
func (s *SerialStream) quiet(fn func() error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return fn()
}

// ownerStream is A's stream for A's own origin, whose frames hang on OriginChoice.
type ownerStream struct{ *SerialStream }

// Place is origin.SharedStream.
func (o ownerStream) Place(ctx context.Context, encode func(position uint64) ([]byte, error)) (record.NormalRef, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.alloc.Place(ctx, encode)
}

// takeGate hangs the stream of a new closure on the right of A, if this node has rights. Its
// Machine counts its grants where that right looks for the issued frontier.
func (s *roleState) takeGate(c *closure) error {
	if s.cfg.rights == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	right, err := s.rights[c.hash].of(fence.SequencerGate)
	if err != nil {
		return err
	}
	issued := grantsOf(right)
	if issued == nil {
		return fmt.Errorf("%w: the right of A has no count of its grants", ErrNotReady)
	}
	c.serial.gate, c.issued = right, issued
	if c.runs != nil { // a transaction is A's own work, so its steps are the origin's too
		choice, err := s.rights[c.hash].of(fence.OriginChoice)
		if err != nil {
			return err
		}
		c.runs.rights = []*fence.Participant{right, choice}
	}
	return nil
}

// sequenceThen is sequence for a step whose answer goes out after the stream lock: then runs
// if the step went through, and the right of A is held to its end.
func (c *closure) sequenceThen(ctx context.Context, step, then func(context.Context) error) error {
	leave, err := c.serial.hold(ctx, step)
	defer leave()
	c.drive(ctx)
	if err != nil {
		return err
	}
	return then(ctx)
}

// denyStopped answers a request that reached a stopped A: it has no grant and gets none. One
// that A has already is not denied, as it may have a grant; why ends its session.
func (c *closure) denyStopped(ctx context.Context, q sequencer.Request, why error) (e sequencer.Event, err error) {
	err = c.serial.quiet(func() error {
		if c.machine.InUse(q.Wire.Operation) {
			return why
		}
		denied, refused, err := c.refuseBehind(ctx, q) // what the ledger knows is Stale
		if !refused {
			denied, _, err = c.unavailable(ctx, q)
		}
		e = denied
		return err
	})
	return e, err
}

// denyLeft is the sweep of a stopped A: everything that waits without a grant is denied.
func (c *closure) denyLeft() error {
	return c.serial.quiet(func() error {
		c.withdrawEnded()
		c.noteHolder() // a slot that is open at a stopped A stays, and RestartWait names an own one
		return c.machine.DenyUngranted(context.Background(), fsapi.Unavailable)
	})
}

// cancelStopped answers a CANCEL that reached a stopped A. One whose operation has a grant is
// refused with why: A would have to send the grant again.
func (c *closure) cancelStopped(ctx context.Context, header record.ControlHeader, q record.Cancel, why error) error {
	return c.serial.quiet(func() error {
		c.endSync(header.Sender, q.Operation)
		reply := c.machine.CancelFrom(header.Sender, q.Operation)
		if reply.Grant != nil {
			return why
		}
		return c.carrier.Control(ctx, header.Sender, record.NormalControl{Header: reversed(header), Payload: reply})
	})
}

// gateRight takes A's right under the installed authority hash until leave, or says why it is
// gone. Every other node has none, and there it does nothing.
func (r *Replication) gateRight(hash record.Hash) (leave func(), err error) {
	if r.roles == nil {
		return func() {}, nil
	}
	cl, err := r.roles.closureFor(hash)
	if err != nil {
		return func() {}, nil // not A
	}
	return cl.serial.enter()
}

// partnerRight takes the right of B's memory under the authority hash until done is called.
func (r *Replication) partnerRight(hash record.Hash) (done func(), err error) {
	if r.roles == nil || r.roles.cfg.rights == nil {
		return func() {}, nil
	}
	r.roles.mu.Lock()
	right, err := r.roles.rights[hash].of(fence.PartnerMemory)
	r.roles.mu.Unlock()
	if err != nil {
		return nil, err
	}
	return right.Admit()
}
