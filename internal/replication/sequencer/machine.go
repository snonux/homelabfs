package sequencer

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"sync/atomic"
	"time"

	"git.buetow.org/homelabfs/internal/admission"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/storage"
)

// RequestReply and CancelReply states (record.RequestReply, record.CancelReply).
const (
	replyDenied        uint8 = 2
	replyBusy          uint8 = 6
	replyUnsupported   uint8 = 7
	cancelWithdrawn    uint8 = 1
	cancelGranted      uint8 = 2
	cancelUnknown      uint8 = 3
	choiceDecline      uint8 = 2
	maxReplyCode             = 15
	errPrefix                = "replication sequencer"
	defaultNoEffect          = fsapi.Unavailable
	defaultCostOps           = 1
	defaultCostWorkers       = 1
)

// ErrPoisoned reports that A's ledger refused an install; no grant follows.
var ErrPoisoned = errors.New(errPrefix + ": ledger poisoned")

// ErrLater is what a View gives for a candidate that it has no room for now and expects to
// have soon. Like NoSpace it says that the view kept nothing of it.
var ErrLater = fmt.Errorf("%s: no room in the view yet: %w", errPrefix, fsapi.Unavailable)

// dispatchRetry is returned only at the two points which leave the same
// request at the head without a staged candidate or a ledger install.
type dispatchRetry struct {
	operation record.UUID
	cause     error
}

func (e *dispatchRetry) Error() string { return e.cause.Error() }
func (e *dispatchRetry) Unwrap() error { return e.cause }

// WaitingOnRetry identifies a direct planning or staging retry from Step.
// Do not look through wrappers: another step might have failed after it.
func WaitingOnRetry(err error) (Event, bool) {
	e, ok := err.(*dispatchRetry)
	if !ok || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return Event{}, false
	}
	return Event{Kind: Waiting, Operation: e.operation}, true
}

type phase uint8

const (
	idle     phase = iota // dispatched; planning failed transiently and is retried
	planned               // planned (candidate staged once staged is set); grant not yet installed
	granted               // grant installed; waiting for O's choice and M's COMMIT_ACCEPT
	selected              // certificate installed; waiting for the protected result
	finished              // published in the view; PUBLISHED not yet handed to the network
)

// outstanding is the single serial slot of the closure.
type outstanding struct {
	phase     phase
	request   Request
	lease     *admission.Lease
	stage     logicalview.Stage
	digest    record.Hash
	staged    bool
	plan      fsservice.Planned
	waited    bool       // no room for the grant, or no proof of its predecessor: encode it again
	full      bool       // it waits for room in A's stream
	roomSince *time.Time // first look at this request without room (AnswerRoomWait)
	grantRaw  []byte
	grant     record.NormalRef
	choice    Choice
	selRaw    []byte
	evidence  logicalview.Evidence
	published record.Published
	adopted   *record.Adoption // a restarted origin's next launch ends it (Adopt), or nil
	silent    bool             // no session with that launch yet
}

// Machine is the per-closure serial-grant state machine. It is not safe for
// concurrent use; the caller serializes every method.
type Machine struct {
	config   Config
	hash     record.Hash
	queued   map[*admission.Lease]Request
	slot     *outstanding
	poisoned bool
	// abandoned is behind Abandon.
	abandoned bool
	barriers  map[*admission.Lease]BarrierRequest           // queued barriers
	barrier   *barrier                                      // the dispatched barrier
	covered   map[record.OriginStream]record.SourceCoverage // per-stream coverage behind the visible cut
	replaced  *replacedSeed                                 // the accepted SeedReplacedA, for an identical retry
	transfer  *imported                                     // the imported placement transfer at A' (transfer_import.go)
	gave      bool                                          // a grant went out: no second Machine under this authority (Spent)
	runs      *runs                                         // nil: runs are disabled (run.go)

	unfinished *atomic.Pointer[Unfinished] // read without the caller's lock
}

// New validates the configuration and installed authority.
func New(c Config) (*Machine, error) {
	if c.Planner == nil || c.View == nil || c.Verifier == nil || c.Ledger == nil || c.Frames == nil || c.Network == nil || c.Budget == nil || c.Closure == "" {
		return nil, reject(fsapi.Invalid, "incomplete configuration")
	}
	hash, err := record.NormalAuthorityHash(c.Authority)
	if err != nil {
		return nil, fmt.Errorf("%s: installed authority: %w", errPrefix, err)
	}
	if c.Stream.Origin != c.Authority.Sequencer.Node || c.Stream.Cluster != c.Authority.Cluster || !c.Stream.Journal.Valid() {
		return nil, reject(fsapi.Invalid, "stream is not the sequencer's own origin stream")
	}
	if c.Baseline == (record.Hash{}) {
		return nil, reject(fsapi.Invalid, "missing baseline hash")
	}
	if c.NoEffect.Code == 0 {
		c.NoEffect.Code = uint16(defaultNoEffect)
	}
	if c.Issued == nil {
		c.Issued = new(Issued)
	}
	if c.Cost == (admission.Resources{}) {
		c.Cost = admission.Resources{Operations: defaultCostOps, Workers: defaultCostWorkers}
	}
	return &Machine{config: c, hash: hash, queued: map[*admission.Lease]Request{}, unfinished: &atomic.Pointer[Unfinished]{}}, nil
}

// Submit queues one origin request fairly by origin peer. A duplicate
// operation identity, queued or outstanding, is refused with fsapi.Exists. A
// request for which the budget has no room is admission.ErrCapacity and leaves
// nothing behind; its caller may answer it with Busy.
func (m *Machine) Submit(r Request) error {
	if m.abandoned {
		return ErrPoisoned // a place in the budget would be that of a Machine that never takes its turn
	}
	if !r.Wire.Operation.Valid() || r.Launch.Node != r.Wire.Origin.Origin || !r.Launch.Incarnation.Valid() {
		return reject(fsapi.Invalid, "request without operation or origin launch")
	}
	if !slices.Contains(m.config.Authority.Admitted, r.Launch.Node) {
		return reject(fsapi.Permission, "origin not admitted")
	}
	if m.inUse(r.Wire.Operation) {
		return reject(fsapi.Exists, "operation already submitted")
	}
	if r.Wire.Document.Internal == nil || r.Wire.Document.Original != nil {
		return reject(fsapi.Unsupported, "only internal request documents can be granted (G-09)")
	}
	if !sameCredentials(r.Wire.Credentials, r.Cred) {
		return reject(fsapi.Invalid, "credentials differ from the submitted claim")
	}
	lease, err := m.config.Budget.Enqueue(admission.Request{Peer: hex.EncodeToString(r.Launch.Node[:]), Volume: hex.EncodeToString(r.Wire.Origin.Volume[:]),
		Closure: m.config.Closure, Class: admission.Live, Cost: m.config.Cost, Mutating: true})
	if err != nil {
		return fmt.Errorf("%s: admission: %w", errPrefix, err)
	}
	r.Command = r.Command.Clone()
	r.Cred = r.Cred.Clone()
	m.queued[lease] = r
	return nil
}

// Cancel answers CANCEL from the original origin: WITHDRAWN removes a queued,
// never-granted request; GRANTED names the outstanding grant (only a durable
// DECLINE can resolve it); otherwise UNKNOWN.
func (m *Machine) Cancel(origin record.OriginStream, operation fsapi.UUID) record.CancelReply {
	return m.cancel(operation, func(r Request) bool { return r.Wire.Origin == origin })
}

// CancelFrom is Cancel for a caller that knows the origin by its launch.
func (m *Machine) CancelFrom(origin record.Launch, operation fsapi.UUID) record.CancelReply {
	return m.cancel(operation, func(r Request) bool { return r.Launch == origin })
}

func (m *Machine) cancel(operation fsapi.UUID, by func(Request) bool) record.CancelReply {
	reply := record.CancelReply{Operation: operation, State: cancelUnknown}
	if lease := m.find(operation); lease != nil && by(m.queued[lease]) {
		if lease.Release() == nil {
			delete(m.queued, lease)
			reply.State = cancelWithdrawn
		}
		return reply
	}
	s := m.slot
	if s == nil || s.request.Wire.Operation != operation || !by(s.request) {
		return reply
	}
	switch {
	case s.phase >= granted:
		grant := s.grant
		reply.State, reply.Grant = cancelGranted, &grant
	case !s.staged && s.lease.Release() == nil: // dispatched, but it waits for a plan or for room
		m.slot = nil
		reply.State = cancelWithdrawn
	}
	return reply
}

// Withdraw takes back every request that arrived on a closed session and was
// not granted. Nobody waits for an answer on it any more, and a grant for a node
// that is gone would hold the closure's one slot. The dispatched request goes
// too while nothing of it is staged; once the view holds its candidate it stays,
// as a granted one does. Runs of the session go in the same way (run.go). The next
// Step dispatches what is left.
func (m *Machine) Withdraw(session record.UUID) error {
	if !session.Valid() {
		return nil
	}
	errs := []error{m.withdrawRuns(session)}
	for lease, r := range m.queued {
		if r.Session == session {
			delete(m.queued, lease)
			errs = append(errs, lease.Release())
		}
	}
	if s := m.slot; s != nil && s.phase <= planned && !s.staged && s.request.Session == session {
		m.slot = nil
		errs = append(errs, s.lease.Release())
	}
	return errors.Join(errs...)
}

// Step dispatches the next queued request when no slot is outstanding. It
// plans on the committed visible cut, stages the candidate, installs the
// exact grant in A's ledger and then sends it. With a slot outstanding it
// reports Waiting and changes nothing, however long the slot has waited. A
// ledger without room for a whole new slot (Admitter) also gives Waiting,
// without a Grant: the request keeps its turn and a later Step tries again.
func (m *Machine) Step(ctx context.Context) (Event, error) {
	if err := ctx.Err(); err != nil {
		return Event{}, err
	}
	if m.poisoned {
		return Event{}, ErrPoisoned
	}
	if m.stuck() {
		if e, denied, err := m.denyBehind(ctx); denied || err != nil {
			return e, err
		}
	}
	if s := m.slot; s != nil {
		if s.phase <= planned {
			return m.issue(ctx)
		}
		return Event{Kind: Waiting, Operation: s.request.Wire.Operation, Slot: s.stage.Slot, Grant: s.grant}, nil
	}
	if e, ok, err := m.stepBarrier(ctx, nil); ok {
		return e, err
	}
	if e, ok, err := m.stepRun(ctx, nil); ok {
		return e, err
	}
	lease, ok := m.config.Budget.Next()
	if !ok {
		return Event{Kind: Idle}, nil
	}
	if e, ok, err := m.stepBarrier(ctx, lease); ok {
		return e, err
	}
	if e, ok, err := m.stepRun(ctx, lease); ok {
		return e, err
	}
	r, ok := m.queued[lease]
	if !ok {
		return Event{}, reject(fsapi.Invalid, "budget dispatched a lease this machine did not queue")
	}
	delete(m.queued, lease)
	m.slot = &outstanding{request: r, lease: lease}
	return m.issue(ctx)
}

// plan resolves the request at one pinned committed cut and builds the stage.
func (m *Machine) plan(ctx context.Context) error {
	s := m.slot
	r := s.request
	o, err := m.config.View.Begin(ctx)
	if err != nil {
		return err
	}
	p, err := m.planned(ctx, o, r)
	if closeErr := o.Close(); err == nil && closeErr != nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if m.config.Exact {
		if err := sameIntent(r.Wire.Document, p.Mutation.Intent); err != nil {
			return err
		}
	}
	previous, serial := m.previous(p.Cut), uint64(1)
	if previous != nil {
		serial = previous.Slot.Serial + 1
	}
	s.stage = logicalview.Stage{Slot: record.OrderedSlot{Authority: m.hash, Sequencer: m.config.Authority.Sequencer, Serial: serial}, Previous: previous,
		Origin: r.Wire.Origin, OriginLaunch: r.Launch, Recipient: m.recipient(r.Launch.Node), Claim: p.Claim, Intent: p.Intent, Operations: []storage.Operation{p.Operation}}
	s.plan = p
	s.grantRaw, s.grant, err = m.grantFrame(s.stage, r, p)
	return err
}

// planned asks the planner. An ExactPlanner compares before it reserves the
// operation's ID; plan compares again, whatever the planner did.
func (m *Machine) planned(ctx context.Context, o *logicalview.Observation, r Request) (fsservice.Planned, error) {
	if exact, ok := m.config.Planner.(ExactPlanner); ok && m.config.Exact {
		return exact.PlanExact(ctx, o, r.Cred, r.Command, r.Wire.Operation, r.Allocation, func(planned record.Intent) error { return sameIntent(r.Wire.Document, planned) })
	}
	return m.config.Planner.Plan(ctx, o, r.Cred, r.Command, r.Wire.Operation, r.Allocation)
}

// deny answers a planning refusal. A refused request was never granted, so it
// consumes no slot and its lease is released. A transient failure (context,
// or an error outside the reply code range) keeps the request at the head of
// the closure for the next Step.
func (m *Machine) deny(ctx context.Context, err error) (Event, error) {
	s := m.slot
	var code fsapi.Errno
	final := errors.As(err, &code)
	code = wireCode(code)
	if !final || code == fsapi.OK || int(code) > maxReplyCode && code != fsapi.Busy {
		s.phase = idle
		return Event{}, &dispatchRetry{s.request.Wire.Operation, fmt.Errorf("%s: planning: %w", errPrefix, err)}
	}
	m.slot = nil
	if releaseErr := s.lease.Release(); releaseErr != nil {
		return Event{}, fmt.Errorf("%s: release denied lease: %w", errPrefix, releaseErr)
	}
	reply := record.RequestReply{Operation: s.request.Wire.Operation, State: replyDenied, Code: uint16(code)}
	switch code { // only DENIED has a code on the wire
	case fsapi.Busy:
		reply.State, reply.Code = replyBusy, 0
	case fsapi.Unsupported:
		reply.State, reply.Code = replyUnsupported, 0
	}
	event := Event{Kind: Denied, Operation: reply.Operation, Code: code}
	if err := m.config.Network.Reply(ctx, s.request.Launch, reply); err != nil {
		return event, fmt.Errorf("%s: deny reply: %w", errPrefix, err)
	}
	return event, nil
}

// wireCode is the nearest code that a reply can carry for a final refusal that has
// none on the wire (record.RequestReply ends at 15). As a transient failure it would
// keep the head of the closure for ever, and nobody could write any more.
func wireCode(code fsapi.Errno) fsapi.Errno {
	switch code {
	case fsapi.TooManyLinks:
		return fsapi.NoSpace // a limit is reached
	case fsapi.NameTooLong:
		return fsapi.Invalid
	}
	return code
}

// denyUnstaged answers the request at the head, which has no grant, and leaves nothing of it in
// the view.
func (m *Machine) denyUnstaged(ctx context.Context, code fsapi.Errno) (Event, error) {
	if err := m.unstage(); err != nil {
		return Event{}, err
	}
	return m.deny(ctx, code)
}

// issue plans the request, stages the candidate (once), installs the grant and sends it. After
// Issued.Stop it denies the request instead, before it plans or stages anything.
func (m *Machine) issue(ctx context.Context) (Event, error) {
	s := m.slot
	if m.config.Issued.Stopped() {
		return m.denyUnstaged(ctx, fsapi.Unavailable)
	}
	if s.phase == idle {
		// The first look, or a transient planning failure: the cut is unchanged since.
		s.phase = planned
		if err := m.plan(ctx); err != nil {
			return m.deny(ctx, err)
		}
	}
	if s.waited {
		// Other frames may have taken the position since; the plan stands, as
		// nothing is selected while this slot is outstanding.
		var err error
		if s.grantRaw, s.grant, err = m.grantFrame(s.stage, s.request, s.plan); err != nil {
			return Event{}, err
		}
		s.waited, s.full = false, false
	}
	if s.stage.Recipient == m.config.Authority.OwnerPartner && m.runs.refusesB() {
		return m.denyUnstaged(ctx, fsapi.Unavailable)
	}
	if !s.staged && noRoom(m.config.Ledger, s.grantRaw) {
		// New work waits first when the stream is full: no grant exists and
		// nothing is staged. The request keeps the head of the queue.
		s.waited = true
		m.waitsForRoom(s)
		return Event{Kind: Waiting, Operation: s.request.Wire.Operation, Slot: s.stage.Slot}, nil
	}
	if !s.staged && m.runs != nil {
		if stands, err := m.planStands(ctx); err != nil {
			s.waited = true // as below
			m.waits(s.request.Wire.Operation)
			return Event{}, err
		} else if !stands {
			return m.deny(ctx, fsapi.Busy)
		}
	}
	if !s.staged {
		digest, err := m.config.View.Stage(ctx, s.stage)
		if errors.Is(err, fsapi.NoSpace) || errors.Is(err, ErrLater) {
			// The view has no room for the candidate and kept nothing of it, and
			// no grant exists. A request that kept the head of the closure would
			// stop every later one, for ever or for a wait without a limit.
			return m.deny(ctx, err)
		}
		if err != nil {
			// Above a run the proof may be missing for good. Nothing was granted or
			// staged, so DenyWaiting may answer the request.
			s.waited = m.runs != nil
			m.waits(s.request.Wire.Operation)
			return Event{}, &dispatchRetry{s.request.Wire.Operation, fmt.Errorf("%s: stage candidate: %w", errPrefix, err)}
		}
		s.digest, s.staged = digest, true
	}
	if err := m.counted(s.stage.Slot.Serial, func() error { return m.install(ctx, s.grant, s.grantRaw) }); err != nil {
		if errors.Is(err, ErrGrantsStopped) { // since the look above
			return m.denyUnstaged(ctx, fsapi.Unavailable)
		}
		if s.waited = errors.Is(err, segment.ErrNoRoom); s.waited {
			m.waitsForRoom(s)
		}
		return Event{}, err
	}
	s.phase, m.gave = granted, true
	if m.runs != nil {
		m.runs.refusing = false
	}
	event := Event{Kind: Granted, Operation: s.request.Wire.Operation, Slot: s.stage.Slot, Grant: s.grant}
	if err := m.config.Network.Grant(ctx, s.request.Launch, s.grantRaw); err != nil {
		return event, fmt.Errorf("%s: send grant: %w", errPrefix, err)
	}
	return event, nil
}

// install records one own frame in retained frames and A's ledger. The frame
// was encoded at Ledger.Next outside the allocator's lock; the R11 caller
// serializes the whole call against origin placements
// (normalnode.SerialStream; see the StreamAllocator type comment).
func (m *Machine) install(ctx context.Context, ref record.NormalRef, raw []byte) error {
	return m.installIn(ctx, m.config.Ledger, ref, raw)
}

func (m *Machine) installIn(ctx context.Context, ledger Ledger, ref record.NormalRef, raw []byte) error {
	if err := m.config.Frames.Retain(ref, raw); err != nil {
		return fmt.Errorf("%s: retain own frame: %w", errPrefix, err)
	}
	if err := ledger.Install(ctx, ref, raw); errors.Is(err, segment.ErrNoRoom) {
		m.config.Frames.Forget(ref) // the position stays free for another frame
		return fmt.Errorf("%s: %w", errPrefix, err)
	} else if err != nil {
		m.poisoned = true
		return fmt.Errorf("%w: %v", ErrPoisoned, err)
	}
	return nil
}

// noRoom reports whether the ledger says that it would refuse frame unwritten.
func noRoom(l Ledger, frame []byte) bool {
	a, ok := l.(Admitter)
	return ok && errors.Is(a.Admits(frame), segment.ErrNoRoom)
}

func (m *Machine) find(operation fsapi.UUID) *admission.Lease {
	for lease, r := range m.queued {
		if r.Wire.Operation == operation {
			return lease
		}
	}
	return nil
}

// recipient returns M: B when O=A, otherwise A.
func (m *Machine) recipient(origin record.UUID) record.Launch {
	if origin == m.config.Authority.Sequencer.Node {
		return m.config.Authority.OwnerPartner
	}
	return m.config.Authority.Sequencer
}

func reject(code fsapi.Errno, reason string) error {
	return fmt.Errorf("%s: %s: %w", errPrefix, reason, code)
}
