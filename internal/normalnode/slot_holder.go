package normalnode

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/memory"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
)

// The holder of A's one slot stops, goes away or is slow (task 9d5, slice 2a;
// docs/design/Core-client-io.md, "A holder that stops, goes away or is slow").
// The client path and the snapshot planner have this (RoleConfig.resumes). The holder alone ends its grant; here A
// answers what it sends again, and does not let the others wait for it without a
// bound.

// slotHolderWait is how long the requests of others wait behind one open slot.
// A looks ten times in that time, so one waits up to a tenth longer.
const slotHolderWait = 5 * time.Second

// holderWait is that time on this node: ClientOptions.HolderWait, where it is set.
func (s *roleState) holderWait() time.Duration { return cmp.Or(s.cfg.holderWait, slotHolderWait) }

// slotHold is what A knows about the age of the open slot. serial and since
// belong to the stream lock, and since is a time that was read under it.
type slotHold struct {
	boundRoomWait bool   // use the same limit before a grant when A lacks room
	serial        uint64 // of the slot seen last, 0: none was open
	since         time.Time
	late          atomic.Pointer[sequencer.Holder] // set once it was open for too long
	sync          atomic.Pointer[record.Launch]    // whose sync has its cut and was open for too long: it holds the order like a slot
	open          atomic.Pointer[sequencer.Holder] // the slot of a write that was open at the last look, for ownWait
	seen          atomic.Pointer[slotSeen]         // since when the looks see that slot open, for PartnerWait
}

// slotSeen is when a look at the holder first saw the slot open, and when the
// last one did.
type slotSeen struct {
	slot        uint64 // its serial number
	since, last time.Time
}

// noteSeen keeps for the status since when the open slot h is seen; none is open: nothing.
// Every look calls it, with runs or without: it is one value in RAM, and only PartnerWait
// reads it, which answers only with runs.
func (s *slotHold) noteSeen(h sequencer.Holder, open bool, now time.Time) {
	switch at := s.seen.Load(); {
	case !open:
		s.seen.Store(nil)
	case at == nil || at.slot != h.Slot.Serial:
		s.seen.Store(&slotSeen{slot: h.Slot.Serial, since: now, last: now})
	default:
		s.seen.Store(&slotSeen{slot: at.slot, since: at.since, last: now})
	}
}

// checkHolder denies what waits behind a slot that has been open for limit. The
// slot stays: no clock is a proof that its write did not happen. Without an open
// slot it answers overdue requests under the rules of runs or BoundRoomWait,
// then dispatches what a withdrawn or failed request has left waiting.
//
// It reads clock only once it has the stream lock. A step of A may hold that lock for
// as long as limit, and a slot may open meanwhile: with a time from before the wait
// the slot would count as that much older, and what is behind it would be denied early.
//
// On an A whose right is stopped it denies all that waits without a grant.
func (c *closure) checkHolder(clock func() time.Time, limit time.Duration) error {
	err := c.sequence(context.Background(), func(ctx context.Context) error {
		now := clock()
		if err := c.checkSyncHolder(ctx, now, limit); err != nil {
			return err
		}
		h, open := c.noteHolder()
		c.hold.noteSeen(h, open, now)
		switch {
		case !open:
			c.hold.serial = 0
			c.hold.late.Store(nil)
			if c.hold.boundRoomWait && c.runs == nil {
				if err := c.machine.AnswerRoomWait(ctx, now, limit); err != nil {
					return err
				}
			}
			c.machine.NoHurry()                     // the first run of a successor waits for B's word
			_, late := c.machine.AnswerOverdue(ctx) // nothing without runs
			c.runs.notesOff(c.machine.RunsOff())
			_, err := c.pump(ctx, record.UUID{})
			return errors.Join(late, err)
		case h.Slot.Serial != c.hold.serial:
			c.hold.serial, c.hold.since = h.Slot.Serial, now
			c.hold.late.Store(nil)
		case now.Sub(c.hold.since) >= limit:
			c.hold.late.Store(&h)
			return c.machine.DenyQueued(ctx, fsapi.Unavailable)
		}
		return nil
	})
	if !errors.Is(err, ErrGateStopped) {
		return err
	}
	err = c.denyLeft()
	if c.runs != nil {
		c.runs.stopOwn() // K1; outside the stream lock, which the origin's steps take inside their own
	}
	return err
}

// noteHolder reads who holds the Machine's slot and notes it for ownWait, which must not
// wait for a step of A. The caller has the stream lock, or A is stopped and quiet.
func (c *closure) noteHolder() (sequencer.Holder, bool) {
	h, open := c.machine.Holder()
	c.hold.open.Store(nil)
	if open && !c.machine.RunSlot() { // a run's slot is its service's, and no origin's (restartWait)
		c.hold.open.Store(&h)
	}
	return h, open
}

// refuseBehind denies a request that comes while the slot open now is one that
// was open for too long, and reports whether it did. It runs inside
// serial.Sequence. Never granted, the request has no effect; Unavailable tells
// its client to try again later.
//
// An operation that A's permanent ledger knows gets Stale instead, whether a slot is open
// or not. It would hear that from the plan too (AskLedger), but only once it is its turn,
// and "later" for what was done could make a client do it twice.
func (c *closure) refuseBehind(ctx context.Context, q sequencer.Request) (sequencer.Event, bool, error) {
	if c.machine.InUse(q.Wire.Operation) {
		return sequencer.Event{}, false, nil
	}
	if errors.Is(c.view.AskLedger(q.Wire.Operation), fsapi.Stale) {
		return c.deny(ctx, q, fsapi.Stale)
	}
	if c.syncRoute != nil && c.syncRoute.late {
		return c.unavailable(ctx, q)
	}
	late := c.hold.late.Load()
	if h, open := c.machine.Holder(); late == nil || !open || h != *late {
		return sequencer.Event{}, false, nil
	}
	return c.unavailable(ctx, q)
}

// unavailable denies a request that was never granted, inside serial.Sequence.
func (c *closure) unavailable(ctx context.Context, q sequencer.Request) (sequencer.Event, bool, error) {
	return c.deny(ctx, q, fsapi.Unavailable)
}

func (c *closure) deny(ctx context.Context, q sequencer.Request, code fsapi.Errno) (sequencer.Event, bool, error) {
	e := sequencer.Event{Kind: sequencer.Denied, Operation: q.Wire.Operation, Code: code}
	return e, true, c.published.Reply(ctx, q.Launch, record.RequestReply{Operation: e.Operation, State: replyDenied, Code: uint16(e.Code)})
}

// repeat answers a choice or a result that A accepted before, whose answers the
// origin may have missed: PUBLISHED if the slot is done, else the Machine's step
// for it (which does nothing a second time) and its last message. A repeated
// fragment needs the acceptance alone, which accept sends. It runs inside
// serial.Sequence.
func (c *closure) repeat(ctx context.Context, to record.Launch, a memory.Acceptance, next func(context.Context, record.NormalRef) error) error {
	if next == nil {
		return nil
	}
	r, err := record.DecodeNormal(a.Frame)
	if err != nil {
		return err
	}
	accepted := r.Payload.(record.MemoryAcceptance)
	h, open := c.machine.Holder()
	if done, err := c.published.again(ctx, to, accepted, open && h.Slot == accepted.Slot); done || err != nil {
		return err
	}
	if err := next(ctx, a.Ref); err != nil {
		return err
	}
	if err := c.machine.Resend(ctx); err != nil {
		return err
	}
	_, err = c.pump(ctx, record.UUID{})
	return err
}

// cancel answers CANCEL. An origin that cancels after a lost session may never
// have got its grant, so A sends the same one again; O declines it.
func (c *closure) cancel(ctx context.Context, header record.ControlHeader, q record.Cancel) error {
	err := c.sequence(ctx, func(ctx context.Context) error {
		c.endSync(header.Sender, q.Operation)
		reply := c.machine.CancelFrom(header.Sender, q.Operation)
		if err := c.carrier.Control(ctx, header.Sender, record.NormalControl{Header: reversed(header), Payload: reply}); err != nil {
			return err
		}
		if reply.Grant != nil {
			return c.machine.Resend(ctx)
		}
		_, err := c.pump(ctx, record.UUID{})
		return err
	})
	if errors.Is(err, ErrGateStopped) {
		return c.cancelStopped(ctx, header, q, err)
	}
	return err
}

// checkSlotHolder runs checkHolder on A, and nothing on any other node.
func (r *Replication) checkSlotHolder(clock func() time.Time, limit time.Duration) error {
	if cl := r.clientClosure(); cl != nil {
		return cl.checkHolder(clock, limit)
	}
	return nil
}

// watchHolder calls checkSlotHolder ten times in limit until ctx ends. An error is that of
// one message or one plan, which the next look or A's next step repeats; the carrier has
// ended the session that lost a message. The time of a tick is not used: it can be old by
// the time the look starts (checkHolder). Whoever asked for a transaction does not wait for a tick.
func (r *Replication) watchHolder(ctx context.Context, clock func() time.Time, limit time.Duration) {
	t := time.NewTicker(max(limit/10, time.Millisecond))
	defer t.Stop()
	for {
		select {
		case <-t.C:
			_ = r.checkSlotHolder(clock, limit)
		case <-r.asked:
			if cl := r.clientClosure(); cl != nil {
				cl.drive(ctx)
			}
		case <-ctx.Done():
			return
		}
	}
}

// holderWatch is watchHolder as a service of the node, for the snapshot planner: there is
// no Client that would run it.
type holderWatch struct {
	stop context.CancelFunc
	done sync.WaitGroup
}

func startHolderWatch(r *Replication) *holderWatch {
	ctx, stop := context.WithCancel(context.Background())
	w := &holderWatch{stop: stop}
	w.done.Go(func() { r.watchHolder(ctx, time.Now, slotHolderWait) })
	return w
}

// startOwnSlotWatch looks at A's own slot for the status, and sweeps an A whose right is gone, on a node with runs that has
// neither the client path nor the snapshot planner: nobody else looks there by the clock, and
// PartnerWait would stay silent however long a writer waits.
func startOwnSlotWatch(r *Replication, clock func() time.Time, every time.Duration) *holderWatch {
	ctx, stop := context.WithCancel(context.Background())
	w := &holderWatch{stop: stop}
	w.done.Go(func() {
		t := time.NewTicker(every)
		defer t.Stop()
		for {
			select {
			case <-t.C:
				r.lookAtOwnSlot(clock)
			case <-ctx.Done():
				return
			}
		}
	})
	return w
}

// ownSlotUnwatched: nobody but startOwnSlotWatch looks at the slot of an A with runs.
func (c *ReplicationConfig) ownSlotUnwatched() bool {
	return c.Roles != nil && c.Roles.runs != nil && c.Client == nil && !c.PlanSnapshotRequests
}

// lookAtOwnSlot notes on A who holds the slot and since when. It answers and sends nothing, and
// denies nobody: without the client path nothing is bounded, as before. An A whose right is gone
// is swept instead, as at its stop: a floor that closes the authority stops nobody by itself, and
// without a sweep neither PartnerWait nor RestartWait would speak.
func (r *Replication) lookAtOwnSlot(clock func() time.Time) {
	r.mu.Lock()
	s, hash := r.roles, r.hash
	r.mu.Unlock()
	if s == nil || s.cfg.runs == nil {
		return
	}
	c, err := s.closureFor(hash)
	if err != nil {
		return // not A
	}
	if c.serial.stopped() != nil {
		c.runs.sweep()
		return
	}
	_ = c.serial.quiet(func() error { // never fails; the clock is read under the lock (checkHolder)
		now := clock()
		h, open := c.noteHolder()
		c.hold.noteSeen(h, open, now)
		return nil
	})
}

func (w *holderWatch) Close() error {
	w.stop()
	w.done.Wait()
	return nil
}

// SlotWait reports on A that a takeover stopped it, or that a move stopped its new grants, or
// that one node has held the closure's slot for longer than slotHolderWait, so that writes are
// refused, or that its sync is, or that a decided transaction of an earlier authority is not finished yet, or nil.
// It takes no lock that a step of A holds for longer than a moment.
func (r *Replication) SlotWait() error {
	cl := r.clientClosure()
	if cl == nil {
		return nil
	}
	if err := cl.serial.stopped(); err != nil {
		return fmt.Errorf("WAITING(sequencer-gate): every write and read is refused until a new authority: %w", err)
	}
	h := cl.hold.late.Load()
	if cl.issued != nil && cl.issued.Stopped() {
		open := ""
		if h != nil {
			open = fmt.Sprintf(", and node %v has not ended slot %d", h.Launch.Node, h.Slot.Serial)
		}
		return fmt.Errorf("WAITING(quiesce): a move of a replica stopped new writes here%s; every other write is refused until the authority of that move serves", open)
	}
	if err := cl.machine.Unfinished(); err != nil {
		return err
	}
	if h == nil {
		if of := cl.hold.sync.Load(); of != nil {
			return fmt.Errorf("WAITING(slot-holder): node %v has not ended a sync; every other write is refused until it does, or until a new authority", of.Node)
		}
		return nil
	}
	return fmt.Errorf("WAITING(slot-holder): node %v has not ended slot %d; every other write is refused until it does, or until a new authority", h.Launch.Node, h.Slot.Serial)
}

// AnswersFault reports on A the first published slot whose answer could not be put into
// the answers table, or nil. Its origin still gets the answer, from the memory role.
func (r *Replication) AnswersFault() error {
	cl := r.clientClosure()
	if cl == nil {
		return nil
	}
	if err := cl.published.unfinished.Load(); err != nil {
		return *err
	}
	return nil
}

// clientClosure is A's closure for the installed authority, or nil on another
// node or where nothing resumes.
func (r *Replication) clientClosure() *closure {
	_, hash, _, ok := r.installedAt()
	if !ok || !r.resumes() {
		return nil
	}
	cl, err := r.roles.closureFor(hash)
	if err != nil {
		return nil
	}
	return cl
}

// resumes reports whether this node's origins resume after a lost session: with the client
// path, and with the snapshot planner. Every node of a cluster has the same one, or none.
func (r *Replication) resumes() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.roles != nil && r.roles.cfg.resumes()
}

// resumeOrigin sends again what this node's origin has in doubt, once session,
// which the origin returned to, is READY (origin.Resume). For any other session
// there is nothing to send.
func (r *Replication) resumeOrigin(ctx context.Context, session fsapi.UUID) error {
	if !r.resumes() || !r.SessionReady(session) {
		return nil
	}
	o, err := r.Origin()
	if err != nil {
		return nil // this node has none, or not yet
	}
	if err := r.endsOwn(ctx, session, o); err != nil {
		return err
	}
	return o.Resume(ctx)
}
