package normalnode

import (
	"context"
	"fmt"
	"slices"
	"sync/atomic"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/memory"
	"git.buetow.org/homelabfs/internal/replication/origin"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
	"git.buetow.org/homelabfs/internal/transport"
)

type syncPeer struct{ *SessionCarrier }

func (s syncPeer) Barrier(ctx context.Context, to record.Launch, q origin.BarrierRequest) error {
	return s.controlTo(ctx, to, record.BarrierRequest{Operation: q.Operation, Origin: q.Origin, Scope: uint8(q.Scope)})
}

// A accepts one remote barrier at a time. The machine orders it with grants.
// The frame and DURABLE may arrive in either order. Both must be from the
// session that submitted the barrier. A failed send never releases its cut.
type syncRoute struct {
	sequencer.Network
	link    *SessionCarrier
	count   int
	header  record.ControlHeader
	request record.BarrierRequest
	issued  bool
	since   time.Time
	late    bool
	holds   *atomic.Pointer[record.Launch] // slotHold.sync
	frame   []byte
	durable *record.Durable
}

func (s *syncRoute) send(ctx context.Context, to record.Launch, p any) error {
	l, err := s.link.link(to)
	if err != nil || l.header != reversed(s.header) {
		return ErrNotReady
	}
	raw, err := record.EncodeControl(record.NormalControl{Header: l.header, Payload: p})
	if err != nil {
		return err
	}
	return s.link.sendOrEnd(ctx, l, transport.NormalControl, transport.Live, raw)
}

func (s *syncRoute) Barrier(ctx context.Context, to record.Launch, id record.UUID, body record.NormalBarrier) error {
	if id != s.request.Operation || body.Origin != s.request.Origin {
		return fsapi.Stale
	}
	s.issued = true
	return s.send(ctx, to, record.BarrierCut{Operation: id, Body: body})
}

func (s *syncRoute) BarrierDone(ctx context.Context, to record.Launch, d sequencer.BarrierDone) error {
	if d.Operation != s.request.Operation {
		return fsapi.Stale
	}
	reply := record.BarrierDone{Operation: d.Operation, Code: uint16(d.Code)}
	if !d.Empty && d.Code == fsapi.OK {
		reply.Barrier = &d.Barrier
	}
	if err := s.send(ctx, to, reply); err != nil {
		return err
	}
	s.clear()
	return nil
}

func (s *syncRoute) clear() {
	s.holds.Store(nil)
	*s = syncRoute{Network: s.Network, link: s.link, count: s.count, holds: s.holds}
}

// endSync ends the barrier that its origin cancels on the session after the one it was
// lost on. The caller holds the stream lock.
func (c *closure) endSync(from record.Launch, operation record.UUID) {
	if s := c.syncRoute; s != nil && s.request.Operation == operation && c.machine.EndBarrier(from, operation) {
		s.clear()
	}
}

// A queued sync may be cancelled when its origin leaves. Once dispatched, only its
// origin takes back its cut (endSync): neither time nor a lost session does. Bound how
// long other callers have to wait behind it, as for a granted write.
func (c *closure) checkSyncHolder(ctx context.Context, now time.Time, limit time.Duration) error {
	s := c.syncRoute
	if s == nil || !s.request.Operation.Valid() {
		return nil
	}
	if s.since.IsZero() {
		s.since = now
	}
	if now.Sub(s.since) >= limit {
		s.late = true
		if s.issued { // else it waits itself, and the status names what it waits for
			of := s.header.Sender // clear writes the route while SlotWait reads this
			s.holds.Store(&of)
		}
		return c.machine.DenyQueued(ctx, fsapi.Unavailable)
	}
	return nil
}

// keptSyncs is what counts against barrierLimit: every sync that A took, or, where the
// memory role releases, those that it still holds. The caller holds the stream lock.
//
// A mount sends a sync only behind a change that no earlier one covers. A held sync is not
// in A's copy, so neither is a change behind it, and the view keeps the claim of that one.
// Only the oldest held sync may have changes before it that are retired and that it does not
// count as covered: those that were in C's queue before it (syncsBehind). So there are no more
// held syncs than claims and those, and a full view refuses the change first. With two origins that mount
// (ClientOptions.LabPartner) this holds for each, and the claims are those of both together, so A has room for syncsBehind twice,
// and once more for a fourth node, whose clients mount there.
func (c *closure) keptSyncs() int {
	if c.copies != nil {
		return len(c.recipient.HeldBarriers())
	}
	return c.syncRoute.count
}

func (r *Replication) submitBarrier(ctx context.Context, h record.ControlHeader, q record.BarrierRequest) error {
	c, err := r.admitClosure(h)
	if err != nil {
		return err
	}
	if c.syncRoute == nil || h.Sender.Node != q.Origin.Origin {
		return fsapi.Unsupported
	}
	if r.gaveUp(h.Sender.Node) && !r.claimed(h.Sender) { // as a REQUEST (SessionCarrier.request)
		return fmt.Errorf("normalnode: a sync of node %v, which a takeover gave up: %w", h.Sender.Node, ErrKeepsCopies)
	}
	wait := r.FirstWriteWait() != nil
	err = c.sequence(ctx, func(ctx context.Context) error {
		s := c.syncRoute
		refuse := func(code fsapi.Errno) error {
			return s.link.Control(ctx, h.Sender, record.NormalControl{Header: reversed(h), Payload: record.BarrierDone{Operation: q.Operation, Code: uint16(code)}})
		}
		if !r.etcdGate.opened(c.hash) { // as refuseGated
			return refuse(fsapi.Unavailable)
		}
		if wait || s.request.Operation.Valid() || c.keptSyncs() >= r.roles.cfg.barrierLimit {
			return refuse(fsapi.Busy)
		}
		// The snapshot gate lets a barrier through (9b5): it changes nothing that a cut
		// takes, and the change it confirms is done already, so its caller could not
		// begin again. A cut waits for it (SnapshotGate.cut).
		req := sequencer.BarrierRequest{Operation: q.Operation, Origin: q.Origin, Launch: h.Sender, Scope: sequencer.BarrierScope(q.Scope)}
		if err := c.machine.SubmitBarrier(req); err != nil {
			return err
		}
		s.count++
		s.header, s.request = h, q
		_, err := c.pump(ctx, q.Operation)
		return err
	})
	if _, gone := r.sessionHeader(h.Session); gone != nil {
		c.withdraw(h.Session)
	}
	return err
}

func (r *Replication) answerBarrier(ctx context.Context, msg record.NormalControl) error {
	o, err := r.admitOrigin(msg.Header)
	if err != nil {
		return err
	}
	a, hash, err := r.clientAuthority()
	if err != nil || !r.roles.cfg.barriers || a.Sequencer != msg.Header.Sender || hash != msg.Header.Authority {
		return fsapi.Unsupported
	}
	switch b := msg.Payload.(type) {
	case record.BarrierCut:
		return o.HandleBarrier(ctx, b.Operation, b.Body)
	case record.BarrierDone:
		return o.HandleBarrierDone(ctx, b.Operation, b.Barrier, fsapi.Errno(b.Code))
	}
	return fsapi.Invalid
}

func (c *closure) barrierData(ctx context.Context, h record.ControlHeader, ref record.NormalRef, raw []byte) error {
	return c.sequence(ctx, func(ctx context.Context) error {
		s := c.syncRoute
		if s != nil && s.header != h {
			return c.lostBarrier(h, ref, raw)
		}
		if s == nil || !s.issued || s.header != h || ref.Creator != h.Sender || ref.Stream != s.request.Origin || s.frame != nil {
			return fsapi.Stale
		}
		if err := c.machine.CheckBarrierFrame(s.request.Operation, raw); err != nil {
			return err
		}
		s.frame = slices.Clone(raw)
		return c.finishBarrier(ctx)
	})
}

// lostBarrier takes the frame of a Sync whose session ended, on a later one. The Sync has
// failed, and its CANCEL follows, which ends the cut as ever. But the frame stays in its
// origin's journal, so the memory role keeps it until A's copy has it, as that of any Sync.
// Without it that copy could not be filled (copy_fill.go). An origin sends a barrier's frame
// only once it is synced, so the frame is its own DURABLE.
//
// If the cut has ended already, or the role takes nothing now, the frame goes: it is late, and
// no fault of the session. The caller holds the stream lock.
func (c *closure) lostBarrier(h record.ControlHeader, ref record.NormalRef, raw []byte) error {
	s := c.syncRoute
	if ref.Creator != h.Sender || ref.Stream.Origin != h.Sender.Node {
		return fsapi.Stale
	}
	if !s.issued || s.header.Sender != h.Sender || ref.Stream != s.request.Origin || c.machine.CheckBarrierFrame(s.request.Operation, raw) != nil {
		return nil
	}
	_, _ = c.recipient.RetainBarrier(memory.BarrierRetain{Barrier: raw, Durable: record.Durable{Stream: ref.Stream, Through: ref.Sequence, Last: ref}})
	return nil
}

func (c *closure) barrierDurable(ctx context.Context, h record.ControlHeader, d record.Durable) error {
	return c.sequence(ctx, func(ctx context.Context) error {
		s := c.syncRoute
		if s == nil || !s.issued || s.header != h || d.Stream != s.request.Origin || s.durable != nil {
			return fsapi.Stale
		}
		s.durable = &d
		return c.finishBarrier(ctx)
	})
}

func (c *closure) finishBarrier(ctx context.Context) error {
	s := c.syncRoute
	if s.frame == nil || s.durable == nil {
		return nil
	}
	ref, err := record.NormalReference(s.frame)
	if err != nil || ref != s.durable.Last || s.durable.Through != ref.Sequence {
		return fsapi.Stale
	}
	receipt, err := c.recipient.RetainBarrier(memory.BarrierRetain{Barrier: s.frame, Durable: *s.durable})
	if err != nil {
		return err
	}
	proof := sequencer.BarrierProof{Operation: s.request.Operation, Frame: s.frame, Durable: *s.durable,
		Retained: sequencer.Retained{Barrier: receipt.Barrier, Recipient: receipt.Recipient, DurableThrough: receipt.DurableThrough}}
	if err := c.machine.CompleteBarrier(ctx, proof); err != nil {
		return err
	}
	_, err = c.pump(ctx, record.UUID{})
	return err
}
