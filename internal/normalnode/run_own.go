package normalnode

import (
	"context"
	"fmt"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/origin"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
)

// This file is A's end of a write of A's own (r15 slice 4d-4g, part 2;
// docs/spec/Transactions/08-one-order-own-writes.md, item 6). Only RoleConfig.runs reaches
// it. The messages between A's own origin and A's Machine come from the carrier's hand-over
// (carrier_own.go), and B's acceptances feed the Machine.

// ownHeader is the header of a message of A to itself: from this launch to this launch, on
// the session that A's origin is bound to, which is A's session with B. A node that is not
// A with runs, or has no origin yet, has none.
func (r *Replication) ownHeader() (record.ControlHeader, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.ownHeaderLocked()
}

func (r *Replication) ownHeaderLocked() (record.ControlHeader, error) {
	if err := r.readyLocked(); err != nil {
		return record.ControlHeader{}, err
	}
	s := r.roles
	if s == nil || s.cfg.runs == nil || r.authority == nil || r.local != r.authority.Sequencer {
		return record.ControlHeader{}, fmt.Errorf("%w: this node hands nothing over to itself", ErrNotReady)
	}
	session, ok := s.originSession(r.hash)
	if !ok {
		return record.ControlHeader{}, fmt.Errorf("%w: A has no origin of its own yet", ErrNotReady)
	}
	return record.ControlHeader{Authority: r.hash, Closure: r.authority.Closure, Sender: r.local, Receiver: r.local, Session: session}, nil
}

// originSession is the session that this node's origin under hash is bound to.
func (s *roleState) originSession(hash record.Hash) (fsapi.UUID, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.origin == nil || s.origin.hash != hash {
		return fsapi.UUID{}, false
	}
	return s.origin.session, true
}

// admitOwn admits a handed-over message: its header is the one of A to itself now, and the
// session of A's origin with B is READY. So an own write lives and ends with that session,
// as the write of another origin does with its session with A.
func (r *Replication) admitOwn(header record.ControlHeader) (*closure, *origin.Origin, error) {
	r.mu.Lock()
	want, err := r.ownHeaderLocked()
	if err == nil && header != want {
		err = fmt.Errorf("%w: a message of A to itself that is not of the session of its origin", ErrNotReady)
	}
	if err == nil {
		if bound, ok := r.sessions[want.Session]; !ok || !bound.ready || bound.peer != r.authority.OwnerPartner {
			err = fmt.Errorf("%w: the session of A's origin with B is not READY", ErrNotReady)
		}
	}
	hash, s := r.hash, r.roles
	r.mu.Unlock()
	if err != nil {
		return nil, nil, err
	}
	cl, err := s.closureFor(hash)
	if err != nil {
		return nil, nil, err
	}
	o, err := s.originFor(hash)
	return cl, o, err
}

// ownRequest is the REQUEST of A's own origin at A's Machine. It counts as one of the
// session of the origin with B, and is withdrawn with it.
func (r *Replication) ownRequest(ctx context.Context, c record.NormalControl, p Planning) error {
	q, ok := c.Payload.(record.Request)
	if !ok {
		return fmt.Errorf("normalnode: not a REQUEST: %w", fsapi.Invalid)
	}
	cl, _, err := r.admitOwn(c.Header)
	if err != nil {
		return err
	}
	_, err = r.enqueue(ctx, cl, sequencer.Request{Wire: q, Launch: c.Header.Sender, Session: c.Header.Session, Command: p.Command, Cred: p.Cred, Allocation: p.Allocation})
	return err
}

// ownRefused tells A's origin that A denied its request.
func (r *Replication) ownRefused(c record.NormalControl) {
	if _, o, err := r.admitOwn(c.Header); err == nil {
		o.Refused(c)
	}
}

// ownControl routes a handed-over control body other than a request or its reply: the
// origin's CANCEL to the Machine, and the Machine's answer to it and PUBLISHED to the origin.
func (r *Replication) ownControl(ctx context.Context, c record.NormalControl) error {
	cl, o, err := r.admitOwn(c.Header)
	if err != nil {
		return err
	}
	switch body := c.Payload.(type) {
	case record.Cancel:
		if cl.clients {
			return cl.cancel(ctx, c.Header, body)
		}
	case record.CancelReply:
		if r.resumes() {
			return o.HandleCancelReply(c)
		}
	case record.Published:
		return o.HandlePublished(ctx, c)
	}
	return fmt.Errorf("normalnode: control %T of A to itself is not routed: %w", c.Payload, fsapi.Unsupported)
}

// ownData routes a handed-over creator frame: A's grant or certificate, to A's origin.
func (r *Replication) ownData(ctx context.Context, frame []byte) error {
	ref, err := record.NormalReference(frame)
	if err != nil {
		return err
	}
	if ref.Kind != record.NormalGrantKind && ref.Kind != record.NormalSelectionKind {
		return fmt.Errorf("normalnode: DATA kind %d of A to itself is not routed: %w", ref.Kind, fsapi.Unsupported)
	}
	header, err := r.ownHeader()
	if err != nil {
		return err
	}
	_, o, err := r.admitOwn(header)
	if err != nil {
		return err
	}
	return toOrigin(ctx, o, ref.Kind, frame)
}

// ownClosure is A's closure if header is of B on a node that is A with runs, else nil. The
// caller has admitted header.
func (r *Replication) ownClosure(header record.ControlHeader) *closure {
	r.mu.Lock()
	s, hash := r.roles, r.hash
	mine := s != nil && s.cfg.runs != nil && r.authority != nil && r.local == r.authority.Sequencer && header.Sender == r.authority.OwnerPartner
	r.mu.Unlock()
	if !mine {
		return nil
	}
	cl, err := s.closureFor(hash)
	if err != nil {
		return nil
	}
	return cl
}

// ownAccepted takes B's acceptance of a write of A's own, after A's origin took it. A keeps
// the frame as evidence, with the origin's own frames of the slot, which it reads from the
// origin and not from the wire: the origin has them only once they are synced. Then
// COMMIT_ACCEPT gives the Machine the choice, and RESULT_ACCEPT the result, which
// publishes. The coverage is A's own: its stream holds the frame, and B accepted behind
// A's DURABLE for it. An acceptance of a slot that the origin has no frames of feeds
// nothing: the slot is over.
func (c *closure) ownAccepted(ctx context.Context, o *origin.Origin, accepted record.NormalRef, frame []byte) error {
	rec, err := record.DecodeNormal(frame)
	if err != nil {
		return err
	}
	a, ok := rec.Payload.(record.MemoryAcceptance)
	if !ok {
		return fmt.Errorf("normalnode: %T is no acceptance: %w", rec.Payload, fsapi.Invalid)
	}
	own := o.Own(a.Grant)
	if len(own) == 0 {
		return nil
	}
	// All of it in c.sequence, which has A's right as the sequencer (serving_gate.go): a
	// stopped A keeps no evidence and steps nothing.
	return c.sequence(ctx, func(ctx context.Context) error {
		target, err := c.keepOwn(own, a.Target)
		if err != nil {
			return err
		}
		if err := c.frames.Retain(accepted, frame); err != nil {
			return err
		}
		return c.stepOwn(ctx, a, accepted, target)
	})
}

// The phases of a memory acceptance (record.MemoryAcceptance.Phase).
const (
	acceptedChoice = 2
	acceptedResult = 3
)

// stepOwn gives A's Machine the choice or the result that B accepted, and publishes. It
// runs inside c.sequence.
func (c *closure) stepOwn(ctx context.Context, a record.MemoryAcceptance, accepted record.NormalRef, target []byte) (err error) {
	if a.Phase != acceptedChoice && a.Phase != acceptedResult {
		return nil // PREPARED_ACCEPT: the origin chose, and the Machine waits for the choice
	}
	if target == nil { // the origin refuses such an acceptance before, so this is not reached
		return fmt.Errorf("normalnode: B accepted a frame that A's origin does not hold: %w", fsapi.Invalid)
	}
	sources := []record.SourceCoverage{{Stream: a.Target.Stream, Holder: a.Target.Creator, Through: a.Target.Sequence, Last: a.Target}}
	switch a.Phase {
	case acceptedChoice:
		err = c.machine.Choose(ctx, sequencer.Choice{Grant: a.Grant, Choice: a.Target, Acceptance: accepted, Sources: sources})
	case acceptedResult:
		err = c.machine.Protect(ctx, sequencer.Protected{Result: target, ResultAccept: accepted, Sources: sources})
	}
	if err != nil {
		return err
	}
	_, err = c.pump(ctx, record.UUID{})
	return err
}

// keepOwn retains the origin's own frames of one slot as evidence, and returns the one that
// target names, or nil if it is not among them.
func (c *closure) keepOwn(own [][]byte, target record.NormalRef) (found []byte, err error) {
	for _, frame := range own {
		ref, err := record.NormalReference(frame)
		if err != nil {
			return nil, err
		}
		if err := c.frames.Retain(ref, frame); err != nil {
			return nil, err
		}
		if ref == target {
			found = frame
		}
	}
	return found, nil
}
