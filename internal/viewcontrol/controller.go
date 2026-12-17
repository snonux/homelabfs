// Package viewcontrol implements the explicit disposable local view controller.
// It supplies no normal publication or installed kernel/MM proof.
package viewcontrol

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"git.buetow.org/homelabfs/internal/controlledvalidation"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/guestbridge"
	"git.buetow.org/homelabfs/internal/journal/record"
	bolt "go.etcd.io/bbolt"
)

// EnrollmentVersion is the exact private controlled ledger/enrollment version.
const EnrollmentVersion = "homelabfs-private-viewcontrol/1"

const version = EnrollmentVersion

// Bounds are signed, finite, separate capacities. Reservations preown 128KiB of
// manifest/freeze/control bytes plus actual provider claim/result/source credit.
// Sources preown three complete snapshot copies before any capture starts, and
// must be at least MinSources(domains) (source_floor.go).
type Bounds struct {
	WorkBytes                                                  int64
	Tickets, ControlTickets, Reservations, Identities, Sources int
	SourceBytes                                                int64
	LedgerBytes                                                int
	// LiveFamilies bounds the view ticket families a session's guest holds
	// at once (the host keeps at most LiveFamilies + 1 rows) and turns on
	// live mode (task vv4, family_bound.go). 0 is legacy mode: the lifetime
	// bound MaxSessionFamilies. omitempty keeps every enrollment without it
	// byte-identical, so its signatures, enrollment hash, profile hash and
	// ledger stay valid.
	LiveFamilies int `json:",omitempty"`
}

// TicketFamily is one signed monotone ticket identity lane.
type TicketFamily struct{ Anchor, Nonce string }

// TicketFamilies separates resource-refusable acquisitions from preowned controls.
// It is aligned one-for-one with Enrollment.Domains.
type TicketFamilies struct{ Acquisition, Control TicketFamily }

// Enrollment pins every domain's signed local provider enrollment, source and
// baseline. Every enrolled host/guest signs this complete aggregate inventory.
type Enrollment struct {
	TicketFamilies    []TicketFamilies
	Version           string
	ID                fsapi.UUID
	Domains           []controlledvalidation.Enrollment
	PageSize          uint64
	Bounds            Bounds
	Baseline          record.FrameRef
	BaselineStateHash string
}

// Signatures contains one domain's signatures over the complete Enrollment.
type Signatures struct{ Host, Guest []byte }

// Authorization pins operator approval plus every participating endpoint.
type Authorization struct {
	Enrollment Enrollment
	Operator   []byte
	Domains    []Signatures
}

// Unadopted binds the universal old-epoch exclusion statement. Its verifier must
// obtain actual authenticated ACK provenance and the admitted running kernel's
// adoption-barrier evidence; this structure/list/hash supplies no such proof.
// OldFence is the acknowledging domain's own fence (DomainFence) during the
// recall, the value its guest mount reports, not any other domain's.
type Unadopted struct {
	Enrollment                     Enrollment
	Event, Acknowledgement, Ledger json.RawMessage
	Scope                          guestbridge.Context
	OldFence                       uint64
	Omitted                        []guestbridge.DirtyReservation
}

// Facts is the mandatory external installed/native/guest trust boundary. Each
// method must verify live evidence, never caller booleans or hash equality.
// CheckPhysical covers cache/PTE/TLB/pins/busy aliases and source obligations for
// the exact request and full retained ledger. CheckRecovery establishes actual
// reconstructed continuity or positive exclusion for ALL old physical rights.
// Verifiers must use already available authenticated observations, never wait
// for recall while holding controller/service resources or reenter the worker.
// The package deliberately supplies no runtime implementation.
type Facts interface {
	CheckEnrollment(context.Context, Enrollment) error
	Authorize(context.Context, guestbridge.Context, string, json.RawMessage) error
	CheckPhysical(context.Context, guestbridge.Context, string, json.RawMessage, json.RawMessage) error
	CheckRecovery(context.Context, Enrollment, json.RawMessage) error
	CheckUnadopted(context.Context, Unadopted) error
}

// Config constructs one controlled component; it does not activate any frontend.
// Providers must be authenticated real controlledvalidation providers over Service.
type Config struct {
	restartFile os.FileInfo
	Directory   string
	Initialize  bool
	// RestoreCurrentSources reconstructs only exact current source bytes, never historical cuts.
	RestoreCurrentSources bool
	Service               *fsservice.Service
	Providers             map[string]*controlledvalidation.Provider
	Operator              ed25519.PublicKey
	Authorization         Authorization
	Facts                 Facts
	Failpoint             func(string) error
	// Clock is the controller clock behind every in-memory bound (the
	// BLOCKED ACK bound, the stalled participant bound of
	// participant_fence.go) and the recall history; nil is time.Now. Only
	// models set it (the controlled runtime's recall workload model runs
	// the controller on its modelled time). It never touches the ledger.
	Clock func() time.Time
}

// Controller owns durable tickets, sources, reservations and physical recalls.
// mu is acquired with TryLock by ordinary admissions. An admitted execution owns
// it until completion, so no worker ever waits on recall holding execution locks.
type Controller struct {
	file                        os.FileInfo
	config                      Config
	db                          *bolt.DB
	mu                          sync.Mutex
	state                       ledger
	enrollmentHash, profileHash string
	closed                      atomic.Bool
	poisoned                    atomic.Bool
	sealed                      sync.Map
	// blockedACKs bounds repeated BLOCKED VIEW_ACK replies per session (see
	// BlockedACKBound); guarded by mu. now is a test clock, nil in production.
	blockedACKs map[string]blockedACK
	now         func() time.Time
	// history is the bounded in-memory recall history (recall_history.go,
	// task ce4); guarded by mu, never part of the protected ledger.
	history recallHistory
	// observed holds the observable digests of recently retained cuts
	// (observed_cuts.go, task e84); guarded by mu, never part of the
	// protected ledger.
	observed map[string]observedCut
	// fencedSessions mirrors the protected ledger's Fenced sessions for the
	// lock-free ingress gate in CheckRequest (participant_fence.go, task
	// 0a4); the locked paths read the ledger itself.
	fencedSessions sync.Map
	// phaseClock is the in-memory stall clock of the current recall phase
	// (participant_fence.go); guarded by mu, never part of the ledger.
	phaseClock phaseClock
	// lastSeen is when mu last noticed a new view-worker request of each
	// session (participant_fence.go absorbPulse); guarded by mu. pulses
	// counts those requests as they arrive, before the TryLock, and is
	// guarded by pulseMu alone; absorbed holds the count lastSeen reflects
	// (guarded by mu). Memory only.
	lastSeen map[string]time.Time
	pulseMu  sync.Mutex
	pulses   map[string]uint64
	absorbed map[string]uint64
	// allDomainMismatch is a test-only ablation that restores the pre-e84
	// all-domain expected-target recall (mismatch_scope.go), so replays can
	// count both behaviours; it is always false in production.
	allDomainMismatch bool
	// selfConflicts is a test-only ablation that restores the pre-vj4 rule
	// under which a CALL conflicts with its own context's observation leases
	// too (self_conflict.go), so replays can count both behaviours; it is
	// always false in production.
	selfConflicts bool
	// exits caches each session's exited processes in live mode
	// (family_retirement.go, task vv4); guarded by mu, never part of the
	// protected ledger. exitRead, when set, replaces the providers' exit
	// read: a test seam (exit read failures, decode counts), always nil in
	// production.
	exits    map[string]exitCache
	exitRead func(context.Context, guestbridge.Context, uint64) (map[string]bool, uint64, error)
	// stored describes every cut value committed in cutBucket (cut_store.go,
	// task c45), keyed by sourceKey; guarded by mu. save writes only the
	// cuts missing here and deletes the ones Sources lost.
	stored map[string]storedCut
	// lastSave is the timing of the last committed save (diagnostics only,
	// task c45, recall_history.go); guarded by mu.
	lastSave saveTiming
	// stateHashes counts the full State hashes the request paths computed
	// (stateHash, task g45): diagnostics read by tests, never by a decision.
	stateHashes atomic.Uint64
}

type ledger struct {
	Terminal                map[string]terminalScope `json:",omitempty"`
	UUIDs                   map[string]bool
	Revisions               map[string]uint64
	AckArchive              map[string]string
	Retirements             map[string]json.RawMessage
	Version, EnrollmentHash string
	// Sources are the retained cuts, keyed by sourceKey. Since task c45 they
	// are not part of the ledger value: each is stored once in cutBucket
	// (cut_store.go) and the value names it in Cuts.
	Sources map[string]fsservice.ControlledViewSource `json:"-"`
	// Cuts references every retained cut in the ledger value (cutRef). It is
	// derived from Sources by encodeLedger and read back by loadCuts; it is
	// nil in memory otherwise.
	Cuts         map[string]cutRef
	Tickets      map[string]ticketState
	Families     map[string]family
	Leases       map[string]leaseState
	Reservations map[string]reservationState
	Domains      map[string]domainState
	Recall       *recallState
	// Schema is LedgerSchema, or LedgerSchemaFenced once a session was
	// fenced (ValidLedgerSchema); Fences holds each domain's fence once it has
	// completed a recall (see DomainFence). Neither is optional: a ledger
	// without them is an older layout and is refused on reopen.
	Schema int
	Fences map[string]uint64
	// Identities is the number of ticket rows the ledger retains (unretired
	// tickets plus the tombstones of sealed sessions). It is charged when a
	// ticket is admitted and, since task q64, returned when VIEW_RETIRE
	// recycles a retired ticket (recycling.go), so Bounds.Identities bounds
	// the tickets alive at once, not every ticket a controller ever admits.
	Identities int
	Recovery   bool
	// LineageFences names the domain and fence of every lease lineage in
	// Revisions that this binary recorded, so compaction can recycle a
	// lineage's revision high-water once no lease of it remains and its
	// domain's fence moved past it (recycling.go). omitempty keeps a ledger
	// without such lineages byte-identical to the schema-2 layout before q64;
	// a Revisions entry without a LineageFences entry is never recycled.
	LineageFences map[string]lineageFence `json:",omitempty"`
	// Fenced names every session the controller fenced as a stalled recall
	// participant (participant_fence.go, task 0a4): it was dropped from its
	// recall and every later request of it is refused with
	// ErrSessionFenced. omitempty keeps a ledger without a fence
	// byte-identical to the schema-2 layout before 0a4. The first fence
	// moves Schema to LedgerSchemaFenced, which an older binary refuses on
	// reopen instead of serving the fenced session again. An operator
	// retirement (fenced_retirement.go, task fh4) keeps the row as a
	// tombstone, so the ledger stays at that schema for good.
	Fenced map[string]fencedSession `json:",omitempty"`
	// LastRetire names, per session, the family key of the session's latest
	// VIEW_RETIRE that protected a RETIRED floor (task vv4, protectRetirement).
	// The family retirement of a later step never drops that family, so its
	// receipt outlives the bridge's re-checks of the reply. Written only in
	// live mode; omitempty keeps a legacy ledger byte-identical.
	LastRetire map[string]string `json:",omitempty"`
}

// family is one ticket family's permanent counters: High is the highest
// admitted number and Floor the highest retired one; numbers are never
// reused, so in legacy mode a family is never deleted (live mode drops the
// families of exited processes, family_retirement.go). Scope names the
// owning session (terminalSnapshot needs it once the family's retired tickets are
// recycled) and Receipt the Retirements key of its latest VIEW_RETIRE, the
// only receipt the guest can still be waiting for (recycling.go). Both are
// omitempty: a family written before task q64 keeps its exact bytes until it
// is next used, and terminalSnapshot then still derives its owner from its
// tickets, which that binary never deleted.
type family struct {
	High, Floor uint64
	Scope       *guestbridge.Context `json:",omitempty"`
	Receipt     string               `json:",omitempty"`
	// Process is the guest process id (Credentials.Process) of the family's
	// credentials (task vv4), set by admitNew when it creates the row. Written
	// only in live mode; omitempty keeps a legacy row byte-identical.
	Process string `json:",omitempty"`
}

// lineageFence is where a lease lineage was minted: a lineage includes its
// domain's fence, which only grows, so once the domain's fence is past it no
// grant can mint that lineage again.
type lineageFence struct {
	Session string
	Fence   uint64
}
type ticketState struct {
	DeclinedGap                 *controlledvalidation.Earmark
	GapClosureReply             json.RawMessage
	ExpectedMismatch            bool
	PayloadHash                 string
	Scope                       guestbridge.Context
	Request                     guestbridge.Ticket
	Operation                   string
	Payload                     json.RawMessage
	Initial, Current, Cancelled json.RawMessage
}

// leaseState is one issued lease revision. ReleaseCredit/ReleaseTicket fund
// one holder's VIEW_RELEASE. Sharers counts the further holders: acquisition
// tickets that grantLease handed this same active lease (task q84). The guest
// acquires a separate guest lease object per observation, each with its own
// preowned release ticket, so a shared lease has 1+Sharers holders, each owns
// one reserved release credit, and only the last holder's release recalls
// (lease_holders.go). Targeted records that every holder's VIEW_ACQUIRE named
// an expected target: either the granted target, i.e. a guest observation of
// a view installed at exactly this cut, or (task xf4) an older cut granted
// here by advance, i.e. a cacheless guest view that adopts this cut and
// serves nothing under the lease until it has; none is a target:null
// discovery (task je4, observation_release.go). omitempty keeps
// an unshared, untargeted lease's ledger bytes identical to the layout
// before q84, so schema-2 ledgers open and replay unchanged; a ledger written
// before je4 has no Targeted lease, so every release there keeps its recall.
// Advance records that every holder's VIEW_ACQUIRE requested advance (task
// xf4, advance.go): each is an observation of a cacheless guest view whose
// next stale observation adopts the current cut by advance rather than by
// recall, so the last holder's release may skip the recall although the cut
// moved (observation_release.go). An Advance lease is always Targeted.
// omitempty keeps every ledger without such a lease byte-identical to the
// schema-2 layout before xf4; downgrading after advances is unsupported.
type leaseState struct {
	ReleaseTicket string
	ReleaseCredit bool
	Lease         guestbridge.ViewLease
	Active        bool
	Sharers       int  `json:",omitempty"`
	Targeted      bool `json:",omitempty"`
	Advance       bool `json:",omitempty"`
	// Process is the guest process of the lease's credentials (task vv4):
	// the lease names only their hash. Set by grantLease and carried to the
	// next revision by renewLease; sharers have the same credentials. Written
	// only in live mode; omitempty keeps a legacy lease row byte-identical.
	Process string `json:",omitempty"`
}
type reservationState struct {
	ClosureReply json.RawMessage
	ExclusionACK string
	TicketKey    string
	Reservation  guestbridge.DirtyReservation
	Status       string
	Recall       string
	Call         *guestbridge.Call
	Entry        json.RawMessage
}
type domainState struct {
	Domain   guestbridge.Capability
	Sequence uint64
}

// recallState is the one recall in progress. Domain is empty for an
// all-domain recall and names the single participating session for a
// domain-scoped READ recall (recall_scope.go, task 784). omitempty keeps an
// all-domain recall's ledger bytes, digests and replays identical to the
// layout before scoped recalls existed, so schema-2 ledgers stay readable.
type recallState struct {
	ID, Phase, Inventory, Closure string
	Domain                        string `json:",omitempty"`
	Events                        map[string]json.RawMessage
	Acks                          map[string]json.RawMessage
	Manifests                     map[string]json.RawMessage
}

var _ guestbridge.ViewProtocolProvider = (*Controller)(nil)
var _ guestbridge.Views = (*Controller)(nil)
var _ controlledvalidation.Admission = (*Controller)(nil)
var _ fsservice.ControlledAdmission = (*Controller)(nil)

// New verifies signed inventory and actual sealed source before opening an
// exclusive private durable ledger. Reopen requires full live continuity facts.
func New(ctx context.Context, c Config) (*Controller, error) {
	if c.Service == nil || nilValue(c.Facts) || !c.Service.ControlledViewsRequired() || len(c.Operator) != ed25519.PublicKeySize || !filepath.IsAbs(c.Directory) {
		return nil, fsapi.Invalid
	}
	raw, err := json.Marshal(c.Authorization.Enrollment)
	if err != nil {
		return nil, err
	}
	e := c.Authorization.Enrollment
	// A Sources bound below the floor would pass every signature and then
	// refuse non-read ops with NoSpace at run time; refuse it by name here.
	if err = CheckSourceFloor(e.Bounds, len(e.Domains)); err != nil {
		return nil, err
	}
	if e.Version != version || !e.ID.Valid() || e.PageSize != 4096 || len(e.Domains) < 1 || len(e.Domains) > 64 || len(e.Domains) != len(c.Authorization.Domains) || len(e.TicketFamilies) != len(e.Domains) || !ed25519.Verify(c.Operator, raw, c.Authorization.Operator) || !validBounds(e.Bounds, len(e.Domains)) {
		return nil, fsapi.Permission
	}
	seen := map[string]bool{}
	for i, d := range e.Domains {
		families := e.TicketFamilies[i]
		for _, id := range []string{families.Acquisition.Anchor, families.Acquisition.Nonce, families.Control.Anchor, families.Control.Nonce} {
			if _, err := fsapi.ParseUUID(id); err != nil {
				return nil, fsapi.Invalid
			}
		}
		if families.Acquisition == families.Control {
			return nil, fsapi.Permission
		}
		signatures := c.Authorization.Domains[i]
		p := c.Providers[d.Scope.Session]
		if p == nil || !p.UsesService(c.Service) || !equal(p.Enrollment(), d) || seen[d.Scope.Session] || !ed25519.Verify(d.HostKey, raw, signatures.Host) || !ed25519.Verify(d.GuestKey, raw, signatures.Guest) {
			return nil, fsapi.Permission
		}
		seen[d.Scope.Session] = true
		info, err := c.Service.ControlledJournalInfo(ctx, d.Profile)
		if err != nil {
			return nil, err
		}
		if info != d.Journal || d.Scope.OriginJournal != info.Incarnation.String() || d.Scope.Volume != info.Stream.Volume.String() || d.Scope.Generation != info.Stream.Generation.String() || d.Scope.Configuration != info.Stream.Configuration.String() || c.Service.FrontendInfo().Generation != d.ServingGeneration {
			return nil, fsapi.Permission
		}
	}
	if len(c.Providers) != len(e.Domains) {
		return nil, fsapi.Permission
	}
	if e.Bounds.WorkBytes < 3*int64(e.Bounds.LedgerBytes)+6*e.Bounds.SourceBytes+8*c.Service.ControlledViewMetadataBytes() {
		return nil, fsapi.NoSpace
	}
	if err = c.Facts.CheckEnrollment(ctx, e); err != nil {
		return nil, err
	}
	// Detach all caller-owned maps, slices, signatures and policy bytes.
	var copied Authorization
	authorizationBytes, _ := json.Marshal(c.Authorization)
	if err = json.Unmarshal(authorizationBytes, &copied); err != nil {
		return nil, err
	}
	c.Authorization = copied
	c.Operator = bytes.Clone(c.Operator)
	providers := map[string]*controlledvalidation.Provider{}
	for k, v := range c.Providers {
		providers[k] = v
	}
	c.Providers = providers
	if err = privateDirectory(c.Directory); err != nil {
		return nil, err
	}
	filename := filepath.Join(c.Directory, "viewcontrol-v1.db")
	if err = prepareFile(filename, c.Initialize); err != nil {
		return nil, err
	}
	var actualFile os.FileInfo
	db, err := bolt.Open(filename, 0600, &bolt.Options{Timeout: 100 * time.Millisecond, OpenFile: restartLedgerOpener(c.restartFile, &actualFile)})
	if err != nil {
		return nil, err
	}
	controller := &Controller{config: c, db: db, file: actualFile, now: c.Clock, enrollmentHash: hash(raw), profileHash: profileDigest(e)}
	ok := false
	defer func() {
		if !ok {
			_ = db.Close()
			controller.closed.Store(true)
		}
	}()
	if err = db.Update(controller.loadLedger); err != nil {
		return nil, err
	}
	source, err := controller.capture(ctx)
	if err != nil {
		return nil, err
	}
	if c.Initialize {
		if source.Through != e.Baseline || hash(source.State) != e.BaselineStateHash {
			return nil, fsapi.Stale
		}
	} else {
		for _, old := range controller.state.Sources {
			if old.Journal != source.Journal || old.Visibility != source.Visibility || old.Through.Position.Sequence > source.Through.Position.Sequence {
				return nil, fsapi.Stale
			}
		}
	}
	// Reopened JSON carries no live source seal. Only the exact current source,
	// recaptured by the real service worker above, can reconstruct correspondence.
	// Historical cuts remain unsupported rather than importing their hashes.
	if !c.Initialize && c.RestoreCurrentSources {
		for key, old := range controller.state.Sources {
			if !sameSource(old, source) {
				return nil, fsapi.Unavailable
			}
			controller.state.Sources[key] = source
		}
	}
	state, err := controller.rawState()
	if err != nil {
		return nil, err
	}
	if err = c.Facts.CheckRecovery(controller.factsContext(ctx), e, state); err != nil {
		return nil, err
	}
	if !c.Initialize && controller.state.Recall != nil {
		controller.state.Recall.Acks = map[string]json.RawMessage{}
	}
	if err = controller.validateLedger(); err != nil {
		return nil, err
	}
	// A fenced session stays refused across reopen (participant_fence.go).
	controller.loadFenced()
	if err = controller.remember(source); err != nil {
		return nil, err
	}
	if err = controller.save(); err != nil {
		return nil, err
	}
	if c.Initialize {
		if err = syncDirectory(c.Directory); err != nil {
			return nil, err
		}
	}
	for _, p := range c.Providers {
		if err = p.BindAdmission(controller); err != nil {
			return nil, err
		}
	}
	if err = c.Service.BindControlledAdmission(e.Domains[0].Profile, controller); err != nil {
		return nil, err
	}
	if !c.Initialize && c.RestoreCurrentSources {
		for session, scope := range controller.state.Terminal {
			controller.sealed.Store(session, scope.Seal)
		}
	}
	ok = true
	return controller, nil
}

// Close releases only the ledger lock. All rights/obligations remain durable.
func (c *Controller) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed.Load() {
		return nil
	}
	c.closed.Store(true)
	return c.db.Close()
}

// CheckEnrollment verifies exact tuple, immutable scope and live installed facts.
func (c *Controller) CheckEnrollment(ctx context.Context, scope guestbridge.Context, p guestbridge.Protocol) error {
	expected, ok := c.scopeProtocol(scope)
	if !ok || p != expected {
		return fsapi.Permission
	}
	return c.check(ctx, scope)
}

// CheckTarget verifies a retained sealed source against actual current service
// bytes, signed enrollment and exact scope. Historical source verification is
// deliberately fail-closed until its original source can be reverified.
func (c *Controller) CheckTarget(ctx context.Context, scope guestbridge.Context, target guestbridge.ViewTarget) error {
	if !c.mu.TryLock() {
		return fsapi.WouldBlock
	}
	defer c.mu.Unlock()
	if err := c.check(ctx, scope); err != nil {
		return err
	}
	if _, sealed := c.state.Terminal[scope.Session]; sealed {
		return fsapi.Permission
	}
	if c.isFenced(scope.Session) {
		return ErrSessionFenced
	}
	if target.Kind != "CONTROLLED_LOCAL" || target.Cut == nil {
		return fsapi.Permission
	}
	var source *fsservice.ControlledViewSource
	for key, stored := range c.state.Sources {
		if equal(target, c.heldTarget(scope, key, stored)) {
			copySource := stored
			source = &copySource
			break
		}
	}
	if source == nil {
		return fsapi.Stale
	}
	return c.config.Service.Controlled(ctx, c.config.Authorization.Enrollment.Domains[0].Profile, func(ctx context.Context, cut *fsservice.ControlledCut) error {
		if err := cut.VerifyViewReference(ctx, source.Through); err != nil {
			return err
		}
		current, err := cut.ViewSource(ctx, c.config.Authorization.Enrollment.Bounds.SourceBytes)
		if err != nil {
			return err
		}
		if current.Journal != source.Journal || current.Visibility != source.Visibility {
			return fsapi.Stale
		}
		if current.Through == source.Through && !sameSource(current, *source) {
			return fsapi.Stale
		}
		return nil
	})
}

// CheckRequest independently authorizes the actual original principal before
// any response, replay or state exposure, including control/non-view commands.
// A session fenced as a stalled recall participant gets ErrSessionFenced for
// every request (participant_fence.go); native commands are not refused.
func (c *Controller) CheckRequest(ctx context.Context, scope guestbridge.Context, op string, raw json.RawMessage) error {
	if err := c.terminalIngress(ctx, scope, op); err != nil {
		return err
	}
	if err := c.checkFenced(scope, op); err != nil {
		return err
	}
	if err := c.check(ctx, scope); err != nil {
		return err
	}
	if _, err := guestbridge.Canonical(raw); err != nil {
		return err
	}
	return c.config.Facts.Authorize(ctx, scope, op, bytes.Clone(raw))
}

// IsClosed reports a released ledger owner for exact same-ledger hook recovery.
// It supplies no physical fencing or endpoint continuity evidence.
func (c *Controller) IsClosed() bool { return c.closed.Load() }

func (c *Controller) check(ctx context.Context, scope guestbridge.Context) error {
	if c.closed.Load() || c.poisoned.Load() || c.provider(scope) == nil || c.config.Service.State() != fsservice.Serving {
		return fsapi.Permission
	}
	return c.config.Facts.CheckEnrollment(ctx, c.config.Authorization.Enrollment)
}

func (c *Controller) provider(scope guestbridge.Context) *controlledvalidation.Provider {
	for _, e := range c.config.Authorization.Enrollment.Domains {
		if e.Scope == scope {
			return c.config.Providers[scope.Session]
		}
	}
	return nil
}

// capture reads the current controlled source on the service worker. A full
// service queue refuses with fsapi.NoSpace (fsservice.Controlled), which is
// transient contention, not a fault.
func (c *Controller) capture(ctx context.Context) (fsservice.ControlledViewSource, error) {
	var source fsservice.ControlledViewSource
	if err := c.fail("view-capture"); err != nil {
		return source, err
	}
	err := c.config.Service.Controlled(ctx, c.config.Authorization.Enrollment.Domains[0].Profile, func(ctx context.Context, cut *fsservice.ControlledCut) error {
		var err error
		source, err = cut.ViewSource(ctx, c.config.Authorization.Enrollment.Bounds.SourceBytes)
		return err
	})
	return source, err
}

// target is source's view target for scope; it hashes source's real State
// bytes (stateHash).
func (c *Controller) target(scope guestbridge.Context, source fsservice.ControlledViewSource) guestbridge.ViewTarget {
	return c.targetHashed(scope, source, c.stateHash(source))
}

// targetHashed is target with source's state hash supplied. stateHash must
// be hash(source.State) of these very bytes: computed from them in the same
// call (stateHash), or the key under which they are retained (heldTarget).
func (c *Controller) targetHashed(scope guestbridge.Context, source fsservice.ControlledViewSource, stateHash string) guestbridge.ViewTarget {
	return guestbridge.ViewTarget{Kind: "CONTROLLED_LOCAL", Cut: &guestbridge.LocalViewCut{EnrollmentHash: c.enrollmentHash, ProfileHash: c.profileHash, ContextHash: digest(scope), JournalIncarnation: source.Journal.Incarnation.String(), JournalEpoch: source.Through.Position.Epoch, JournalPosition: source.Through.Position.Sequence, JournalHash: hex.EncodeToString(source.Through.SHA256[:]), StateHash: stateHash, VisibilityGeneration: source.Visibility.String()}}
}

// stateHash hashes source's real State bytes, counting the hash
// (stateHashes).
func (c *Controller) stateHash(source fsservice.ControlledViewSource) string {
	c.stateHashes.Add(1)
	return hash(source.State)
}

// remember retains a captured cut (deduplicated by sourceKey) within the
// Sources bound; admissions prune unpinned cuts first (source_pruning.go).
// A newly retained cut also has its observable digest remembered in memory
// (observe, task e84), so the expected-target mismatch scope compares peer
// lease cuts with the current cut without recomputing their digests.
func (c *Controller) remember(source fsservice.ControlledViewSource) error {
	return c.rememberKeyed(c.keyOf(source), source)
}

// rememberKeyed is remember with source's key supplied. key must be
// computed from source's own bytes in the same call (keyOf, or keyWith of a
// stateHash of source), never taken from elsewhere: it becomes the
// retained cut's key, which heldTarget trusts as hash(State).
func (c *Controller) rememberKeyed(key string, source fsservice.ControlledViewSource) error {
	if _, ok := c.state.Sources[key]; ok {
		return nil
	}
	if !c.keyFits(key) {
		return fsapi.NoSpace
	}
	c.state.Sources[key] = source
	c.observeHeld(key, source)
	return nil
}

// sourceFits reports, without side effects, whether remember can retain
// source: it is retained already or the Sources bound has room.
func (c *Controller) sourceFits(source fsservice.ControlledViewSource) bool {
	return c.keyFits(c.keyOf(source))
}

// keyFits is sourceFits for the cut whose key is key.
func (c *Controller) keyFits(key string) bool {
	_, ok := c.state.Sources[key]
	return ok || len(c.state.Sources) < c.config.Authorization.Enrollment.Bounds.Sources
}

// rawState is the protected ledger value of the live state: the retained
// cuts appear only as references (encodeLedger, cut_store.go).
func (c *Controller) rawState() (json.RawMessage, error) { return encodeLedger(c.state) }

// save protects the live state in one bbolt transaction: it writes every
// retained cut not stored yet, deletes every stored cut the state no longer
// retains and writes the ledger value that names exactly the retained cuts
// (cut_store.go, task c45). LedgerBytes bounds the value plus every retained
// cut's stored value. Any failure poisons the controller.
func (c *Controller) save() (result error) {
	defer func() {
		if result != nil {
			c.poisoned.Store(true)
		}
	}()
	encoding := time.Now()
	raw, err := c.rawState()
	if err != nil {
		return err
	}
	changes, err := c.pendingCuts(len(raw))
	if err != nil {
		return err
	}
	if changes.counted > c.config.Authorization.Enrollment.Bounds.LedgerBytes {
		return fsapi.NoSpace
	}
	updating, written := time.Now(), writeTime(c.db)
	if err = c.db.Update(func(tx *bolt.Tx) error {
		if err := c.apply(tx, changes); err != nil {
			return err
		}
		return tx.Bucket([]byte(version)).Put([]byte("state"), raw)
	}); err != nil {
		return err
	}
	c.lastSave = saveTiming{encode: updating.Sub(encoding), write: writeTime(c.db) - written, bytes: changes.written(len(raw))}
	c.committed(changes)
	return c.fail("state-protected")
}

// writeTime is db's total bbolt commit write time (pages, meta page and
// their fdatasyncs) so far.
func writeTime(db *bolt.DB) time.Duration {
	stats := db.Stats()
	return stats.TxStats.GetWriteTime()
}

func (c *Controller) fail(name string) error {
	if c.config.Failpoint != nil {
		return c.config.Failpoint(name)
	}
	return nil
}

// validBounds checks every signed capacity. Sources must lie in
// [MinSources(domains), MaxSources] (source_floor.go); the ledger preowns
// three complete copies of each source plus fixed per-reservation, ticket and
// identity bytes. In legacy mode the floor has no term for the family rows,
// although their number is bounded since task uv4: task 1x4 decided not to
// add it (family_bound.go), so families use the slack above this floor. In
// live mode (task vv4) LiveFamilies must be within [2, MaxLiveFamilies] and
// the floor gains LiveFamiliesLedgerBytes: the rows a session can hold and
// their terminal seal copies.
func validBounds(b Bounds, domains int) bool {
	floor := int64(b.Reservations*(128<<10)+int(b.SourceBytes)*b.Sources*3+(b.Tickets+b.ControlTickets)*(128<<10)+b.Identities*(32<<10)) + LiveFamiliesLedgerBytes(b, domains)
	return b.Tickets > 0 && b.Tickets <= 65536 && b.ControlTickets >= 4 && b.ControlTickets <= 16384 && b.Reservations > 0 && b.Reservations <= 64 && b.Identities >= b.Tickets+b.ControlTickets && b.Identities <= 65536 && CheckSourceFloor(b, domains) == nil && b.SourceBytes >= 4096 && b.SourceBytes <= 16<<20 && b.LedgerBytes <= 512<<20 && b.WorkBytes > 0 && b.WorkBytes <= 2<<30 && ValidLiveFamilies(b.LiveFamilies) && int64(b.LedgerBytes) >= floor
}

// profileDigest is the controller's profile hash of enrollment e (the
// ProfileHash of every LocalViewCut). Bounds.LiveFamilies is omitempty, so a
// legacy enrollment keeps the digest it had before task vv4.
func profileDigest(e Enrollment) string {
	return digest(struct {
		Domains  []controlledvalidation.Enrollment
		Bounds   Bounds
		Families []TicketFamilies
		PageSize uint64
	}{e.Domains, e.Bounds, e.TicketFamilies, e.PageSize})
}

func privateDirectory(path string) error {
	st, err := os.Lstat(path)
	if err != nil {
		return err
	}
	stat, ok := st.Sys().(*syscall.Stat_t)
	if !ok || !st.IsDir() || st.Mode().Perm() != 0700 || stat.Uid != uint32(os.Getuid()) {
		return fsapi.Permission
	}
	return nil
}

func prepareFile(filename string, initialize bool) error {
	st, err := os.Lstat(filename)
	if err == nil {
		stat, ok := st.Sys().(*syscall.Stat_t)
		if initialize || !ok || !st.Mode().IsRegular() || st.Mode().Perm() != 0600 || stat.Uid != uint32(os.Getuid()) || stat.Nlink != 1 {
			return fsapi.Permission
		}
		return nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if !initialize {
		return fsapi.Unavailable
	}
	entries, err := os.ReadDir(filepath.Dir(filename))
	if err != nil {
		return err
	}
	if len(entries) != 0 {
		return fsapi.Permission
	}
	f, err := os.OpenFile(filename, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	return f.Close()
}

func syncDirectory(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	err = f.Sync()
	closed := f.Close()
	if err != nil {
		return err
	}
	return closed
}

func hash(raw []byte) string { sum := sha256.Sum256(raw); return hex.EncodeToString(sum[:]) }

func digest(v any) string {
	raw, err := canonical(v)
	if err != nil {
		return ""
	}
	return hash(raw)
}

func canonical(v any) ([]byte, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var object any
	if err = decoder.Decode(&object); err != nil {
		return nil, err
	}
	var b bytes.Buffer
	encoder := json.NewEncoder(&b)
	encoder.SetEscapeHTML(false)
	if err = encoder.Encode(object); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(b.Bytes(), []byte{'\n'}), nil
}

func equal(a, b any) bool {
	x, e := canonical(a)
	y, f := canonical(b)
	return e == nil && f == nil && bytes.Equal(x, y)
}

func uuid() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	b[6] = (b[6] & 15) | 64
	b[8] = (b[8] & 63) | 128
	return fsapi.UUID(b).String(), nil
}

func nilValue(v any) bool {
	if v == nil {
		return true
	}
	r := reflect.ValueOf(v)
	switch r.Kind() {
	case reflect.Pointer, reflect.Map, reflect.Slice, reflect.Func, reflect.Chan, reflect.Interface:
		return r.IsNil()
	}
	return false
}

// loadLedger creates the initial ledger (Initialize) or decodes the protected
// one, with its retained cuts (loadCuts), inside New's bbolt update. An older
// layout, including every ledger written before the cut store (task c45), is
// refused here with fsapi.Permission, before any recovery work, rather than
// migrated: see LedgerSchema.
func (c *Controller) loadLedger(tx *bolt.Tx) error {
	b, err := tx.CreateBucketIfNotExists([]byte(version))
	if err != nil {
		return err
	}
	old := b.Get([]byte("state"))
	if old == nil {
		if !c.config.Initialize {
			return fsapi.Unavailable
		}
		if _, err = b.CreateBucket(cutBucket); err != nil {
			return err
		}
		c.stored = map[string]storedCut{}
		c.state = ledger{UUIDs: map[string]bool{}, Revisions: map[string]uint64{}, AckArchive: map[string]string{}, Retirements: map[string]json.RawMessage{}, Version: version, EnrollmentHash: c.enrollmentHash, Sources: map[string]fsservice.ControlledViewSource{}, Tickets: map[string]ticketState{}, Families: map[string]family{}, Leases: map[string]leaseState{}, Reservations: map[string]reservationState{}, Domains: map[string]domainState{}, Schema: LedgerSchema, Fences: map[string]uint64{}, LineageFences: map[string]lineageFence{}}
		return nil
	}
	if c.config.Initialize {
		return fsapi.Permission
	}
	if len(old) > c.config.Authorization.Enrollment.Bounds.LedgerBytes {
		return fsapi.NoSpace
	}
	if err = json.Unmarshal(old, &c.state); err != nil {
		return err
	}
	if c.state.Version != version || !ValidLedgerSchema(c.state.Schema, len(c.state.Fenced)) || c.state.EnrollmentHash != c.enrollmentHash {
		return fsapi.Permission
	}
	cuts, err := c.loadCuts(b.Bucket(cutBucket))
	if err != nil {
		return err
	}
	if len(old)+cuts > c.config.Authorization.Enrollment.Bounds.LedgerBytes {
		return fsapi.NoSpace
	}
	// A ledger written before task q64 has no lineage fences. An empty map
	// is omitted on save again, so this adds nothing to the ledger bytes.
	if c.state.LineageFences == nil {
		c.state.LineageFences = map[string]lineageFence{}
	}
	return nil
}

func sameSource(a, b fsservice.ControlledViewSource) bool {
	return a.Journal == b.Journal && a.Through == b.Through && a.Visibility == b.Visibility && a.Applied == b.Applied && bytes.Equal(a.State, b.State)
}

// validateLedger checks a ledger's rows against the signed bounds before it
// is served.
//
// In live mode (Bounds.LiveFamilies, task vv4) validLiveLedger adds the
// live checks, among them the rows per session against LiveFamilies + 1.
//
// In legacy mode it does not check the families of a session against
// MaxSessionFamilies (task uv4), on purpose. A ledger written before uv4 may
// hold more: the host did not count, and only the guest's own cap limited
// the rows.
// Refusing it here would end every domain of the volume for
// good, since no operation deletes a family row. Keeping it open costs
// nothing: admitNew gives such a session no further family, and the ledger
// was already within LedgerBytes when loadLedger read it.
func (c *Controller) validateLedger() error {
	s := c.state
	b := c.config.Authorization.Enrollment.Bounds
	if s.UUIDs == nil || len(s.UUIDs) > 2*b.Identities || s.Revisions == nil || len(s.Revisions) > b.Identities || s.Sources == nil || s.Tickets == nil || s.Families == nil || s.Leases == nil || s.Reservations == nil || s.Domains == nil || s.AckArchive == nil || s.Retirements == nil || len(s.Sources) > b.Sources || len(s.Tickets) > b.Identities || len(s.Reservations) > b.Reservations || len(s.Leases) > b.Identities || len(s.Domains) > len(c.config.Authorization.Enrollment.Domains) || len(s.AckArchive) > b.Identities*8 || s.Identities > b.Identities || !s.validRecycling() || !s.validFences() || !s.validFenced() || !c.validRetiredFences() {
		return fsapi.Stale
	}
	// heldStateHash (g45) relies on this key binding (also checked in
	// loadCuts) to reuse a held cut's key as its State hash; keep both checks.
	for key, source := range s.Sources {
		if key != digest(source.Through)+hash(source.State) || int64(len(source.State)) > b.SourceBytes {
			return fsapi.Stale
		}
	}
	ordinary, control := 0, 0
	for _, t := range s.Tickets {
		if c.retired(t) {
			continue
		}
		if controlTicket(t.Operation) {
			control++
		} else {
			ordinary++
		}
	}
	if ordinary > b.Tickets || control > b.ControlTickets {
		return fsapi.Stale
	}
	for key, t := range s.Tickets {
		k, f := ticketKeys(t.Scope, t.Request)
		if key != k || c.provider(t.Scope) == nil || s.Families[f].High < t.Request.Number {
			return fsapi.Stale
		}
	}
	for _, f := range s.Families {
		if f.Floor > f.High {
			return fsapi.Stale
		}
	}
	for key, l := range s.Leases {
		if key != l.Lease.ID || key != objectID(l.Lease) || c.provider(l.Lease.Scope) == nil || l.Sharers < 0 || l.Sharers > b.Identities || (l.Sharers > 0 && !l.ReleaseCredit) {
			return fsapi.Stale
		}
	}
	for key, r := range s.Reservations {
		if key != r.Reservation.ID || key != objectID(r.Reservation) || c.provider(r.Reservation.Scope) == nil {
			return fsapi.Stale
		}
	}
	return c.validLiveLedger()
}

// newUUID allocates a recall or reservation provenance UUID that no retained
// state uses. The set bounds them at 2*Identities; when it is full, the
// UUIDs nothing references any more are recycled first (pruneUUIDs, task
// f84), so the bound limits the UUIDs in use, not every UUID ever issued.
// A crash before the caller's save leaves the larger, still valid set.
func (c *Controller) newUUID() (string, error) {
	if len(c.state.UUIDs) >= 2*c.config.Authorization.Enrollment.Bounds.Identities {
		c.pruneUUIDs()
	}
	if len(c.state.UUIDs) >= 2*c.config.Authorization.Enrollment.Bounds.Identities {
		return "", fsapi.NoSpace
	}
	for range 128 {
		id, err := uuid()
		if err != nil {
			return "", err
		}
		if c.state.UUIDs[id] {
			continue
		}
		c.state.UUIDs[id] = true
		return id, nil
	}
	return "", fsapi.NoSpace
}

// scopeProtocol derives the exact tuple from the complete signed domain inventory.
func (c *Controller) scopeProtocol(scope guestbridge.Context) (guestbridge.Protocol, bool) {
	for _, domain := range c.config.Authorization.Enrollment.Domains {
		if domain.Scope == scope {
			if domain.Protocol != nil {
				return *domain.Protocol, true
			}
			return guestbridge.ViewProtocol(), true
		}
	}
	return guestbridge.Protocol{}, false
}
