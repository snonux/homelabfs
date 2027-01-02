package normalnode

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/admission"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/memory"
	"git.buetow.org/homelabfs/internal/replication/origin"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
)

// Inbound replication messages (task x25). The carrier delivers each one
// with the header of the authenticated session it arrived on; nothing is
// handled before the node is READY and that session is READY from its bound
// sender (Admit), so nothing reaches the Machine or the origin before
// authority and READY.

// Planning is the decoded planning input of one REQUEST. The caller supplies
// it. InternalPlanner decodes class 2 documents for a single volume (G-09).
type Planning struct {
	Command    fsapi.Command
	Cred       fsapi.Cred
	Allocation fsapi.ObjectID
}

// InternalPlanner decodes the complete internal request for a fixed authority
// volume and permission view. Use it with RoleConfig.ExactRequests. The
// carrier still checks the session and authority. No daemon selects it.
func InternalPlanner(volume, permissionView fsapi.UUID) Planner {
	return func(_ context.Context, c record.NormalControl) (Planning, error) {
		q, ok := c.Payload.(record.Request)
		if !ok || !volume.Valid() || !permissionView.Valid() || q.Origin.Volume != volume {
			return Planning{}, fmt.Errorf("normalnode: expected a REQUEST for the authority volume: %w", fsapi.Invalid)
		}
		return planningOf(q, volume, permissionView)
	}
}

// Request is REQUEST O -> A: A's Machine queues it and dispatches under the
// stream lock. It returns the Machine's last event.
func (r *Replication) Request(ctx context.Context, c record.NormalControl, p Planning) (sequencer.Event, error) {
	q, ok := c.Payload.(record.Request)
	if !ok {
		return sequencer.Event{}, fmt.Errorf("normalnode: not a REQUEST: %w", fsapi.Invalid)
	}
	cl, err := r.admitClosure(c.Header)
	if err != nil {
		return sequencer.Event{}, err
	}
	return r.enqueue(ctx, cl, sequencer.Request{Wire: q, Launch: c.Header.Sender, Session: c.Header.Session, Command: p.Command, Cred: p.Cred, Allocation: p.Allocation})
}

// enqueue submits an admitted request and dispatches. The session may have
// closed since the admission, and its withdrawal may have found nothing yet, so
// the request is taken back afterwards in that case. That question takes r.mu,
// which is never taken inside the stream lock (release waits the other way).
func (r *Replication) enqueue(ctx context.Context, cl *closure, q sequencer.Request) (e sequencer.Event, err error) {
	unconfirmed := r.FirstWriteWait() != nil // it takes r.mu too
	err = cl.sequence(ctx, func(ctx context.Context) error {
		if denied, refused, err := cl.refuseFirst(ctx, q, unconfirmed); refused {
			e = denied
			return err
		}
		if busy, refused, err := r.snapshot.refuse(ctx, cl, q.Launch, q.Wire.Operation); refused {
			e = busy
			return err
		}
		if denied, refused, err := cl.refuseBehind(ctx, q); refused {
			e = denied
			return err
		}
		if denied, refused, err := r.refuseGated(ctx, cl, q); refused {
			e = denied
			return err
		}
		if full, refused, err := cl.submit(ctx, q); refused || err != nil {
			e = full
			return err
		}
		var err error
		e, err = cl.pump(ctx, q.Wire.Operation)
		return err
	})
	if errors.Is(err, ErrGateStopped) {
		e, err = cl.denyStopped(ctx, q, err)
	}
	if _, gone := r.sessionHeader(q.Session); gone != nil {
		cl.withdraw(q.Session)
	}
	return e, err
}

// submit queues q at A. On the client path a request for which A's admission budget has no
// room is answered BUSY, and refused is true: it was never queued, so it gets no grant. The
// other errors end the session. They are requests that no node sends which keeps the protocol,
// and an operation that A has already, which nobody may deny.
func (c *closure) submit(ctx context.Context, q sequencer.Request) (e sequencer.Event, refused bool, err error) {
	err = c.machine.Submit(q)
	if err == nil {
		c.full.now.Store(false)
	}
	if !c.clients || !errors.Is(err, admission.ErrCapacity) {
		return sequencer.Event{}, false, err
	}
	c.full.denied.Add(1)
	c.full.now.Store(true)
	err = c.published.Reply(ctx, q.Launch, record.RequestReply{Operation: q.Wire.Operation, State: replyBusy})
	return sequencer.Event{Kind: sequencer.Denied, Operation: q.Wire.Operation, Code: fsapi.Busy}, true, err
}

// Data is one creator frame on a READY session: A's grant, selection
// certificate or M's acceptance go to this node's origin; an origin's
// fragment, choice or result go to A's closure. With runs, what A sends B of a write of its
// own goes to B's ordinary memory role first. Anything else is refused.
func (r *Replication) Data(ctx context.Context, header record.ControlHeader, frame []byte) error {
	ref, err := record.NormalReference(frame)
	if err != nil {
		return err
	}
	if mine, err := r.partnerData(ctx, header, ref, frame); mine {
		return err // of A's own write, for B's ordinary memory role (run_partner_writes.go)
	}
	switch ref.Kind {
	case record.NormalBarrierKind:
		cl, err := r.admitClosure(header)
		if err != nil {
			return err
		}
		return cl.barrierData(ctx, header, ref, frame)
	case record.NormalGrantKind, record.NormalAcceptanceKind, record.NormalSelectionKind:
		o, err := r.admitOrigin(header)
		if err != nil {
			return err
		}
		if ref.Kind == record.NormalAcceptanceKind {
			if cl := r.ownClosure(header); cl != nil { // B's acceptance of A's own write feeds the Machine
				return cl.acceptedOwn(ctx, o, ref, frame)
			}
		}
		return toOrigin(ctx, o, ref.Kind, frame)
	case record.NormalFragmentKind, record.NormalChoiceKind, record.NormalResultKind:
		cl, err := r.admitClosure(header)
		if err != nil {
			return err
		}
		return cl.data(ctx, header, ref, frame)
	}
	return fmt.Errorf("normalnode: DATA kind %d is not routed: %w", ref.Kind, fsapi.Unsupported)
}

func toOrigin(ctx context.Context, o *origin.Origin, kind uint16, frame []byte) error {
	switch kind {
	case record.NormalGrantKind:
		return o.HandleGrant(ctx, frame)
	case record.NormalAcceptanceKind:
		return o.HandleAcceptance(ctx, frame)
	}
	return o.HandleSelection(ctx, frame)
}

// Control is one control body on a READY session: DURABLE goes to A's
// closure, PUBLISHED to this node's origin, and with the client path CANCEL and
// its reply go the same two ways. REQUEST takes Request. Remote barriers
// require ClientOptions.Barriers on both sides.
func (r *Replication) Control(ctx context.Context, c record.NormalControl) error {
	switch body := c.Payload.(type) {
	case record.BarrierRequest:
		return r.submitBarrier(ctx, c.Header, body)
	case record.BarrierCut, record.BarrierDone:
		return r.answerBarrier(ctx, c)
	case record.Cancel:
		if cl, err := r.admitClosure(c.Header); err != nil {
			return err
		} else if cl.clients {
			return cl.cancel(ctx, c.Header, body)
		}
	case record.CancelReply:
		if o, err := r.admitOrigin(c.Header); err != nil {
			return err
		} else if r.resumes() {
			return o.HandleCancelReply(c)
		}
	case record.Durable:
		if mine, err := r.partnerDurable(ctx, c.Header, body); mine {
			return err
		}
		cl, err := r.admitClosure(c.Header)
		if err != nil {
			return err
		}
		return cl.durable(ctx, c.Header, body)
	case record.Published:
		o, err := r.admitOrigin(c.Header)
		if err != nil {
			return err
		}
		return o.HandlePublished(ctx, c)
	}
	return fmt.Errorf("normalnode: control %T is not routed: %w", c.Payload, fsapi.Unsupported)
}

// Origin returns this node's origin for the installed authority; it exists
// once the node's first session with its memory recipient is READY.
func (r *Replication) Origin() (*origin.Origin, error) {
	r.mu.Lock()
	hash, s := r.hash, r.roles
	installed := r.authority != nil
	r.mu.Unlock()
	if s == nil || !installed {
		return nil, fmt.Errorf("%w: no origin role", ErrNotReady)
	}
	return s.originFor(hash)
}

// admitClosure admits header and returns A's closure for the installed
// authority; a node other than A has none.
func (r *Replication) admitClosure(header record.ControlHeader) (*closure, error) {
	hash, s, err := r.admitRoles(header)
	if err != nil {
		return nil, err
	}
	return s.closureFor(hash)
}

func (r *Replication) admitOrigin(header record.ControlHeader) (*origin.Origin, error) {
	hash, s, err := r.admitRoles(header)
	if err != nil {
		return nil, err
	}
	return s.originFor(hash)
}

func (r *Replication) admitRoles(header record.ControlHeader) (record.Hash, *roleState, error) {
	r.mu.Lock() // the admitted session and the hash are read together
	defer r.mu.Unlock()
	if err := r.admitLocked(header); err != nil {
		return record.Hash{}, nil, err
	}
	if r.roles == nil {
		return record.Hash{}, nil, fmt.Errorf("%w: no role state attached", ErrNotReady)
	}
	return r.hash, r.roles, nil
}

// data retains an origin frame at A; a fragment is prepared at once and its
// PREPARED_ACCEPT is installed on A's stream and sent back to O. A DURABLE that
// overtook the frame is handled after it. On the client path the result of a
// published slot is compared and not kept (repeated).
func (c *closure) data(ctx context.Context, header record.ControlHeader, ref record.NormalRef, frame []byte) error {
	from := header.Sender
	if ref.Stream.Origin != from.Node || ref.Creator != from {
		return fmt.Errorf("normalnode: origin frame from another sender: %w", fsapi.Permission)
	}
	known, held := false, false
	if c.clients {
		_, held = c.frames.Frame(ref)
		var err error
		if known, err = c.repeated(ref, frame); err != nil {
			return err
		}
	}
	if !known {
		if err := c.frames.Retain(ref, frame); err != nil {
			return err
		}
	}
	if ref.Kind == record.NormalFragmentKind {
		if err := c.accept(ctx, from, func() (memory.Acceptance, error) { return c.recipient.Prepare(memory.Prepare{Fragment: frame}) }, nil); err != nil {
			if !held { // one from before may be a slot's evidence
				err = c.dropRefused(ref, err)
			}
			return err
		}
	}
	if d, waited := c.early.take(header, ref); waited {
		return c.durable(ctx, header, d)
	}
	return nil
}

// refusals are the errors by which the memory role refuses a frame that it does not
// hold. memory.ErrTransferred is not one: another node has the obligation, and the
// frame may be part of it. No other error is, since the step may have taken effect.
var refusals = []error{memory.ErrState, memory.ErrInvalid, memory.ErrConflict, memory.ErrCapacity,
	memory.ErrOrder, memory.ErrRole, memory.ErrAuthority, memory.ErrDependency}

// dropRefused forgets a frame that A's memory role refused, and returns err. The session
// ends with err; an origin that goes on sends the frame again. The role also refuses a
// slot that it released, so its refusal does not say that nobody needs the frame: the
// caller asks that first (held in data, isEvidence in durable).
func (c *closure) dropRefused(ref record.NormalRef, err error) error {
	for _, refusal := range refusals {
		if c.clients && errors.Is(err, refusal) {
			c.frames.Forget(ref)
		}
	}
	return err
}

// isEvidence reports whether the evidence of a slot that has its result names ref, an
// origin's frame that A retains: as the fragment, the choice or the result. If A cannot
// tell, it is evidence. It does not ask the memory role.
func (c *closure) isEvidence(ref record.NormalRef) bool {
	frame, _ := c.frames.Frame(ref)
	slot, err := originSlot(frame)
	if err != nil {
		return true
	}
	for _, claim := range c.view.Claims() {
		if claim.Stage.Slot != slot || claim.Evidence == nil {
			continue
		}
		result, err := record.NormalReference(claim.Evidence.Result)
		if err != nil || result == ref {
			return true
		}
		selection, err := record.DecodeNormal(claim.Evidence.Proof)
		p, ok := selection.Payload.(record.SlotSelection)
		if err != nil || !ok || p.Choice == ref {
			return true
		}
		chosen, _ := c.frames.Frame(p.Choice)
		choice, err := record.DecodeNormal(chosen)
		q, ok := choice.Payload.(record.OriginChoice)
		return err != nil || !ok || slices.Contains(q.Fragment, ref)
	}
	cut, published := c.published.PublishedAt(slot.Serial) // a claim that the view retired
	return published && cut.Slot == slot || c.published.over(slot)
}

// accept runs one memory-recipient step and the Machine step that follows it
// inside one Sequence call: the acceptance is installed on A's stream and
// retained, the Machine is fed and pumped. The acceptance is sent after, under the same right. A frame
// that O sends again gets the acceptance it has (repeat).
func (c *closure) accept(ctx context.Context, to record.Launch, step func() (memory.Acceptance, error), next func(context.Context, record.NormalRef) error) error {
	var a memory.Acceptance
	return c.sequenceThen(ctx, func(ctx context.Context) error {
		var err error
		if a, err = step(); err != nil {
			return err
		}
		if _, held := c.frames.Frame(a.Ref); held && c.clients {
			return c.repeat(ctx, to, a, next)
		}
		if err := c.serial.Ledger().Install(ctx, a.Ref, a.Frame); err != nil {
			return err
		}
		if err := c.frames.Retain(a.Ref, a.Frame); err != nil || next == nil {
			return err
		}
		if err := next(ctx, a.Ref); err != nil {
			return err
		}
		_, err = c.pump(ctx, record.UUID{})
		return err
	}, func(ctx context.Context) error { return c.carrier.Data(ctx, to, slices.Clone(a.Frame)) })
}

// durable is O's DURABLE assertion at A: a choice yields COMMIT_ACCEPT and
// feeds the Machine's Choose, a result RESULT_ACCEPT and Protect, which
// publishes. One whose frame A does not retain yet waits for it (earlyDurable). For
// the result of a published slot the table answers, with or without the frame.
func (c *closure) durable(ctx context.Context, header record.ControlHeader, d record.Durable) error {
	from := header.Sender
	if d.Last.Creator != from || d.Last.Stream.Origin != from.Node {
		return fmt.Errorf("normalnode: DURABLE names a frame that is not from its sender: %w", fsapi.Invalid)
	}
	if d.Stream != d.Last.Stream || d.Through != d.Last.Sequence {
		return fmt.Errorf("normalnode: DURABLE does not end at the frame it names: %w", fsapi.Invalid)
	}
	if err := c.stated.note(d); err != nil {
		return err
	}
	switch d.Last.Kind {
	case record.NormalBarrierKind:
		return c.barrierDurable(ctx, header, d)
	case record.NormalFragmentKind, record.NormalChoiceKind, record.NormalResultKind:
	default:
		return fmt.Errorf("normalnode: DURABLE for kind %d is not routed: %w", d.Last.Kind, fsapi.Unsupported)
	}
	if c.clients {
		if a, err := c.published.resultAt(d.Last); err != nil {
			return err
		} else if a != nil {
			return c.answerAgain(ctx, from, a)
		}
		if c.published.has(d.Last) {
			return nil
		}
	}
	waits, err := c.early.park(header, d, func(ref record.NormalRef) bool { _, ok := c.frames.Frame(ref); return ok })
	if waits || err != nil {
		return err
	}
	if err = c.asserted(ctx, from, d); err != nil && !c.isEvidence(d.Last) {
		err = c.dropRefused(d.Last, err)
	}
	return err
}

// asserted takes O's DURABLE for a frame that A retains.
func (c *closure) asserted(ctx context.Context, from record.Launch, d record.Durable) error {
	raw, _ := c.frames.Frame(d.Last)
	r, err := record.DecodeNormal(raw)
	if err != nil {
		return err
	}
	sources := []record.SourceCoverage{{Stream: d.Stream, Holder: from, Through: d.Through, Last: d.Last}}
	switch p := r.Payload.(type) {
	case record.OriginChoice:
		return c.accept(ctx, from, func() (memory.Acceptance, error) {
			return c.recipient.Choose(memory.Choice{Grant: p.Grant, Choice: raw, Durable: d})
		}, func(ctx context.Context, accepted record.NormalRef) error {
			return c.machine.Choose(ctx, sequencer.Choice{Grant: p.Grant, Choice: d.Last, Acceptance: accepted, Sources: sources})
		})
	case record.NormalResult:
		selection, ok := c.frames.Frame(p.Selected.Certificate)
		if !ok {
			return fmt.Errorf("normalnode: result names a certificate A does not hold: %w", fsapi.Invalid)
		}
		return c.accept(ctx, from, func() (memory.Acceptance, error) {
			return c.recipient.Result(memory.Result{Grant: p.Grant, Result: raw, Selection: selection, Durable: d})
		}, func(ctx context.Context, accepted record.NormalRef) error {
			return c.machine.Protect(ctx, sequencer.Protected{Result: raw, ResultAccept: accepted, Sources: sources})
		})
	case record.OriginFragment:
		return nil // the fragment's coverage arrives with the choice's sources
	}
	return fmt.Errorf("normalnode: DURABLE for %T is not routed: %w", r.Payload, fsapi.Unsupported)
}
