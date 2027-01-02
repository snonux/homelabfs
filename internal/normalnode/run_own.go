package normalnode

import (
	"context"
	"errors"
	"fmt"
	"time"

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
//
// It does not take the lock of the node. A's Machine asks it inside the stream lock, and a stop, an install and each hello hold the
// lock of the node, and a reset that of the roles too, while they wait for that stream (K1 of docs/todo-notes/r15.md). So the
// header can be of a session that just ended, or of a node that is not ready any more: admitOwn asks both when the message arrives.
func (r *Replication) ownHeader() (record.ControlHeader, error) {
	if r.roles != nil && r.serving.Load() != 0 && r.auth.Permitted(r.local) != 0 { // nobody waits for anything with the lock of auth
		if h := r.roles.own.Load(); h != nil {
			return *h, nil
		}
	}
	return record.ControlHeader{}, fmt.Errorf("%w: this node hands nothing over to itself, or A has no origin of its own yet", ErrNotReady)
}

// ownHeaderLocked is the same with all that has to hold for a message that arrived.
func (r *Replication) ownHeaderLocked() (record.ControlHeader, error) {
	if err := r.readyLocked(); err != nil {
		return record.ControlHeader{}, err
	}
	s := r.roles
	if s == nil || s.cfg.runs == nil || r.authority == nil || r.local != r.authority.Sequencer {
		return record.ControlHeader{}, fmt.Errorf("%w: this node hands nothing over to itself", ErrNotReady)
	}
	h := s.own.Load()
	if h == nil || h.Authority != r.hash {
		return record.ControlHeader{}, fmt.Errorf("%w: A has no origin of its own yet", ErrNotReady)
	}
	return *h, nil
}

// bindOwn keeps the header for the messages of A to itself, with the session that its origin is bound to now. The caller has s.mu.
func (s *roleState) bindOwn(a record.NormalAuthority, hash record.Hash, session fsapi.UUID) {
	if s.cfg.runs == nil || s.local != a.Sequencer {
		return
	}
	s.own.Store(&record.ControlHeader{Authority: hash, Closure: a.Closure, Sender: s.local, Receiver: s.local, Session: session})
}

// errOwnStale refuses a handed-over message that was made in another session than the one
// that A's origin has now. The worker drops it (SessionCarrier.handOwn).
var errOwnStale = fmt.Errorf("%w: a message of A to itself that is not of the session of its origin", ErrNotReady)

// admitOwn admits a handed-over message: its header is the one of A to itself now, and the
// session of A's origin with B is READY. So an own write lives and ends with that session,
// as the write of another origin does with its session with A.
func (r *Replication) admitOwn(header record.ControlHeader) (*closure, *origin.Origin, error) {
	r.mu.Lock()
	want, err := r.ownHeaderLocked()
	if err == nil && header != want {
		err = errOwnStale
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

// ownRefused tells A's origin that A denied its request. If it cannot, the session has to end, so that the origin asks again.
func (r *Replication) ownRefused(c record.NormalControl) error {
	_, o, err := r.admitOwn(c.Header)
	if err == nil {
		o.Refused(c)
	}
	return err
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

// ownData routes a handed-over creator frame: A's grant or certificate, to A's origin. header
// is the one of A to itself when the frame was handed over.
func (r *Replication) ownData(ctx context.Context, header record.ControlHeader, frame []byte) error {
	_, o, err := r.admitOwn(header) // first: a frame of a session that ended is not looked at
	if err != nil {
		return err
	}
	ref, err := record.NormalReference(frame)
	if err != nil {
		return err
	}
	if ref.Kind != record.NormalGrantKind && ref.Kind != record.NormalSelectionKind {
		return fmt.Errorf("normalnode: DATA kind %d of A to itself is not routed: %w", ref.Kind, fsapi.Unsupported)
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

// acceptedOwn is B's acceptance of an own write of A: first for A's origin, then for A's
// closure (ownAccepted). A stopped A, whose right to choose or whose right as the sequencer
// a takeover stopped, takes nothing of it and answers nothing, and that is no error: an
// error would end the session over which B copies A's stream, and the origin would send
// again on each new one (G1 of the review of part 2b). A stopped B does the same (ownStep).
// Who waits at the origin hears of the stop from the origin, and RestartWait names the slot.
func (c *closure) acceptedOwn(ctx context.Context, o *origin.Origin, accepted record.NormalRef, frame []byte) error {
	err := toOrigin(ctx, o, record.NormalAcceptanceKind, frame)
	if err == nil {
		err = c.ownAccepted(ctx, o, accepted, frame)
	}
	if stoppedA(err) {
		return nil
	}
	return err
}

// stoppedA reports that err is the stop of one of A's rights by a takeover.
func stoppedA(err error) bool {
	return errors.Is(err, ErrGateStopped) || errors.Is(err, origin.ErrStopped)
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
		_, again := c.frames.Frame(accepted)
		if err := c.frames.Retain(accepted, frame); err != nil {
			return err
		}
		return c.stepOwn(ctx, a, accepted, target, again)
	})
}

// The phases of a memory acceptance (record.MemoryAcceptance.Phase).
const (
	acceptedChoice = 2
	acceptedResult = 3
)

// stepOwn gives A's Machine the choice or the result that B accepted, and publishes. It
// runs inside c.sequence.
//
// B gives its acceptance again on each new session, as what followed can be lost with the one before: the certificate or PUBLISHED of A to
// itself is dropped when its session ends (handOwn). So A answers it again, as closure.repeat does for the write of another node.
func (c *closure) stepOwn(ctx context.Context, a record.MemoryAcceptance, accepted record.NormalRef, target []byte, again bool) (err error) {
	if a.Phase != acceptedChoice && a.Phase != acceptedResult {
		return nil // PREPARED_ACCEPT: the origin chose, and the Machine waits for the choice
	}
	if target == nil { // the origin refuses such an acceptance before, so this is not reached
		return fmt.Errorf("normalnode: B accepted a frame that A's origin does not hold: %w", fsapi.Invalid)
	}
	h, open := c.machine.Holder()
	if done, err := c.published.again(ctx, a.Target.Creator, a, open && h.Slot == a.Slot); done || err != nil {
		return err
	}
	sources := []record.SourceCoverage{{Stream: a.Target.Stream, Holder: a.Target.Creator, Through: a.Target.Sequence, Last: a.Target}}
	switch a.Phase {
	case acceptedChoice:
		err = c.machine.Choose(ctx, sequencer.Choice{Grant: a.Grant, Choice: a.Target, Acceptance: accepted, Sources: sources})
	case acceptedResult:
		err = c.machine.Protect(ctx, sequencer.Protected{Result: target, ResultAccept: accepted, Sources: sources})
	}
	if err == nil && again {
		err = c.machine.Resend(ctx)
	}
	if err != nil {
		return err
	}
	_, err = c.pump(ctx, record.UUID{})
	return err
}

// endsOwn gives A's own origin, on its new session, the answers of its writes that A published. The way of a write of another node, the
// result once more and B's receipt for it, is not sure here: once all nodes agreed on a start above the slot, A forgot the frames before that
// result and B its receipt (part 15 of the transactions), and PUBLISHED can be lost before that with a session. What A answers from it keeps
// until this origin has the answer too (dropAnswers). An origin that is stopped takes nothing, as in Resume.
func (r *Replication) endsOwn(ctx context.Context, session fsapi.UUID, o *origin.Origin) error {
	header, err := r.ownHeader()
	if err != nil || header.Session != session {
		return nil // not A with runs, or not the session of its origin with B: an answer that comes too late must not end that of another node
	}
	cl, err := r.roles.closureFor(header.Authority)
	if err != nil {
		return nil
	}
	for _, result := range o.Unanswered() {
		a, err := cl.published.resultAt(result)
		if err != nil {
			return err
		}
		if a == nil {
			continue // the slot is open, and B's receipt ends it (stepOwn)
		}
		accepted, err := a.acceptance()
		if err != nil {
			return err
		}
		err = o.HandleAcceptance(ctx, accepted)
		if err == nil {
			err = o.HandlePublished(ctx, record.NormalControl{Header: header, Payload: a.published(cl.published.generations())})
		}
		if err != nil {
			if o.Blocked() != nil {
				return nil
			}
			return err
		}
	}
	return nil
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

// ownWait says that the slot of an own write of A is open and nobody in this process can end
// it (part 8 of the transactions, item 6). Only A's own origin has its choice and its
// result; if A has none under this authority, or it is gated for good, the slot stays open
// until a new authority. An origin that is away is not that: it returns with its next
// session. It is an errHeld, as the wait of a transaction is.
type ownWait struct {
	authority record.Hash
	slot      record.OrderedSlot
	why       error // what gates the origin, or nil: A has none
}

func (w *ownWait) Error() string {
	why := "A has no origin under this authority that holds its grant"
	if w.why != nil {
		why = fmt.Sprintf("A's own origin is gated for good (%v)", w.why)
	}
	return fmt.Sprintf("WAITING(restart): slot %d of authority %x is open for a write of A's own, and %s. "+
		"Only that origin could choose for it, so A grants nothing more under this authority, to itself or to another node, and this never ends by itself. "+
		notIfItStays+"If B will not come back, give that command before any new start. "+
		"Start the node again: a new authority then decides the slot from the disks",
		w.slot.Serial, w.authority[:6], why)
}

func (w *ownWait) Unwrap() error { return errHeld }

// ownWait is the ownWait of the installed closure, or nil. It reads what the last look at
// the holder noted (closure.checkHolder), and waits for no step of A and for no handler.
func (s *roleState) ownWait(authority record.Hash) *ownWait {
	s.mu.Lock()
	c, o := s.closure, s.origin
	s.mu.Unlock()
	if s.cfg.runs == nil || c == nil || c.hash != authority {
		return nil
	}
	h := c.hold.open.Load()
	if h == nil || h.Launch != s.local { // a run's slot is not noted: it is its service's
		return nil
	}
	if o == nil || o.hash != authority {
		return &ownWait{authority: authority, slot: h.Slot}
	}
	if why := o.origin.Blocked(); why != nil && !errors.Is(why, origin.ErrAway) {
		return &ownWait{authority: authority, slot: h.Slot, why: why}
	}
	return nil
}

// stopOwnOrigin stops A's own origin for good once A's right as the sequencer is stopped
// (K1 of the review of part 2d; part 8 of the transactions, item 6). A right does not come
// back, so nothing of this origin ends any more under the authority, and who waits there
// must hear it and not wait on. The sweep of a stopped A calls it (closure.checkHolder), only
// with runs. It holds no lock while it calls
// the origin, and does nothing a second time that matters: the origin stays stopped.
func (s *roleState) stopOwnOrigin(c *closure) {
	why := c.serial.stopped()
	if why == nil {
		return
	}
	s.mu.Lock()
	o := s.origin
	s.mu.Unlock()
	if o != nil && o.hash == c.hash {
		o.origin.Stop(why)
	}
}

// partnerWait is A's wait for its partner: a slot of A's own has been open for longer than
// the others wait behind a slot, so B has not accepted what would end it.
type partnerWait struct {
	authority record.Hash
	slot      record.OrderedSlot
	since     time.Time
	partner   record.Launch
	why       error // what holds A's origin up, or nil: it waits for B's acceptance
}

func (w *partnerWait) Error() string {
	why := "A's origin has sent what it has and waits for B's acceptance"
	if w.why != nil {
		why = fmt.Sprintf("A's origin is held up: %v", w.why)
	}
	return fmt.Sprintf("WAITING(owner-partner): slot %d of authority %x is open for a write of A's own since %s, and B, node %s, has not accepted what ends it. %s. "+
		"Every other write waits behind it. Look at that node: if its status says PIN_FULL, or its carrier names the room of its role, its pin of its copy of A's stream is full",
		w.slot.Serial, w.authority[:6], w.since.UTC().Format(time.RFC3339), w.partner.Node, why)
}

func (w *partnerWait) Unwrap() error { return fsapi.Unavailable }

// PartnerWait reports on an A with runs that a slot of its own has stayed open between two
// looks at the holder for as long as the others wait behind a slot (roleState.holderWait):
// which slot, since when the looks see it open, and which node B is, whose acceptance ends it.
// Nil on every other node, without runs, and for a slot that is younger. It is one look old
// (closure.checkHolder, or lookAtOwnSlot on a node without the client path), and it is no
// RestartWait: a B that has room again ends it, if B is still that launch and A's origin comes
// back to it (without the client path it does not, once its session ended with the write in doubt).
// It is nil at a stopped A, which no look updates, and behind an origin that is gated for good:
// RestartWait speaks there. A full pin of B ends in it (part 9 of the transactions, item 4).
func (r *Replication) PartnerWait() error {
	if w := r.partnerWait(); w != nil {
		return w
	}
	return nil
}

func (r *Replication) partnerWait() *partnerWait {
	r.mu.Lock()
	s, a, hash := r.roles, r.authority, r.hash
	r.mu.Unlock()
	if s == nil || s.cfg.runs == nil || a == nil || s.local != a.Sequencer {
		return nil
	}
	s.mu.Lock()
	c, o := s.closure, s.origin
	s.mu.Unlock()
	if c == nil || c.hash != hash {
		return nil
	}
	h, at := c.hold.open.Load(), c.hold.seen.Load()
	if h == nil || h.Launch != s.local || at == nil || at.slot != h.Slot.Serial || at.last.Sub(at.since) < s.holderWait() {
		return nil
	}
	if c.serial.stopped() != nil || s.ownWait(hash) != nil {
		return nil // RestartWait says what ends it
	}
	w := &partnerWait{authority: hash, slot: h.Slot, since: at.since, partner: a.OwnerPartner}
	if o != nil && o.hash == hash {
		w.why = o.origin.Blocked()
	}
	return w
}
