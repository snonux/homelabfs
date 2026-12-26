// Package sequencer is the closure sequencer (role A) serial-grant state
// machine of the all-origin commit handshake
// (docs/spec/Replication-protocol.md, "Serial grants and conflict resolution"
// and "Commit and publication handshake").
//
// One Machine serves one dependency closure. It is a pure, single-caller event
// machine with no goroutines and no clock: the caller feeds origin
// submissions and retained evidence, and the machine
//
//  1. dispatches the next request fairly from an admission.Budget queue
//     (per origin peer, one mutating lease per closure);
//  2. plans it with the Planner on the committed visible cut;
//  3. stages the candidate in the logical view, builds the exact NormalGrant
//     frame at the next position of A's own stream, installs it in A's ledger
//     and only then sends it;
//  4. on O's durable choice and M's COMMIT_ACCEPT, builds the SlotSelection
//     certificate, verifies it with the evidence Verifier
//     (internal/replication/verify), installs it and sends SELECTED;
//  5. on O's protected result and M's RESULT_ACCEPT, selects and publishes the
//     slot in the logical view, sends PUBLISHED and only then opens the next
//     grant.
//
// A BARRIER (fsync, fdatasync, directory fsync; barrier.go) enters the same
// queue. When dispatched it captures the visible selected cut and the durable
// coverage of every origin stream behind it (recorded since this Machine
// started; complete from genesis), sends the NormalBarrier body to
// O, and on O's synced frame plus M's retention sends DONE and only then
// opens the next grant. It is nonmutating: it consumes no serial.
//
// Publish never sets logicalview.Evidence.Acks: positive frontend view
// barriers are unimplemented (G-08), so publication here is internal and
// sim-only, with no mounted-frontend capability.
//
// No timer, deadline, disconnect or missing message frees an outstanding slot:
// there is no API that drops one. NO_EFFECT is selected only from an exact
// durable DECLINE choice frame that the verifier accepts. A denied request is
// answered DENIED and consumes no slot.
//
// Network, A's ledger/disk, retained frames, planning and the logical view
// sit behind interfaces. The machine is not wired into fsservice, normalnode
// or the daemon.
package sequencer

import (
	"context"
	"maps"
	"slices"
	"sync"

	"git.buetow.org/homelabfs/internal/admission"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
)

// Planner plans one request against a pinned committed observation without
// appending anything. *fsservice.LogicalPlanner implements it.
type Planner interface {
	Plan(ctx context.Context, o *logicalview.Observation, cred fsapi.Cred, c fsapi.Command, claim fsapi.UUID, allocation fsapi.ObjectID) (fsservice.Planned, error)
}

// ExactPlanner is a Planner that lets Config.Exact compare the planned intent before
// the plan reserves the operation's ID. *fsservice.LogicalPlanner implements it.
type ExactPlanner interface {
	Planner
	PlanExact(ctx context.Context, o *logicalview.Observation, cred fsapi.Cred, c fsapi.Command, claim fsapi.UUID, allocation fsapi.ObjectID, same func(record.Intent) error) (fsservice.Planned, error)
}

// View is the committed logical view of the closure. *logicalview.Store
// implements it. The machine is its only mutator.
type View interface {
	Begin(context.Context) (*logicalview.Observation, error)
	Stage(context.Context, logicalview.Stage) (record.Hash, error)
	// Unstage drops a staged candidate that got no grant.
	Unstage(claim fsapi.UUID, digest record.Hash) error
	Select(context.Context, logicalview.Evidence) error
	Publish(context.Context, logicalview.Evidence) error
}

// Ledger is A's owned grant ledger for its own origin stream: the RAM
// installation plus the FIFO append queue to A's OriginSource (Decision 2,
// G-13). Install must accept exactly position Next and fail closed otherwise;
// its sync is not a precondition for sending. A failed Install poisons the
// machine: no further grant is issued. Only segment.ErrNoRoom, a refusal
// before any write, does not.
type Ledger interface {
	Next() uint64
	Install(ctx context.Context, ref record.NormalRef, frame []byte) error
}

// Frames holds the exact creator bytes A retains: its own frames and the
// origin and memory-recipient frames it received. The evidence Verifier must
// read the same store. Retain of identical bytes is idempotent.
type Frames interface {
	Frame(record.NormalRef) ([]byte, bool)
	Retain(record.NormalRef, []byte) error
	Forget(record.NormalRef)
}

// Network carries A's messages to origin O (and, for O=A, to B). A send error
// leaves the machine state unchanged; Resend repeats the exact message.
type Network interface {
	Reply(ctx context.Context, to record.Launch, r record.RequestReply) error
	Grant(ctx context.Context, to record.Launch, frame []byte) error
	Selected(ctx context.Context, to record.Launch, frame []byte) error
	Published(ctx context.Context, to record.Launch, p record.Published) error
}

// Config binds a machine to one installed authority and closure.
//
// Stream is A's own origin stream for the closure history (Origin is the
// sequencer node). Baseline is the hash of the verified baseline the view was
// built from; it is copied into every grant. NoEffect is the fixed terminal
// result a DECLINE resolves to. Budget queues mutating requests of this
// closure; the machine must be its only Enqueue caller. Cost is charged per
// queued request (zero selects one worker and one operation).
//
// Exact says that every request document carries the whole intent, so that A
// selects the metadata alone. A plan with another intent is then denied before
// the grant (sameIntent). Without it A may resolve more than O could know, such
// as the offset of an append, and nothing is compared.
type Config struct {
	Authority record.NormalAuthority
	Closure   string
	Stream    record.OriginStream
	Baseline  record.Hash
	NoEffect  record.GrantResult
	Planner   Planner
	View      View
	Verifier  logicalview.Verifier
	Ledger    Ledger
	Frames    Frames
	Network   Network
	Budget    *admission.Budget
	Cost      admission.Resources
	Exact     bool
	Issued    *Issued // of the authority in this launch; nil: a count that nobody reads
}

// Request is one immutable origin submission (REQUEST O -> A). Wire is the
// claim as received; Command, Cred and Allocation are its decoded planning
// input. Mapping the RequestDocument to a Command is the open gap G-09, so
// the caller supplies both and the machine checks that the credentials agree.
// Session is the session that the request arrived on (Withdraw); a caller
// without sessions leaves it zero.
type Request struct {
	Wire       record.Request
	Launch     record.Launch
	Session    record.UUID
	Command    fsapi.Command
	Cred       fsapi.Cred
	Allocation fsapi.ObjectID
}

// Choice is O's durable choice for the outstanding grant with M's retained
// COMMIT_ACCEPT. Choice and Acceptance bytes must already be in Frames.
// Sources are the authenticated durable-coverage assertions.
type Choice struct {
	Grant, Choice, Acceptance record.NormalRef
	Sources                   []record.SourceCoverage
}

// Protected is O's synced result frame for the selected slot with M's
// RESULT_ACCEPT. Result holds the exact NormalResult frame bytes.
type Protected struct {
	Result       []byte
	ResultAccept record.NormalRef
	Sources      []record.SourceCoverage
}

// EventKind classifies one Step.
type EventKind uint8

const (
	Idle             EventKind = iota + 1 // Idle: no queued request is runnable.
	Waiting                               // Waiting: an outstanding slot or barrier, or a full stream, holds the closure.
	Granted                               // Granted: a grant was installed and sent.
	Denied                                // Denied: the request was refused before any grant.
	BarrierIssued                         // BarrierIssued: a barrier captured the cut and was sent to O.
	BarrierCompleted                      // BarrierCompleted: a barrier was answered without a frame.
	RunStarted                            // RunStarted: a run has the closure; the phase engine goes on (run.go).
)

// Event reports one Step. Code is set for Denied and a refused barrier; Slot
// for Granted, Waiting and BarrierIssued except while retrying before a
// grant. Grant is set for Granted and a Waiting grant.
type Event struct {
	Kind      EventKind
	Operation fsapi.UUID
	Code      fsapi.Errno
	Slot      record.OrderedSlot
	Grant     record.NormalRef
}

// FrameStore is a concurrency-safe in-memory Frames that also satisfies
// verify.Frames.
type FrameStore struct {
	mu     sync.Mutex
	frames map[record.NormalRef][]byte
}

// NewFrameStore returns an empty store.
func NewFrameStore() *FrameStore {
	return &FrameStore{frames: map[record.NormalRef][]byte{}}
}

// Frame returns retained bytes; a miss is unknown evidence, never absence.
func (s *FrameStore) Frame(ref record.NormalRef) ([]byte, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, ok := s.frames[ref]
	return b, ok
}

// Retain stores exact bytes after checking they hash to ref.
func (s *FrameStore) Retain(ref record.NormalRef, raw []byte) error {
	if got, err := record.NormalReference(raw); err != nil || got != ref {
		return fsapi.Invalid
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.frames[ref] = append([]byte(nil), raw...)
	return nil
}

// Refs names every frame that is retained now, in no order.
func (s *FrameStore) Refs() []record.NormalRef {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Collect(maps.Keys(s.frames))
}

// Forget drops a frame that was never installed or sent, or that nothing asks for any more
// (normalnode's retirement).
func (s *FrameStore) Forget(ref record.NormalRef) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.frames, ref)
}
