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
	if o.cfg.Session == session && o.blocked == nil {
		o.gate(fmt.Errorf("%w: %w", ErrBlocked, ErrAway))
	}
}

// Return binds an origin that is Away to session, the next READY session with
// the same M launch under the same authority; the caller vouches for both. cut
// is the newest selected cut in M's manifest on that session, nil if it names
// none. The origin goes on only if
//
//   - the end of the session is all that gates it;
//   - nothing is in doubt: A denied each operation, or it is Replied, and each
//     barrier is attested or refused. Frames and messages of any other one may
//     be lost, and nothing sends them again yet;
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
	if n := o.inDoubt(); n > 0 {
		o.blocked = fmt.Errorf("%w: %w with %d operations in doubt", ErrBlocked, ErrAway, n)
		return o.blocked
	}
	if newest := o.newest(); newest != nil && !covers(cut, *newest) {
		o.blocked = fmt.Errorf("%w: the memory recipient returned without slot %d, which was published", ErrBlocked, newest.Slot.Serial)
		return o.blocked
	}
	o.cfg.Session, o.blocked = session, nil
	return nil
}

// Refused notes A's final denial of a request it never granted. The operation
// keeps its state, but is not in doubt when the session ends.
func (o *Origin) Refused(c record.NormalControl) {
	r, ok := c.Payload.(record.RequestReply)
	if !ok || r.State != replyDenied && r.State != replyBusy && r.State != replyUnsupported {
		return
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if op := o.ops[r.Operation]; op != nil && c.Header == o.peerHeader() && op.grantFrame == nil {
		op.refused, op.sent = true, true // never sent again, also if its send failed late
	}
}

// Blocked returns what gates the origin, or nil.
func (o *Origin) Blocked() error {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.blocked
}

func (o *Origin) inDoubt() (n int) {
	for _, op := range o.ops {
		if op.state != Replied && !op.refused {
			n++
		}
	}
	for _, b := range o.barriers {
		if b.state != BarrierDone && b.state != BarrierRefused {
			n++
		}
	}
	return n
}

// newest is the highest slot this origin replied for, or nil.
func (o *Origin) newest() (newest *record.SelectedRef) {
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
