// Package logicalview retains bounded immutable owner RAM projections of
// externally verified committed closure cuts. It performs no network protocol,
// source sync, fencing or platform cache invalidation. No production verifier is
// supplied, and constructing a view never authorizes normal daemon publication.
package logicalview

import (
	"context"
	"slices"
	"sync"
	"sync/atomic"

	"git.buetow.org/homelabfs/internal/admission"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/storage"
)

// Phase names an external trust boundary; codec validity is never its proof.
type Phase uint8

const (
	Baseline Phase = iota + 1
	ReadObservation
	HandleAdmission
	HandleRetirement
	Candidate
	Selection
	Publication
	BackingInstalled
	BackingDurable
	Retirement
	Recovery
	// TransactionPublished checks the protected COMPLETE of an all-origin
	// transaction: Stage holds its claim, operations and predecessor, and
	// Evidence the cut, the COMPLETE grant (Proof), its selection (Result)
	// and the domain acknowledgements.
	TransactionPublished
)

// Domain identifies an admitted frontend cache/observation lifetime. Every
// reader and writer, including native/root and retained guest aliases, belongs
// in this inventory. Replacing a session requires external positive exclusion.
type Domain struct{ ID, Session fsapi.UUID }

// HandleCheck binds a home lifetime obligation to an exact description. The
// verifier must protect its home pin before admission and preserve/reconcile
// source obligations before retirement; a RAM map alone is insufficient.
type HandleCheck struct {
	ID         fsapi.OpenHandle
	Object     fsapi.ObjectID
	Flags      fsapi.OpenFlags
	Generation fsapi.UUID
}

// Check is owned input to the external authority/source/barrier verifier.
// Candidate checks include the complete replay bytes and prior source graph.
// Selection requires origin durable commit and distinct recipient retention;
// Publication requires stopped/drained/installed acknowledgements for every
// exact Domain. Retirement requires equivalent durable coverage before release.
type Check struct {
	Handle    *HandleCheck
	Recovery  *RecoveryState
	Phase     Phase
	Authority record.NormalAuthority
	Stage     Stage
	Evidence  Evidence
	Domains   []Domain
	Baseline  []storage.Snapshot
}

// Verifier authenticates current authority and actual durability/retention/cache
// facts, maintaining the closure gate across Check and the synchronous caller.
// Hooks must not reenter Store. There is deliberately no default implementation.
type Verifier interface {
	Check(context.Context, Check) error
}

// Descender is a Verifier that can prove more about a predecessor than that it is the
// visible cut: that no slot between them changed an image. Then the view stages on its
// visible image and names head as the predecessor. visible is nil before the first cut.
// It is called as Check is.
type Descender interface {
	Descends(ctx context.Context, visible, head *record.SelectedRef) error
}

// Limits bound a preallocated admission arena. MaxSnapshotBytes counts complete
// closure catalog encoding plus all logical payload bytes (including holes).
// Four extra snapshot slots cover candidate/temporary copies; recovery has its
// own isolated reservation. Zero fields select conservative finite defaults.
type Limits struct {
	MaxSnapshotBytes, MaxClaimBytes                              int64
	Versions, Claims, Handles, Readers, Dependencies, Identities int
	// Ledger, zero by default, makes the ledger of operation IDs and objects a
	// permanent one with room for this many of each: a refused request costs no entry,
	// and a full ledger ends all writing. Zero, Identities bounds both.
	Ledger  int
	Storage storage.Limits
}

// Config transfers a verified complete baseline into owned RAM. All authority
// volumes must occur exactly once. Generation identifies this serving lifetime,
// not an origin offset. Source pins and unresolved claims survive recovery.
type Config struct {
	Authority  record.NormalAuthority
	Generation fsapi.UUID
	Baseline   []storage.Snapshot
	Sources    []record.SourceCoverage
	Domains    []Domain
	Budget     *admission.Budget
	Verifier   Verifier
	Limits     Limits
	// NamelessEnd, false by default, lets an object end with its last name, in the slot that
	// takes it, and a removed name leave no trace (nameless.go). It is fixed when the view is
	// new, and Restore refuses a state with another setting. It needs Limits.Ledger and
	// excludes transactions.
	NamelessEnd bool
	// Adopted is what seals of the authority's sequencer proved of slots that are over: whose
	// frames count for a claim that a checkpoint has of them. A view that serves gets the one
	// that is open by Adopt.
	Adopted []*record.Adoption
}

// Stage binds immutable internal claim bytes to one exact ordered candidate.
// Operations are complete per-home primitive afterimages, including aliases,
// home ledgers and pin changes; they are not origin-journal sequence numbers.
// Dependencies contain actual pinned replay bytes, never fetch promises.
// This generic form also supports home fragments without extending normal3's
// ordinary grant codec or enabling the unsupported public transaction protocol.
type Stage struct {
	Slot                    record.OrderedSlot
	Previous                *record.SelectedRef
	Origin                  record.OriginStream
	OriginLaunch, Recipient record.Launch
	Claim                   fsapi.UUID
	Intent                  []byte
	Operations              []storage.Operation
	Dependencies            []Dependency
}

// Dependency owns exact original creator bytes pinned to durable coverage.
type Dependency struct {
	Ref   record.NormalRef
	Bytes []byte
}

// Evidence binds an externally checked transition to its exact candidate and
// selected certificate. Result bytes are immutable; absence remains uncertain.
// Sources are actual durable coverage, distinct from acceptance references.
// Acks must exactly match the full current domain inventory for publication.
type Evidence struct {
	NoEffect      bool
	Claims        []fsapi.UUID
	Digest        record.Hash
	Selected      record.SelectedRef
	Sources       []record.SourceCoverage
	Acceptances   []record.NormalRef
	Result, Proof []byte
	Acks          []Domain
}

// Frontiers separates per-origin receipt/durability from closure selection,
// visible RAM and asynchronously installed/durable backing cuts.
type Frontiers struct {
	Sources                               []SourceFrontier
	Selected, Visible, Installed, Durable *record.SelectedRef
}

// SourceFrontier records one complete stream's actual source positions.
type SourceFrontier struct {
	Stream            record.OriginStream
	Received, Durable uint64
}

// Claim retains immutable request/selection/result/source evidence. Selected
// false is unresolved, never a no-effect choice. Backpressure preserves it.
type Claim struct {
	Stage    Stage
	Digest   record.Hash
	Evidence *Evidence
}

type version struct {
	cut           *record.SelectedRef
	images        map[fsapi.UUID]storage.Snapshot
	pins          int
	recoveredPins int
	bytes         int64 // of all images, as project compares them with MaxSnapshotBytes
}
type pending struct {
	claim Claim
	next  *version
}
type openHandle struct {
	Object fsapi.ObjectID
	Flags  fsapi.OpenFlags
}

// Store serializes a dependency closure. Candidates, versions, claims and
// sources stay owned until explicit verified retirement. It must not be copied.
type Store struct {
	mu                sync.Mutex
	config            Config
	hash              record.Hash
	arena, recovery   []*admission.Lease
	versions          []*version
	selected, visible *version
	pending           *pending
	transaction       *TransactionReservation
	claims            map[fsapi.UUID]Claim
	ledger            ledger
	declined          int                   // slots without an effect
	floors            map[fsapi.UUID]uint64 // the receipt floor of the next candidate, by volume
	handles           map[fsapi.OpenHandle]openHandle
	nextHandle        fsapi.OpenHandle
	readers           int
	pinCount          int
	frontiers         Frontiers
	shown             atomic.Pointer[record.SelectedRef] // frontiers.Visible, for Shown
	used              atomic.Int64                       // visible.bytes and 1, for UsedBytes; 0 is unknown
	closed            bool
	replayed          bool // by ReplayGenesis: takes no write
	adopted           atomic.Pointer[record.Adoption]
}

// Adopt lets the successor of a restarted origin prove its stream for the slot that a
// names. The Verifier checks the frames themselves.
func (s *Store) Adopt(a *record.Adoption) { s.adopted.Store(a) }

// holds reports whether holder speaks for the durable frames of the origin of slot.
func (s *Store) holds(slot record.OrderedSlot, origin, holder record.Launch) bool {
	return s.adopted.Load().Holds(slot, origin, holder) ||
		slices.ContainsFunc(s.config.Adopted, func(a *record.Adoption) bool { return a.Holds(slot, origin, holder) })
}

// Observation pins one atomic visible closure cut. All planning, metadata,
// authorization and reads use these same images. Close ends the old-generation
// observation; publication cannot proceed while any observation is active.
type Observation struct {
	mu      sync.Mutex
	store   *Store
	version *version
	closed  bool
}

// VersionPin retains an old immutable version for an internal obligation. It
// grants no frontend observation or source-release authority.
type VersionPin struct {
	store   *Store
	version *version
	once    sync.Once
}
