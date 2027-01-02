package origin

import (
	"context"
	"errors"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// What an origin with Config.Resume does about operations in doubt (task 9d5,
// slice 2a; docs/design/Core-client-io.md, "A holder that stops, goes away or is
// slow"). Only this origin can end the slot of its grant, so it has to speak
// again after a lost session, and to finish before it stops.

// CancelReply states (sequencer's).
const (
	cancelWithdrawn uint8 = 1
	cancelUnknown   uint8 = 3
)

// Resume sends again, on the session that Return bound, what A may have missed
// of each operation that was in doubt then, and CANCEL for each barrier: its Sync has
// failed, and A may still hold the cut. The caller calls it once that
// session is READY; further calls do nothing. After an error the caller ends the
// session, and the next one starts over: A takes every message a second time.
func (o *Origin) Resume(ctx context.Context) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	leave, err := o.enter()
	if err != nil {
		return nil
	}
	defer leave()
	// The barriers first: an operation may stand behind the frame of a lost one, and its DURABLE covers that frame too. If
	// this node is lost then, M must have it, else its copy of the stream has a gap for good.
	ends := o.ends
	o.ends = nil
	for _, id := range ends {
		if err := o.sendLost(ctx, o.barriers[id]); err != nil {
			return err
		}
		if err := o.sendCancel(ctx, id); err != nil {
			return err
		}
	}
	again := o.again
	o.again = nil
	for _, op := range again {
		if op.closed() {
			continue
		}
		if err := o.resend(ctx, op); err != nil {
			return err
		}
	}
	return nil
}

// sendLost sends the frame of a barrier that is to be cancelled, if this origin synced one: it
// stays in the stream, and M may have missed it. It asks for nothing. CANCEL follows on the
// same connection, and there is no DURABLE, which goes on another one: a barrier's frame is
// never sent before its sync.
func (o *Origin) sendLost(ctx context.Context, b *barrierOp) error {
	peer, ok := o.cfg.Peer.(LostBarrierPeer)
	if !ok || b == nil || b.frame == nil || !peer.KeepsLostBarrier(o.m) {
		return nil
	}
	return o.cfg.Peer.Data(ctx, o.m, b.frame)
}

// closed reports that nothing about op is in doubt.
func (op *operation) closed() bool {
	return op.state == Replied || op.refused || op.withdrawn && op.grantFrame == nil
}

// open counts the operations in doubt.
func (o *Origin) open() (n int) {
	for _, op := range o.ops {
		if !op.closed() {
			n++
		}
	}
	return n
}

// resend goes on from op's durable state. A REQUEST is never repeated: A forgot
// it with the session, so it would get a new slot, perhaps behind a later write
// of the same client. It is cancelled instead. A grant that A already issued is
// then declined, as for any cancelled operation.
func (o *Origin) resend(ctx context.Context, op *operation) error {
	switch op.state {
	case Submitted, Cancelled:
		op.cancelled, op.state = true, Cancelled
		return o.sendCancel(ctx, op.id)
	case Resulted:
		return o.sendOwn(ctx, op.own[len(op.own)-1:]) // A certified the rest, so it holds it
	case Staged:
		if err := o.sendOwn(ctx, op.own); err != nil || !op.cancelled {
			return err
		}
		return o.choose(ctx, op, choiceDecline, nil) // the first try had no room
	case Committed, Declined:
		if o.uncovered(op) {
			last := len(op.own) - 1
			o.waits(op, op.own[last])
			return o.sendOwn(ctx, op.own[:last])
		}
		return o.sendOwn(ctx, op.own)
	}
	return nil
}

// sendOwn sends durable frames of this origin and DURABLE for the last one.
func (o *Origin) sendOwn(ctx context.Context, frames [][]byte) error {
	for _, frame := range frames {
		if err := o.cfg.Peer.Data(ctx, o.m, frame); err != nil {
			return err
		}
	}
	last, err := record.NormalReference(frames[len(frames)-1])
	if err != nil {
		return err
	}
	return o.durable(ctx, last)
}

func (o *Origin) sendCancel(ctx context.Context, id record.UUID) error {
	a := o.cfg.Authority.Sequencer
	return o.cfg.Peer.Control(ctx, a, o.control(a, record.Cancel{Operation: id}))
}

// HandleCancelReply takes A's answer to CANCEL. WITHDRAWN and UNKNOWN both say
// that A holds no grant for the operation. The ID stays: should a grant come all
// the same, it is staged and declined. For GRANTED the grant itself decides.
// Of a barrier the answer says that A holds no cut for it and will take none; it
// goes. A frame of it that this origin synced stays in the stream and proves nothing.
func (o *Origin) HandleCancelReply(c record.NormalControl) error {
	r, ok := c.Payload.(record.CancelReply)
	if !ok {
		return refused("unexpected control %T", c.Payload)
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if err := o.barsDecline(); err != nil {
		return err
	}
	if c.Header != o.peerHeader() {
		return refused("CANCEL_REPLY header is not the installed sequencer session")
	}
	if b := o.barriers[r.Operation]; b != nil && b.state == BarrierBlocked && (r.State == cancelWithdrawn || r.State == cancelUnknown) {
		delete(o.barriers, r.Operation)
		return nil
	}
	op := o.ops[r.Operation]
	if op == nil || op.refused || op.state != Cancelled || op.grantFrame != nil || r.State != cancelWithdrawn && r.State != cancelUnknown {
		return nil
	}
	op.withdrawn = true
	o.giveRoom(op)
	op.finish()
	return nil
}

// Drain ends what this origin can still end before it stops: it cancels every
// operation without a durable COMMIT. It returns how many are not closed yet; the
// caller asks again until there is none. A gated origin can send nothing and
// returns its gate.
//
// ctx must not end: a DECLINE whose sync is cut short is uncertain.
func (o *Origin) Drain(ctx context.Context) (int, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if err := o.barsDecline(); err != nil {
		return o.open(), err
	}
	errs := []error{o.blocked} // a stopped origin declines, and can finish nothing else
	for _, op := range o.ops {
		if op.state == Submitted && !op.refused || op.state == Staged {
			_, err := o.cancel(ctx, op)
			errs = append(errs, err)
		}
	}
	return o.open(), errors.Join(errs...)
}
