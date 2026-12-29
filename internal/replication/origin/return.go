package origin

import (
	"errors"
	"fmt"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// ErrAway reports, beside ErrBlocked, that the origin is gated only because its
// session with M ended. Return can lift this gate and no other.
var ErrAway = errors.New("origin: session with the memory recipient ended")

// RequestReply states that end a request A never granted (sequencer's deny and
// the snapshot gate).
const (
	replyDenied      uint8 = 2
	replyBusy        uint8 = 6
	replyUnsupported uint8 = 7
)

// Away gates the origin because session ended. It does nothing if the origin
// is bound to another session or gated already.
func (o *Origin) Away(session record.UUID) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.cfg.Session == session && (o.blocked == nil || errors.Is(o.blocked, ErrStopped)) {
		o.gate(fmt.Errorf("%w: %w", ErrBlocked, ErrAway))
	}
}

// Return binds an origin that is Away to session, the next READY session with
// the same M launch under the same authority; the caller vouches for both. cut
// is the newest selected cut in M's manifest on that session, nil if it names
// none. The origin goes on only if
//
//   - the end of the session is all that gates it;
//   - its right is not stopped: under a stop nothing lifts what bars a DECLINE (C74);
//   - nothing is in doubt: A denied each operation, or it is Replied, and each
//     barrier is attested or refused. Frames and messages of any other one may
//     be lost. With Config.Resume an operation in doubt is no hindrance, nor is
//     a barrier: the caller calls Resume once the session is READY, and that
//     sends the operations again and has A end the barriers;
//   - cut covers the newest slot that A published to this origin. An M that
//     names less has lost what it acknowledged: that gates for good.
//
// Otherwise it stays gated and returns why.
func (o *Origin) Return(session record.UUID, cut *record.SelectedRef) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.blocked == nil {
		return refused("the session has not ended")
	}
	if !errors.Is(o.blocked, ErrAway) {
		return o.blocked
	}
	done, err := o.admit()
	if err != nil {
		return err
	}
	defer done()
	if n := o.inDoubt(); n > 0 {
		o.block(fmt.Errorf("%w: %w with %d operations in doubt", ErrBlocked, ErrAway, n))
		return o.blocked
	}
	if newest := o.newest(); newest != nil && !covers(cut, *newest) {
		o.block(fmt.Errorf("%w: the memory recipient returned without slot %d, which was published", ErrBlocked, newest.Slot.Serial))
		return o.blocked
	}
	o.cfg.Session, o.again, o.ends = session, nil, nil
	for _, op := range o.ops {
		if !op.closed() { // never without Config.Resume
			o.again = append(o.again, op)
		}
	}
	for id, b := range o.barriers {
		if b.state == BarrierBlocked { // never without Config.Resume
			o.ends = append(o.ends, id)
		}
	}
	o.block(nil)
	return nil
}

// Newest is the newest slot that A published to this origin, or nil. A sequencer that is its
// own origin returns with it: see Return, whose cut is then A's own word.
func (o *Origin) Newest() *record.SelectedRef {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.newest()
}

// block sets what gates the origin; nil opens it. A stop does not bar a DECLINE by itself, and
// lifts nothing that does.
func (o *Origin) block(err error) {
	o.blocked = err
	if !errors.Is(err, ErrStopped) {
		o.bars = err
	}
	o.reported.Store(&err)
}

// Refused notes A's final denial of a request it never granted. The operation
// keeps its state, but is not in doubt when the session ends, and gives its
// room back. That ends its Wait, and Status has the first denial from then on
// (docs/spec/Checkpoints-W3-daemon-wiring.md, "A denied request"). One that was
// withdrawn before stays withdrawn: both say that it had no grant.
func (o *Origin) Refused(c record.NormalControl) {
	r, ok := c.Payload.(record.RequestReply)
	if !ok || r.State != replyDenied && r.State != replyBusy && r.State != replyUnsupported {
		return
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if op := o.ops[r.Operation]; op != nil && c.Header == o.peerHeader() && op.grantFrame == nil && !op.refused {
		op.refused = true
		if !op.withdrawn {
			op.denial = &r
		}
		o.giveRoom(op)
		op.finish()
	}
}

// Forget drops an operation that A denied, once its caller has the answer. Its
// ID is then as good as new.
func (o *Origin) Forget(id record.UUID) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if op := o.ops[id]; op != nil && op.refused {
		delete(o.ops, id)
	}
}

// ForgetBarrier drops a barrier that A refused before any body, and reports whether it did.
func (o *Origin) ForgetBarrier(id record.UUID) bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	b := o.barriers[id]
	if b == nil || b.state != BarrierRefused {
		return false
	}
	delete(o.barriers, id)
	return true
}

// Blocked returns what gates the origin, or nil. It does not wait for a handler
// whose sync hangs: the caller may be the one that reports it.
func (o *Origin) Blocked() error {
	if err := o.reported.Load(); err != nil && *err != nil {
		return *err
	}
	select {
	case <-o.stopping():
		return fmt.Errorf("%w: %w", ErrBlocked, ErrStopped) // before the first step that hears of it
	default:
		return nil
	}
}

// inDoubt counts what keeps an origin gated that is Away.
func (o *Origin) inDoubt() (n int) {
	if !o.cfg.Resume {
		n = o.open()
	}
	for _, b := range o.barriers {
		if b.state != BarrierDone && b.state != BarrierRefused && (!o.cfg.Resume || b.state != BarrierBlocked) {
			n++
		}
	}
	return n
}

// newest is the highest slot this origin replied for, forgotten or not, or nil.
func (o *Origin) newest() (newest *record.SelectedRef) {
	newest = o.forgotten
	for _, op := range o.ops {
		if op.state == Replied && (newest == nil || op.selected.Slot.Serial > newest.Slot.Serial) {
			newest = op.selected
		}
	}
	return newest
}

func covers(cut *record.SelectedRef, slot record.SelectedRef) bool {
	switch {
	case cut == nil || cut.Slot.Authority != slot.Slot.Authority || cut.Slot.Sequencer != slot.Slot.Sequencer:
		return false
	case cut.Slot.Serial == slot.Slot.Serial:
		return *cut == slot
	}
	return cut.Slot.Serial > slot.Slot.Serial
}
