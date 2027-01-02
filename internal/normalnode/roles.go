package normalnode

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"git.buetow.org/homelabfs/internal/admission"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/recovery/fence"
	"git.buetow.org/homelabfs/internal/recovery/nextview"
	"git.buetow.org/homelabfs/internal/replication/origin"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
	"git.buetow.org/homelabfs/internal/storage"
)

// RoleConfig is the role state a running node constructs per installed
// authority (task x25; Replication-protocol.md, "Daemon wiring (R11, first slice)"). It is
// nil in ReplicationConfig by default, and then nothing below is built.
//
// On A (the installed sequencer) each install captures A's committed state
// from Committed as the logical view's verified baseline and builds, bound to
// that authority: the committed view, its planner, the evidence verifier, A's
// shared stream (SerialStream over Journals), the PUBLISHED-first history
// (PublishedLog), the sequencer Machine, A's memory recipient for remote
// origins and the read server, which serves from that same committed view.
// Every node builds its origin when its first session with its memory
// recipient M is READY (A for O != A, B for O = A, on A's shared stream).
//
// Owner defaults of 2026-12-15 (Paul's standing rule, "always assume the
// default"), recorded in the spec and plan report:
//
//   - Trust is the external trust delegate (logicalview.Verifier) for the
//     baseline, read and handle phases. There is deliberately no default: a
//     nil Trust fails A's install closed.
//   - Carrier is the outbound carrier for A's and the origin's messages
//     (SessionCarrier, G-01, task y25). A nil Carrier refuses every send, so
//     a Machine or origin built without one never issues a message.
//   - One closure volume per authority; any other count fails A's install.
//   - Budget and Limits are required: no calibrated capacity profile exists
//     (admission.DefaultConfig cannot hold A's committed view), so role
//     state without them is refused at attach.
//   - One origin per install: when the session it is bound to closes it is
//     gated (durable state kept), and the next READY session with the same M
//     lifts that gate only if nothing is in doubt (task 1d5,
//     origin_return.go). Every install (the identical authority included)
//     releases it and fences its journal, and the next READY session with M
//     builds a new one over the reopened journal. Resolving what is in doubt
//     without an install is RC/W work.
//   - A re-install of the identical authority keeps A's closure (Machine,
//     committed view, published history). Any other install, a failed one
//     and Close release it: its journal is fenced and its view closed, which
//     returns the budget. A view that still retains published claims cannot
//     close before their retirement (RC/W): the released closure is held
//     (fenced, unreachable, reservation counted, retried on every reset),
//     and while one is held A builds no new closure: such an install fails
//     closed with fsapi.Busy, and Replication.Close reports it (task y25).
//     Once a view that published anything was released, no other is built in this
//     lifetime, also if it closed (errGone). The successor of a takeover in which A stayed
//     (task n15) begins at the files that the takeover made of the disks, and both rules end
//     for the authorities that it came of.
//   - A's closure starts at its committed baseline with no trusted selected
//     cut; restoring an existing normal3 history (RC21, W1) is not wired.
type RoleConfig struct {
	Committed      Committed
	Trust          logicalview.Verifier
	Journals       Journals
	Carrier        Carrier
	Journal        fsapi.UUID // this node's origin journal ID
	PermissionView fsapi.UUID // namespace view of the Unix permission policy
	Budget         *admission.Budget
	Limits         logicalview.Limits
	NamelessEnd    bool // logicalview.Config.NamelessEnd of A's view (key all_origin_nameless_end)

	// ExactRequests asks A to compare each plan with the internal request
	// before granting it, even without a Client. Only tests set this field.
	ExactRequests bool
	// OrderedRequestSpace lets the exact ordered test planner open a
	// temporary WRITE handle after checking the journal's free space.
	// Nil keeps the ordinary logical planner.
	OrderedRequestSpace SpaceSource

	// planner wraps the planner of A's Machine; only the client path sets it
	// (client.go). Nil leaves the logical planner alone.
	planner func(*fsservice.LogicalPlanner) sequencer.Planner
	// boundRoomWait lets the client path answer writes waiting for space in A's journal.
	boundRoomWait  bool
	isolateRetries bool // ClientOptions.IsolateDispatchRetries
	barriers       bool // ClientOptions.Barriers
	barrierLimit   int  // with barriers: how many A takes within an install
	// reserveSnapshots counts room for a complete set in A's stream
	// before a producer can receive a capture request: the gated one, or the one beside clients with the snapshot gate.
	reserveSnapshots bool
	// exactWrites lets the snapshot or ordered planner ask for room before a grant
	// and open a temporary local handle for WRITE. It creates no Client.
	exactWrites *diskRoom
	// snapshotRequests: the snapshot planner takes the requests
	// (ReplicationConfig.PlanSnapshotRequests).
	snapshotRequests bool
	// room is the write floor of the client path, or nil.
	room *diskRoom
	// holderWait is ClientOptions.HolderWait for the status (PartnerWait); zero: slotHolderWait.
	holderWait time.Duration
	// holds lets A's memory role release published slots (client_release.go); only
	// ClientOptions.Retirement sets it. Nil, the role holds everything.
	holds holdsFunc
	// copyEnd is the last frame of this node's own copy of a stream, and floors lets a node come
	// back beside retirement (return_floor.go); ClientOptions.LabRestart with Retirement sets both.
	copyEnd func(context.Context, record.OriginStream) (*record.NormalRef, error)
	floors  bool
	// rights makes the rights of this launch under an authority. Nil, the default: no takeover
	// can stop the roles (ReplicationConfig.Takeover), and no role asks for one.
	rights func(record.NormalAuthority, record.Hash) ([]*fence.Participant, error)
	// successors: a takeover can end an authority here, and it rests on what second_disk.go says.
	successors bool
	// Resync lets this node take part in a resync that an operator asks for
	// (CatchUp.RequestResync; Checkpoints E3 and E5, "Policy driver"): A writes the policies, every
	// replica serves the checkpoint that it has, and a replica that A's policy names fetches and
	// installs it. false, the default: no policy, no reply and no dial. Not together with runs,
	// whose capacity policy drives the same machine without anybody asking.
	Resync bool

	// runs joins phase slots and ordinary writes in one order (run_roles.go). Nil, the
	// default: none of that is built, and every byte and its order are as without it. Only
	// ReplicationConfig.Transactions sets it (run_key.go), and tests.
	runs *runsConfig
}

// resumes reports whether requests outlive their session, as every writer that is not a test
// needs: an origin sends again what is in doubt or takes it back, A answers repeats and
// CANCEL, refuses before a grant what its memory role could not take, and does not let
// others wait for a slot without a bound. The daemon's planners have it.
//
// It takes a pointer because the watch of an open slot asks it all the time: with a value every
// question copied the whole configuration.
func (c *RoleConfig) resumes() bool { return c.planner != nil || c.snapshotRequests }

// Committed supplies A's committed state as a verified baseline snapshot.
// StoreBaseline is the production implementation over the real store.
type Committed interface {
	Baseline(ctx context.Context) (storage.Snapshot, storage.Limits, error)
}

// StoreBaseline captures the real local store's installed cut
// (storage.Store.Capture). Capture requires the caller to exclude all other
// Store use while it runs. Exclusion rule (x25 review, recorded for the
// daemon wiring): Exclusive is the lock every local writer of Store holds,
// and Baseline holds it across Capture. A nil Exclusive refuses the capture,
// so a daemon path that captures a real store with it must supply the
// store's writer lock; it cannot capture while local writers run.
// (daemoncli's replication-serve, task 435, captures only the RAM store
// EmptyBaseline formats for the capture, which has no other writer.)
type StoreBaseline struct {
	Store     *storage.Store
	Exclusive sync.Locker
	Limits    storage.Limits
	MaxBytes  int64
}

// Baseline captures the store under its writer exclusion.
func (b StoreBaseline) Baseline(ctx context.Context) (storage.Snapshot, storage.Limits, error) {
	if b.Store == nil || b.Exclusive == nil {
		return storage.Snapshot{}, storage.Limits{}, fmt.Errorf("normalnode: no committed store or no writer exclusion")
	}
	b.Exclusive.Lock()
	defer b.Exclusive.Unlock()
	s, err := b.Store.Capture(ctx, b.MaxBytes)
	return s, b.Limits, err
}

// Journals opens this node's durable origin stream and reports its next
// free position. *segment.OriginSource satisfies origin.Source.
type Journals interface {
	Open(ctx context.Context, stream record.OriginStream) (origin.Source, uint64, error)
}

// Carrier carries A's messages (sequencer.Network, with acceptances as Data)
// and the origin's (origin.Peer) on the current authenticated sessions. It
// must not call back into the node synchronously.
type Carrier interface {
	sequencer.Network
	origin.Peer
}

func (c RoleConfig) check() error {
	if c.Committed == nil || c.Journals == nil || !c.Journal.Valid() || !c.PermissionView.Valid() || c.Budget == nil || c.Limits == (logicalview.Limits{}) {
		return fmt.Errorf("normalnode: incomplete role configuration")
	}
	if c.Resync && c.runs != nil {
		return fmt.Errorf("normalnode: a resync on request and runs exclude each other: %w", fsapi.Invalid)
	}
	return c.runs.check(c.Carrier)
}

// baselineHash is the closure baseline hash every grant and M's acceptance
// name: a domain-separated SHA-256 over the canonical image and each payload.
func baselineHash(s storage.Snapshot, limits storage.Limits) (record.Hash, error) {
	return logicalview.BaselineHash(s, limits)
}

// roleState is one lifetime's constructed role state. Its own lock never calls
// back into Replication.
type roleState struct {
	cfg   RoleConfig
	local record.Launch
	// producer writes checkpoints beside the clients (client_checkpoint.go), or nil. A full
	// view and the status ask it how its last pass ended.
	producer atomic.Pointer[checkpointer]
	// ids are those of this node's changes on a volume with transactions. The phases of transactions have random ones: a successor
	// asks for some again behind later ones, so no row could hold them.
	ids operationIDs

	mu      sync.Mutex
	closure *closure             // A's closure state of the last built authority
	held    []*closure           // released closures whose view still retains claims
	gone    map[record.Hash]bool // authorities whose released view had published: build refuses for good (errGone)
	spent   map[record.Hash]bool // authorities whose released Machine gave out a slot (errSpent)
	origin  *boundOrigin
	own     atomic.Pointer[record.ControlHeader] // of the messages of A to itself, with the session of origin; written under mu (ownHeader)

	rights map[record.Hash]servingRights // per authority, for the life of this launch (takeRights)

	order    *orderParts // of the Replication
	partners KeptPartners
	begins   *runStart // of the authority that is installed or about to be, with runs on (Replication.installChanging)

	// inherited is what the successor of a takeover begins with, nil without one (succession). Set before its install.
	inherited atomic.Pointer[succession]
	// restoredBase reads the base of a restored authority beside the authority file, nil if there is none (SuccessorFiles.base). A later
	// authority asks for it too. Nil: this node takes no such authority. Set before the first install.
	restoredBase func(record.Hash) (*nextview.View, error)
	// keptRuns is the authority with transactions of which this node's store of takeovers has what it began from (takesRuns).
	keptRuns atomic.Pointer[record.Hash]
	// evidence is that authority too, once the store has its evidence, and the start that this names. keptRuns waits for that start.
	evidence atomic.Pointer[namedStart]
	// catchUp is the service of this node, nil without one (second_disk.go).
	catchUp atomic.Pointer[CatchUp]
}

// boundOrigin is this node's origin for one installed authority, bound to
// the session with M it was built on or returned to (under roleState.mu).
type boundOrigin struct {
	origin  *origin.Origin
	hash    record.Hash
	session fsapi.UUID
	source  *fencedSource // the journal it owns; nil on A's shared stream
}

// ReadConfig builds A's closure state for authority and returns the read
// configuration over its committed view (ReadSource). It runs under the
// replication lock before the authorizer sees the authority.
func (s *roleState) ReadConfig(a record.NormalAuthority) (sequencer.ReadConfig, error) {
	hash, err := record.NormalAuthorityHash(a)
	if err != nil {
		return sequencer.ReadConfig{}, err
	}
	s.mu.Lock()
	kept := s.closure
	s.mu.Unlock()
	if kept != nil && kept.hash == hash {
		return kept.readConfig(), nil // the identical authority re-installed
	}
	c, err := s.build(context.Background(), a)
	if err != nil {
		return sequencer.ReadConfig{}, err
	}
	s.mu.Lock()
	s.closure = c
	s.mu.Unlock()
	return c.readConfig(), nil
}

// closureFor returns A's closure state for the installed authority hash.
func (s *roleState) closureFor(hash record.Hash) (*closure, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closure == nil || s.closure.hash != hash {
		return nil, fmt.Errorf("%w: no sequencer role for the installed authority", ErrNotReady)
	}
	return s.closure, nil
}

// originFor returns this node's origin for the installed authority hash.
func (s *roleState) originFor(hash record.Hash) (*origin.Origin, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.origin == nil || s.origin.hash != hash {
		return nil, fmt.Errorf("%w: no origin role for the installed authority", ErrNotReady)
	}
	return s.origin.origin, nil
}

// carrier is the configured carrier or one that refuses every send.
func (s *roleState) carrier() Carrier {
	if s.cfg.Carrier == nil {
		return noCarrier{}
	}
	return s.cfg.Carrier
}

// sessionClosed gates the origin bound to a closed session (origin.Away), drops
// the DURABLE assertions that wait on it and withdraws its queued requests
// (Replication-protocol, cancellation). The withdrawal comes last: with the
// client path it waits for the stream lock, and so perhaps for a Send of A's to
// another node.
func (s *roleState) sessionClosed(id fsapi.UUID) {
	s.mu.Lock()
	o, c := s.origin, s.closure
	s.mu.Unlock()
	if c != nil {
		c.early.drop(id)
	}
	if o != nil {
		o.origin.Away(id)
	}
	if c != nil {
		c.withdraw(id)
	}
}

// errNoCarrier refuses a send when no carrier is attached (G-01).
var errNoCarrier = fmt.Errorf("%w: no replication carrier attached (G-01)", ErrNotReady)

type noCarrier struct{}

func (noCarrier) Reply(context.Context, record.Launch, record.RequestReply) error {
	return errNoCarrier
}
func (noCarrier) Grant(context.Context, record.Launch, []byte) error    { return errNoCarrier }
func (noCarrier) Selected(context.Context, record.Launch, []byte) error { return errNoCarrier }
func (noCarrier) Published(context.Context, record.Launch, record.Published) error {
	return errNoCarrier
}
func (noCarrier) Data(context.Context, record.Launch, []byte) error { return errNoCarrier }
func (noCarrier) Control(context.Context, record.Launch, record.NormalControl) error {
	return errNoCarrier
}
