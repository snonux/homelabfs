// Package origin implements the origin (O) side of one normal3 ordinary
// operation, for a remote origin (O != A, so the memory recipient M is A) and,
// with a shared stream, for the owner origin (O = A, M = B):
// submit the immutable claim to A, independently check A's grant, durably
// stage the grant fragment while sending it to M, choose COMMIT only after a
// matching PREPARED_ACCEPT (or DECLINE when cancelled first), durably record
// the selected result and reply only after a verified PUBLISHED.
//
// The owner-origin case (O = A, so M is the owner partner B) runs only when
// Config.Shared supplies the sequencer's shared stream allocator: A's grants
// and selections and this origin's frames then share A's one stream. Without
// it (the default) O = A is refused.
//
// It is a pre-integration state machine: no Endpoint, fsservice or daemon
// drives it yet. Durable bytes go through the Source interface and peer
// messages through Peer; both are supplied by the caller. A frame the stream
// has no room for is refused unwritten (ErrFull) and changes nothing. A sync error or
// timeout is uncertain: the operation and the whole origin are gated and
// nothing is retried or reversed. No timer, cancelled wait or lost message
// ever chooses for the origin.
//
// After Revoke, Cancel of a staged operation returns ErrBlocked and writes
// no DECLINE: a revoked origin makes no new durable choice, so the slot stays
// unresolved for recovery rather than resolved by an ineligible origin.
//
// Away and Return (return.go) gate the origin while it has no session with M
// and let it go on with the next one, if nothing is in doubt. With
// Config.Resume what is in doubt is sent again instead (resume.go).
// ForgetAnswered (forget.go) drops what is over; without it every operation stays.
// Config.Right (right.go) is what a takeover stops.
//
// BARRIER (barrier.go) serves fsync, fdatasync and directory fsync: O submits
// it to A, durably records the all-origin cut A captured as a NormalBarrier
// frame (syncing O's whole prefix), sends it with DURABLE to M and completes
// only on A's DONE naming that frame. A's refusal ends it BarrierRefused and
// a gated origin ends every unattested barrier BarrierBlocked; WaitBarrier
// returns both as errors, so fsync never reports a refused barrier as success
// and never hangs on a gated origin.
package origin

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
)

var (
	// ErrRefused rejects a message or request without changing any state.
	ErrRefused = errors.New("origin: refused")
	// ErrUncertain reports a sync error/timeout whose durable outcome is unknown.
	ErrUncertain = errors.New("origin: durable outcome uncertain")
	// ErrBlocked reports that the origin gates new work after an uncertain
	// sync or a revocation; only recovery can reopen it, or Return if ErrAway
	// is the only reason.
	ErrBlocked = errors.New("origin: gated")
	// ErrFull reports that the stream has no room for the frame, or for the
	// whole operation at Submit. Nothing was written or sent and nothing is
	// gated: the operation keeps the state its durable frames gave it, neither
	// committed nor lost, and the same call may be tried again.
	ErrFull = errors.New("origin: stream full, nothing written")
	// ErrIDConflict reports a changed claim under an existing operation ID.
	ErrIDConflict = errors.New("origin: operation ID conflict")
	// ErrUnknown reports an operation this origin never admitted, or forgot.
	ErrUnknown = errors.New("origin: unknown operation")
	// ErrCommitted reports a cancel after durable COMMIT: it only detaches.
	ErrCommitted = errors.New("origin: already committed")
	// ErrNotSent is a Peer's error for a message of which nothing left this
	// node. Submit then takes the operation back.
	ErrNotSent = errors.New("origin: not sent")
)

// Source is the origin's durable journal. Append returns only after the frame
// and its whole contiguous prefix are synced. segment.ErrNoRoom refuses the
// frame before anything is written; any other error is uncertain.
// *segment.OriginSource satisfies it.
type Source interface {
	Append(ctx context.Context, frame []byte) (record.NormalRef, error)
}

// GrantRoom is a Source that keeps room for the frames of n submitted
// operations whose grants may still arrive, or refuses with segment.ErrNoRoom.
type GrantRoom interface {
	ExpectGrants(n int) error
}

// Peer sends on the authenticated current session. Data carries exact
// HFSNREC frames, Control HFSNCTL bodies. A send error loses no durable state;
// unless it is ErrNotSent, the message may have arrived.
// Implementations must not call back into the Origin synchronously.
type Peer interface {
	Data(ctx context.Context, to record.Launch, frame []byte) error
	Control(ctx context.Context, to record.Launch, c record.NormalControl) error
}

// SharedStream is A's one origin stream, shared between the sequencer and A's
// own origin role (O = A). Next is the next free position. Place assigns that
// position under the stream's own lock, calls encode with it, and returns
// after the encoded frame and its prefix are synced; an encode error is
// returned unchanged and writes nothing. *sequencer.StreamAllocator
// satisfies it.
type SharedStream interface {
	Stream() record.OriginStream
	Next() uint64
	Place(ctx context.Context, encode func(position uint64) ([]byte, error)) (record.NormalRef, error)
}

// Config binds one origin lifetime to the installed authority and its stream.
// Shared configures the owner-origin case and replaces Source and Next; it is
// nil (off) by default. RemoteShared lets a remote origin (O != A) use Shared
// too, for its own stream when others on its node append to it; its M stays A.
type Config struct {
	Authority record.NormalAuthority
	Stream    record.OriginStream
	Launch    record.Launch
	Session   record.UUID
	Next      uint64 // next free local sequence of Stream in Source
	Source    Source
	Shared    SharedStream
	Peer      Peer
	Now       func() record.Time

	RemoteShared bool

	// Resume lets Return go on with operations in doubt, which Resume then
	// sends again. It needs an A that answers CANCEL and repeats its answers.
	Resume bool

	// Evidence keeps the durable frames of an operation until its reply also without Resume,
	// for Own: a sequencer that is its own origin reads the evidence of its slot there.
	Evidence bool

	// Covered, if set, says whether a replica other than A has the stream on its disk up to
	// ref, a choice of this origin. Until it does the choice does not go to A (covered.go). It
	// must not call the origin, nor wait. Nil, the default, waits for no other disk.
	Covered func(ref record.NormalRef) bool

	// Right is asked before every step that chooses or tells what was chosen. Nil, the
	// default, asks nobody.
	Right Right
}

// State is one operation's origin-side phase.
type State uint8

const (
	// Submitted means REQUEST was issued and no grant has been staged.
	Submitted State = iota + 1
	// Cancelled means cancelled before any grant; a later grant is DECLINEd.
	Cancelled
	// Staged means the grant fragment is durable and no choice is made.
	Staged
	// Committed means a durable COMMIT exists.
	Committed
	// Declined means a durable DECLINE exists.
	Declined
	// Resulted means the selected result is durable on O.
	Resulted
	// Replied means PUBLISHED, the durable result and RESULT_ACCEPT agree.
	Replied
	// Uncertain means a sync failed; only recovery resolves it.
	Uncertain
)

// Status is the observable state of one operation. Result is present only
// once Replied; NoEffect marks a NO_EFFECT selection. Withdrawn marks a
// Cancelled operation that A never granted: it has no effect. Denied is A's
// final denial of this submission, nil without one: no grant for it exists or
// will. It says nothing about any frame, nor about earlier uses of the ID.
type Status struct {
	State     State
	Grant     *record.NormalRef
	Result    *record.GrantResult
	NoEffect  bool
	Withdrawn bool
	Denied    *record.RequestReply
}

// Origin is one origin's state machine. Handlers serialize on one mutex, which
// also keeps the local stream contiguous.
type Origin struct {
	mu       sync.Mutex
	cfg      Config
	hash     record.Hash
	claims   record.UUID // the first session: claims compare under it after a Return
	m        record.Launch
	next     uint64
	entered  bool // a handler has the right now (enter)
	expected int  // submitted operations without a durable fragment
	ops      map[record.UUID]*operation
	grants   map[record.NormalRef]*operation
	barriers map[record.UUID]*barrierOp
	blocked  error                 // set by block
	bars     error                 // why no DECLINE is written either; set by block and gate
	reported atomic.Pointer[error] // blocked, for readers that must not wait for mu
	again    []*operation          // in doubt at the last Return: Resume sends them again
	ends     []record.UUID         // barriers that A still has to end: Resume asks for it
	// waiting has the choice of each operation that waits for a second disk (covered.go).
	waiting map[record.UUID][]byte
	// forgotten is the newest cut of the operations that ForgetAnswered dropped, or nil.
	forgotten *record.SelectedRef
}

// New checks the configuration. The owner-origin case (O = A, M = B) needs
// cfg.Shared, the sequencer's shared stream allocator; without it O = A is
// refused.
func New(cfg Config) (*Origin, error) {
	a := cfg.Authority
	m, err := recipient(cfg)
	if err != nil {
		return nil, err
	}
	if cfg.Launch.Node != cfg.Stream.Origin || cfg.Stream.Cluster != a.Cluster || !admitted(a, cfg.Launch.Node) {
		return nil, fmt.Errorf("%w: origin not admitted for stream", ErrRefused)
	}
	h, err := record.NormalAuthorityHash(a)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrRefused, err)
	}
	if cfg.Now == nil {
		cfg.Now = func() record.Time {
			now := time.Now()
			return record.Time{Seconds: now.Unix(), Nanoseconds: uint32(now.Nanosecond())}
		}
	}
	next := cfg.Next
	if cfg.Shared != nil {
		next = cfg.Shared.Next()
	}
	o := &Origin{cfg: cfg, hash: h, claims: cfg.Session, m: m, next: next, ops: map[record.UUID]*operation{}, grants: map[record.NormalRef]*operation{}}
	if err := o.expect(0); err != nil { // an earlier origin's requests are gone
		return nil, err
	}
	return o, nil
}

// recipient checks the stream configuration and returns M: A for a remote
// origin with its own Source, or B for O = A on the shared stream.
func recipient(cfg Config) (record.Launch, error) {
	a := cfg.Authority
	owner := cfg.Launch.Node == a.Sequencer.Node
	switch {
	case cfg.Peer == nil:
		return record.Launch{}, fmt.Errorf("%w: incomplete origin config", ErrRefused)
	case cfg.Shared == nil && owner:
		return record.Launch{}, fmt.Errorf("%w: owner-origin (O = A) is not implemented", ErrRefused)
	case cfg.Shared == nil && (cfg.Source == nil || cfg.Next == 0):
		return record.Launch{}, fmt.Errorf("%w: incomplete origin config", ErrRefused)
	case cfg.Shared == nil:
		return a.Sequencer, nil
	case owner && cfg.RemoteShared:
		return record.Launch{}, fmt.Errorf("%w: A is no remote origin", ErrRefused)
	case !owner && !cfg.RemoteShared:
		return record.Launch{}, fmt.Errorf("%w: the shared stream is only for the owner-origin case", ErrRefused)
	case cfg.Source != nil || cfg.Next != 0:
		return record.Launch{}, fmt.Errorf("%w: the shared stream replaces Source and Next", ErrRefused)
	case cfg.Shared.Stream() != cfg.Stream:
		return record.Launch{}, fmt.Errorf("%w: shared stream is not the origin stream", ErrRefused)
	case !owner:
		return a.Sequencer, nil
	case !a.OwnerPartner.Node.Valid() || !a.OwnerPartner.Incarnation.Valid() || a.OwnerPartner.Node == a.Sequencer.Node:
		return record.Launch{}, fmt.Errorf("%w: owner-origin needs a distinct owner partner B", ErrRefused)
	}
	return a.OwnerPartner, nil
}

func admitted(a record.NormalAuthority, node record.UUID) bool {
	for _, n := range a.Admitted {
		if n == node {
			return true
		}
	}
	return false
}

// Submit admits one immutable claim and sends REQUEST to A. A retry with the
// identical claim returns the existing status (the original result once
// replied, the denial once denied) without a second submission; a changed claim is ErrIDConflict. A
// claim whose frames would not all fit the stream is ErrFull and not admitted,
// and one that surely did not leave (ErrNotSent) is taken back. After any other
// send error the REQUEST may have arrived and is not sent again: A could deny
// the first and grant the second.
func (o *Origin) Submit(ctx context.Context, req record.Request) (Status, error) {
	return o.SubmitOn(ctx, record.UUID{}, req)
}

// SubmitOn is Submit for a claim that may go out on the session only and on no later one: there it is ErrNotSent. Zero is any session.
func (o *Origin) SubmitOn(ctx context.Context, only record.UUID, req record.Request) (Status, error) {
	o.mu.Lock() // Return, which changes the session, cannot come between the look and the send
	defer o.mu.Unlock()
	if only.Valid() && only != o.cfg.Session {
		return Status{}, fmt.Errorf("%w: a later session", ErrNotSent)
	}
	canon, err := o.canonical(req) // reads the session, which Return writes
	if err != nil {
		return Status{}, err
	}
	if _, ok := o.barriers[req.Operation]; ok {
		return Status{}, ErrIDConflict
	}
	op, ok := o.ops[req.Operation]
	if ok && !bytes.Equal(op.request, canon) {
		return Status{}, ErrIDConflict
	}
	if ok {
		return op.status(), nil
	}
	leave, err := o.enter()
	if err != nil {
		return Status{}, err
	}
	defer leave()
	op = &operation{id: req.Operation, request: canon, state: Submitted, done: make(chan struct{})}
	// Once A grants the request, this stream must take its fragment, choice
	// and result, so their room is needed before it is sent.
	if err := o.takeRoom(op); err != nil {
		return Status{}, err
	}
	// The op is registered before sending: a REQUEST lost after delivery
	// still lets its grant be checked and resolved.
	o.ops[req.Operation] = op
	err = o.cfg.Peer.Control(ctx, o.cfg.Authority.Sequencer, o.control(o.cfg.Authority.Sequencer, req))
	if errors.Is(err, ErrNotSent) {
		delete(o.ops, op.id)
		o.giveRoom(op)
		return Status{}, err
	}
	return op.status(), err
}

// takeRoom announces that op's grant may arrive.
func (o *Origin) takeRoom(op *operation) error {
	if op.room {
		return nil
	}
	if err := o.expect(o.expected + 1); err != nil {
		return err
	}
	op.room = true
	return nil
}

// giveRoom gives back what takeRoom took for a grant that will not arrive. To
// announce less is never refused for want of room, and any other error of the
// stream comes back with its next append.
func (o *Origin) giveRoom(op *operation) {
	if op.room {
		op.room = false
		_ = o.expect(o.expected - 1)
	}
}

// expect announces n operations whose grants may still arrive. On A's shared
// stream (O = A) the grant itself is in the stream and counts for them.
func (o *Origin) expect(n int) error {
	var stream any = o.cfg.Source
	if o.cfg.RemoteShared {
		stream = o.cfg.Shared
	}
	if g, ok := stream.(GrantRoom); ok {
		if err := g.ExpectGrants(n); errors.Is(err, segment.ErrNoRoom) {
			return fmt.Errorf("%w: %w", ErrFull, err)
		} else if err != nil {
			return err
		}
	}
	o.expected = n
	return nil
}

// Cancel requests DECLINE, which is possible only before COMMIT. Before any
// grant it withdraws the request at A and DECLINEs any grant that still
// arrives. After COMMIT it changes nothing and returns ErrCommitted.
func (o *Origin) Cancel(ctx context.Context, id record.UUID) (Status, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	op := o.ops[id]
	if op == nil {
		return Status{}, ErrUnknown
	}
	return o.cancel(ctx, op)
}

func (o *Origin) cancel(ctx context.Context, op *operation) (Status, error) {
	if op.refused {
		return op.status(), nil // A holds nothing of it
	}
	switch op.state {
	case Submitted:
		op.cancelled, op.state = true, Cancelled
		return op.status(), o.sendCancel(ctx, op.id)
	case Cancelled, Declined:
		return op.status(), nil
	case Staged:
		if err := o.barsDecline(); err != nil {
			return op.status(), err
		}
		op.cancelled = true
		err := o.choose(ctx, op, choiceDecline, nil)
		return op.status(), err
	case Uncertain:
		return op.status(), ErrUncertain
	default:
		return op.status(), ErrCommitted
	}
}

// Status reports one operation's state.
func (o *Origin) Status(id record.UUID) (Status, bool) {
	o.mu.Lock()
	defer o.mu.Unlock()
	op := o.ops[id]
	if op == nil {
		return Status{}, false
	}
	return op.status(), true
}

// Unresolved lists the grants this origin staged whose slot it has not yet
// seen selected (a session manifest's unresolved grants), in no order.
func (o *Origin) Unresolved() []record.NormalRef {
	o.mu.Lock()
	defer o.mu.Unlock()
	var out []record.NormalRef
	for ref, op := range o.grants {
		if op.selected == nil {
			out = append(out, ref)
		}
	}
	return out
}

// Wait blocks until the operation is Replied, Withdrawn, Denied or Uncertain, or the right
// to choose is stopped (ErrStopped): then nobody learns here what becomes of it.
// Cancelling ctx only detaches the waiter; it never changes the operation.
func (o *Origin) Wait(ctx context.Context, id record.UUID) (Status, error) {
	o.mu.Lock()
	op := o.ops[id]
	o.mu.Unlock()
	if op == nil {
		return Status{}, ErrUnknown
	}
	select {
	case <-op.done:
	case <-o.stopping():
	case <-ctx.Done():
		return Status{}, ctx.Err()
	}
	o.mu.Lock() // a step that had the right ends first
	defer o.mu.Unlock()
	if op = o.ops[id]; op == nil {
		return Status{}, nil // forgotten meanwhile
	}
	if !op.finished {
		o.stop(errStop)
	}
	switch st := op.status(); {
	case st.State == Uncertain:
		return st, ErrUncertain
	case op.halted && !op.closed():
		return st, o.blocked
	default:
		return st, nil
	}
}

// Revoke records a known loss of authority or session eligibility. Every
// later submission, choice and reply is gated; durable state is kept.
func (o *Origin) Revoke(reason error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.gate(fmt.Errorf("%w: %v", ErrBlocked, reason))
}

func (o *Origin) control(to record.Launch, payload any) record.NormalControl {
	return record.NormalControl{Header: record.ControlHeader{Authority: o.hash, Closure: o.cfg.Authority.Closure, Sender: o.cfg.Launch, Receiver: to, Session: o.cfg.Session}, Payload: payload}
}

// canonical returns the exact REQUEST body bytes that identify a claim. Both
// the submitted request and the request part of a grant are compared this way.
func (o *Origin) canonical(req record.Request) ([]byte, error) {
	if req.Origin != o.cfg.Stream {
		return nil, fmt.Errorf("%w: request for another origin stream", ErrRefused)
	}
	c := o.control(o.m, req)
	c.Header.Session = o.claims
	b, err := record.EncodeControl(c)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrRefused, err)
	}
	return b, nil
}
