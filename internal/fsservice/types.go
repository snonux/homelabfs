package fsservice

import (
	"context"
	"io"
	"sync"
	"sync/atomic"

	"git.buetow.org/homelabfs/internal/apply"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/index"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/storage"
)

// State is the per-volume serving gate.
type State uint32

const (
	// Recovering keeps all workload access closed during reconstruction.
	Recovering State = iota + 1
	// Serving admits commands behind the current authority/apply gates.
	Serving
	// Blocked preserves uncertain state and rejects new commands until recovery.
	Blocked
)

// Proposal owns the exact newly authored bytes and source references. Protect
// must retain their entire ordered prefix and dependencies (including async
// delivery obligations), not acknowledge just these frames or their hashes.
type Proposal struct {
	Previous, Through record.FrameRef
	Frames            []segment.Entry
	Selection         apply.Selection
}

// Protocol supplies the real normal-mode trust boundary. Check verifies current
// exclusive authority, partner/session readiness and visibility for the cut at
// both admission and completion. Protect must establish the commit/visibility
// conditions and partner-retained complete prefix, returning an owned proof for
// Authorize. Local Flush runs concurrently; success still requires both results.
// Hooks must impose bounded internal deadlines; request wait cancellation does
// not abort an admitted command. Protect may read the exclusively stable source
// through caller-configured read access while Flush runs, and must close every
// reader before returning. Frames excludes writer-owned OPEN/SEAL; obtain and
// retain the full prefix, including those structural frames, from that source.
// Authorize verifies startup and online complete selections and retains external
// gates through application. No production implementation is supplied here.
type Protocol interface {
	apply.Authorizer
	Check(context.Context, fsapi.Position) error
	Protect(context.Context, Proposal) ([]byte, error)
}

// PermissionPolicy authorizes freshly applied logical metadata and credentials.
// The service requires an explicit policy in normal mode; a privileged daemon
// never implies workload permission. PermissionContext includes involved objects
// and resolved namespace roles. Hooks must not reenter the service.
type PermissionPolicy interface {
	Check(context.Context, fsapi.Cred, PermissionContext) (PermissionDecision, error)
}

// PermissionContext preserves the original caller command and separately identifies
// resolved objects. Attributes are fresh committed metadata, sorted by identity.
// Handle is true only after generation, object and access-mode verification;
// existing descriptor access survives chmod. Name-based traversal checks apply
// to the named parent. Adapters must recheck ancestor search on each pathname
// walk, even when cached dentries or earlier lookup IDs avoid another Lookup.
type PermissionContext struct {
	Command                     fsapi.Command
	Object, Source, Replacement fsapi.ObjectID
	Handle                      bool
	Attributes                  []fsapi.Attr
}

// PermissionDecision binds successful permission checks to a view and policy
// revision for immutable journal authorization inputs.
type PermissionDecision struct {
	View     fsapi.UUID
	Revision uint64
}

// ValidationProfile explicitly permits local-only disposable harness results.
// It supplies no fake ACCEPT, normal durability, emergency authority or daemon
// publication. Both fields are mandatory and normal Protocol must be absent.
type ValidationProfile struct {
	Disposable bool
	Name       string
}

// Workspace supplies fresh, private reconstruction roots, retained on any error.
// ID must be new for each recovery, including failed attempts. Progress can be
// retained across restart; data/journal must always be new empty roots.
type Workspace struct {
	ID                      fsapi.UUID
	Data, Journal, Progress storage.Filesystem
}

// Limits bounds queued immutable commands, I/O, handles, lookup references,
// admitted logical bytes and retained reservation discovery. Zero uses defaults.
type Limits struct {
	Queue, IOBytes, Handles, Lookups, Reservations, Locks int
	LogicalBytes                                          int64
}

// Config transfers exclusive source writer ownership for one volume to Service.
// The caller owns and closes all filesystem roots after Close. Roots must be
// private, disjoint (including ancestors), administratively exclusive and on
// admitted storage. The service checks exact root identities/ownership. Source
// ancestors must already be durably prepared; volume initialization is external.
// No daemon, mount, checkpoint acceptance or retention is configured here.
type Config struct {
	// Private one-use controlled restart seeds; no external configuration can
	// select old native allocator/issuance authority.
	restartIDs           map[fsapi.UUID]bool
	restartHandle        fsapi.OpenHandle
	restartApplied       *apply.BarrieredRestart
	Source, Reservations storage.Filesystem
	Stream               segment.Stream
	Authority            record.Authority
	Storage              storage.Config
	Workspace            Workspace
	// FreshWorkspace supplies a new, empty workspace when Storage.Reuse is
	// on and the store kept in Workspace is refused (storage step S5,
	// plan K3): the service then rebuilds from genesis there and the
	// refused workspace is preserved untouched by the caller. nil: a
	// refusal fails closed.
	FreshWorkspace func(context.Context) (Workspace, error)
	// WorkspaceReady is called once by New when it can serve from its
	// workspace (Workspace, or what FreshWorkspace supplied), before the
	// first journal trim may run (task dc5). A caller that remembers which
	// workspace the next start reuses makes that durable here: after a trim
	// no other workspace can be built, for genesis is gone. An error fails
	// New with the journal untrimmed. nil: nothing is called.
	WorkspaceReady         func(context.Context) error
	Selection              apply.Selection
	Protocol               Protocol
	Permissions            PermissionPolicy
	Reclamation            ReclamationPolicy
	Validation             *ValidationProfile
	RequireControlledViews bool
	Clock                  fsapi.Clock
	Random                 io.Reader
	Limits                 Limits
	Segment                segment.Options
	Apply                  apply.Config
	// PrefixCheck paces the background recheck of the verified journal
	// (task f55, commit_tail.go). Zero values use the defaults.
	PrefixCheck PrefixCheck
	// Pass paces the background checksum pass of the store (g55; storage
	// step S4a A6). It is always on; Interval is the pass period (default
	// 24 h, the first pass one period after the start) and the other
	// fields pace it (storage.PassOptions defaults).
	Pass storage.PassOptions
	// ReportHistory adds History to the status (history_use.go, task ec5).
	// Off, nothing is copied and the status has none.
	ReportHistory bool
	// DiskReserve refuses growing commands while the disk has less than the reserve
	// (disk_reserve.go, task el5). Source and Workspace.Data must know their free space.
	DiskReserve bool
	// TightSpace is for a start that a person lets through with less space than its bound:
	// what frees space needs to leave only what it takes itself, and not the room for the commit and the
	// stop, or nobody could make room (gl5, G3). With Storage.Reuse it does nothing.
	TightSpace bool
	// Logf receives the service's start line with Storage.Reuse on (the
	// reuse outcome and the redo's unverified blocks, storage step S6,
	// review k55s6 round 1 point 2). nil logs through the standard log
	// package.
	Logf func(format string, args ...any)
	// Blocking, if set, is told why just before the service becomes Blocked, so before
	// any caller can see it (task mc5). Blocked is only in memory: a new process on the same
	// volume knows nothing of it. It is also told of the normal end, "service-closed". It can
	// be called more than once and from several goroutines, must return soon, and must not
	// call the service.
	Blocking func(reason string)
}

type command struct {
	request    *fsapi.Request
	value      fsapi.Command
	controlled func(context.Context)
	permit     ControlledPermit
}

// lifetime counts an object's lookup and open-handle references in this
// serving generation. pin is the journaled HandlePin that keeps the object
// from being reaped while referenced; it is the zero UUID for the volume
// root, which journals no pin (pinlessLifetime), and while unpinned: then
// only readers hold it, for whose pin there was no room (task xc5) or who
// asked for none (task 3d5).
type lifetime struct {
	pin      fsapi.UUID
	lookups  uint64
	handles  uint64
	unpinned bool
}
type handle struct {
	object fsapi.ObjectID
	flags  fsapi.OpenFlags
}

// Service coordinates one volume. All catalog, payload and source work runs on
// its bounded worker. Multiple instances may serve disjoint admitted volumes;
// foreign-home coordination and explicit transactions remain a separate service.
// It must not be copied. Close drains accepted commands without canceling them.
type Service struct {
	sourceCut sync.RWMutex
	// reuse is the outcome of the start's reuse of a kept store (S5).
	reuse ReuseStatus
	// journalIndex caches the verified original journal for controlled
	// source capture/verification (journal_index.go, task te4).
	journalIndex journalIndex
	// tail is the commit path's verified journal tail and the background
	// prefix check (commit_tail.go, task f55).
	tail              commitTail
	activePermit      ControlledPermit
	viewAdmission     ControlledAdmission
	controlledEffects map[fsapi.UUID][32]byte
	config            Config
	state             atomic.Uint32
	status            atomic.Pointer[Status]
	stopReason        atomic.Pointer[string]
	pass              backgroundPass
	blockCause        atomic.Uint32  // fsapi.Errno of the failure that blocked serving (task 565)
	telling           sync.WaitGroup // log lines of storeStopped that are under way
	endedBlocked      bool           // a failure had blocked serving when the worker ended; set before done closes (cleanEnd, task 0c5)
	operation         atomic.Int64   // start of the worker's operation, 0 when idle (progress.go)
	stoppedCleanly    bool           // set by Close (StoppedCleanly)
	observedSource    fsapi.Position
	mu                sync.Mutex
	closed            bool
	frontend          bool
	accepted          map[*fsapi.Request]bool
	queue             chan command
	done              chan struct{}
	writer            *segment.Writer
	applied           apply.Result
	selection         apply.Selection
	ids               map[fsapi.UUID]bool // operation IDs in use (opids.go)
	allocations       map[fsapi.ObjectID]bool
	// reserved holds the complete reservation files on disk by operation
	// (reservation_release.go, task vb5): at most Limits.Reservations. A
	// trim does not forget their operations (opids.go, task q65).
	reserved map[fsapi.UUID]reservation
	kept     atomic.Int64 // Status.KeptReservations
	// torn holds the reservation files scanReservations found unfinished
	// (task f65); New removes them after discover unless the journal
	// references their allocation.
	torn []fsapi.ObjectID
	// releases holds, per object, the selected HandleRelease frames that
	// a reclaim cites in PinsReleased (S4a A4): filled by discover from
	// the journal it reads anyway and by journalProtected for every
	// release it appends; an entry leaves with the object's reclaim.
	releases map[fsapi.ObjectID][]record.FrameRef
	// orphans holds the objects this serving generation left without a
	// name and has not reclaimed yet, with the size of their reclaim
	// frame: owed to the journal reserves (journal_budget.go, task 2c5).
	orphans     map[fsapi.ObjectID]int64
	history     *historyReport // nil without Config.ReportHistory
	disk        diskReserve
	usedAt      uint64        // the worker's: the journal sequence of used (used_bytes.go)
	used        atomic.Uint64 // the used bytes plus one, 0 while unknown
	lifetimes   map[fsapi.ObjectID]*lifetime
	unpinned    int // lifetimes without the pin they should have (task xc5)
	handles     map[fsapi.OpenHandle]handle
	nextHandle  fsapi.OpenHandle
	lookupCount uint64
	locks       []heldLock
	pending     map[fsapi.UUID]command
	waits       map[fsapi.UUID]fsapi.LockOwner
	owners      map[fsapi.LockOwner]bool
	sessions    map[fsapi.UUID]bool
	// anchor is the journal floor the retained journal starts after (S6,
	// trim.go): zero for genesis. Guarded by sourceCut once serving.
	anchor index.Mark
	// trimmedStart: the kept record names a floor, so the journal may be
	// trimmed, or the journal starts after its next_floor. Then there is no
	// genesis to rebuild from.
	trimmedStart bool
	trim         trimState
	prepared     preparedHolder
	// pace is the worker's account of the history grown since the last
	// step (history_pace.go); unused with Trim off.
	pace historyPace
}

var _ fsapi.Filesystem = (*Service)(nil)
