package normalnode

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/nextview"
	"git.buetow.org/homelabfs/internal/replication/authz"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
	"golang.org/x/sys/unix"
)

// ReplicationConfig turns on the all-origin replication wiring (R11). The zero
// value is off: Start then builds no replication service and the node behaves
// exactly as before (docs/Direction.md item 3).
//
// AuthorityFile names the installed NormalAuthority (G-06). Owner decision of
// 2026-12-15, the default under Paul's standing rule ("always assume the
// default"; Replication-protocol.md, "Daemon wiring (R11)"): a node learns its
// authority only from this local file, written by an explicit installer. It
// never discovers one from peers, etcd or an allocation. An absent file means
// no installed authority: the node stays unready and serves nothing. A file
// that is present but unreadable, not canonical or for another cluster fails
// Start closed.
//
// Dependencies supplies this node's manifest coverage for each session. Nil
// means no role state is attached, and the node never becomes READY.
//
// Reads is A's read source (AttachReads). Nil builds no read server.
//
// Roles is the role state the node constructs per installed authority
// (AttachRoles: A's committed view, Machine, memory recipient and read
// server, and every node's origin). Nil, the default, builds none. It
// replaces Dependencies and Reads, which must then be nil.
//
// Carrier, nil by default, asks Start to build this lifetime's
// SessionCarrier as the role state's Carrier (task 435); it needs Roles.
//
// Delivery, nil by default, starts the async delivery daemon (R21: the R16
// sender and its catch-up loop) for one volume; it needs Enabled.
//
// Retention, nil by default, starts the retention GC of one stream the
// delivery loop holds (task 105, W3); it needs Delivery and Promises.
//
// Readiness, nil by default, turns on readiness gating (R22): the node then
// serves the installed closure only while its reported status is
// ServingReady, and A's Ready no longer waits for B. It needs Enabled. It
// also makes the first-start formation steps available (W1,
// Node.FormationAttest; they record but never report SERVING); without it
// they refuse and write nothing.
//
// Promises, nil by default, binds the durable promise floor (RC07, W1) to
// the Authorizer and completes each volume's startup floor before an
// authority is installed. It needs Enabled.
//
// Placement, nil by default, counts original frontend requests for the
// preferred-owner policy (task q15, W6; placement.go). It needs Enabled.
//
// SnapshotGate, false by default, gives A's closure the admission gate of the
// snapshot barrier (task 9b5, snapshot_gate.go). It needs Roles. Admission
// then stays closed after every install until AdmitSnapshots.
//
// Checkpoints, nil by default, starts the checkpoint producer (task fb5,
// checkpoint.go) on A; it needs Roles and SnapshotGate.
//
// Client, nil by default, builds the client path (task 9d5, client.go): this
// node takes writes and reads for A, and A plans and answers them. It needs
// Roles and a Carrier without Planner and Observe, which it supplies.
type ReplicationConfig struct {
	Enabled        bool
	OrderedReplica bool // take serving rights for ordered replica restart with a promise floor
	AuthorityFile  string
	Dependencies   Dependencies
	Reads          ReadSource
	Roles          *RoleConfig
	// phaseSlots is for a node without runs in a cluster whose A may have them: its journals get
	// copies of phase slots (Node.markPhaseSlots). Only tests set it: with Transactions every node has runs.
	phaseSlots   bool
	Carrier      *CarrierOptions
	Delivery     *DeliveryOptions
	Retention    *RetentionOptions
	Readiness    *ReadinessOptions
	Promises     *PromiseOptions
	Placement    *PlacementOptions
	SnapshotGate bool
	// PlanSnapshotRequests enables class 2 planning against the installed
	// single-volume authority on a gated producer.
	PlanSnapshotRequests bool
	Checkpoints          *CheckpointOptions
	Client               *ClientOptions
	Takeover             *TakeoverOptions
	// Restored lets this node install an authority that begins with a snapshot set, once etcd names it (restored.go). Nil refuses each one. It needs
	// Takeover and EtcdGate.
	Restored ActivationReader
	// Transactions, nil by default, lets A decide transactions (run_key.go). It needs Roles and Client with Retirement.
	Transactions *TransactionsOptions
	EtcdGate     bool // etcd_gate.go: closed until EtcdGate.Open. It needs Takeover, Promises and Client
}

// Dependencies reports this node's coverage for a session with peer: the
// selected and visible cuts, durable sources, unresolved grants, retained
// acceptances and every dependency it still misses. A nonempty Missing gates
// that session's READY (Replication-protocol.md:53-61).
type Dependencies interface {
	Coverage(peer record.Launch) (Coverage, error)
}

// Coverage is the content of one SessionManifest. Sets must be canonical
// (sorted, unique); the control codec refuses them otherwise.
type Coverage struct {
	Selected, Visible             *record.SelectedRef
	Sources                       []record.SourceCoverage
	Unresolved, Retained, Missing []record.NormalRef
}

// ErrNotReady reports that the node may not serve: no installed authority,
// the local launch is not admitted, or a dependency session is not READY.
var ErrNotReady = errors.New("normalnode: replication not READY")

// maxAuthorityBytes bounds the installed authority file.
const maxAuthorityBytes = 1 << 20

// Replication is one node lifetime's replication wiring: the normal-role
// authorizer, the installed authority and the session table that gates READY.
// Nothing serves through it until Ready returns nil.
type Replication struct {
	local   record.Launch
	deps    Dependencies
	auth    *authz.Authorizer
	ordered bool          // immutable, track the worker while excluding a replica
	asked   chan struct{} // somebody asked the service of transactions here (askedTransactions); one place

	// pinned is B's pin of its copy of A's stream as the catch-up last noted it, and pinRefused
	// the size of the new frame of that stream that the receiver refused last for it, 0 if it
	// took the last one (run_partner_pin.go).
	pinned     atomic.Pointer[PartnerPin]
	pinRefused atomic.Int64

	mu sync.Mutex
	// pinEnd is where a copy ended when this launch first found that it does not know what
	// was released of it (run_partner_pin.go, latched).
	pinEnd     map[record.OriginStream]uint64
	authority  *record.NormalAuthority
	hash       record.Hash
	sessions   map[fsapi.UUID]*session
	excluded   atomic.Pointer[restartLatch] // latched until installation, even on disconnect
	left       []record.Launch              // of a node that came back: its launches before the one of now
	checked    record.Hash                  // the authority this node's own disk passed the check for
	phaseSlots bool                         // the control directory says that the journals may hold phase slots (Node.markPhaseSlots)
	confirmed  map[fsapi.UUID]bool          // nodes that said so of theirs, under hash (unconfirmed)
	claims     map[fsapi.UUID]record.Launch // at A: the launches that have a right again behind a takeover, under hash (claimLocked)
	// earlier refuses an authority over data on this node's disk, whoever installs it.
	// Set before the first install, and only by takeJournal; or nil.
	earlier func(context.Context, record.NormalAuthority) error
	// before is Node.beforeInstall, or nil without a Node.
	before    func(context.Context, record.NormalAuthority) (done func(installed bool), err error)
	onClose   []func(record.UUID)
	onInstall []func()              // called after every change of the installed authority
	source    ReadSource            // A's read source (AttachReads), or nil
	reads     *sequencer.ReadServer // A's read server for authority, or nil
	roles     *roleState            // constructed role state (AttachRoles), or nil
	gate      *ReadinessGate        // R22 readiness gate (AttachReadiness), or nil
	// generation counts Install calls (task 255 review round 1): a readiness
	// report bound to one install (ReportReadinessAt) is refused after any
	// later install, the same authority included (ABA).
	generation uint64
	// serving is generation while its authority is installed, else 0. Whoever may not wait for mu
	// asks it (stillInstalled).
	serving       atomic.Uint64
	everInstalled bool                 // guarded by mu; an authority was installed in this process
	ended         map[record.Hash]bool // authorities before one whose recovery began to keep (mayKeep)
	snapshot      *snapshotGate        // the snapshot barrier's gate (SnapshotGate), or nil
	mesh          bool                 // sessions with every admitted node (joinMesh)
	pairReady     []record.Hash        // the authorities of this launch that PairWasReady knows of
	clients       bool                 // the client path runs (startClient)
	client        *Client              // that path, to ask A how far its view shows (heardPublished), or nil
	order         orderParts           // of the one order; nothing without runs (run_roles.go)
	// roomRefused is why this node's producer had no room for its last checkpoint, or nil
	// (archive_room.go).
	roomRefused atomic.Pointer[roomRefusal]
	retired     retiredState // what A's view gave up, for the status (client_retire.go)
	// wrongKey is the key that A's checkpoints do not fit, or nil (checkpointer.understands,
	// Node.wrongKeyFor).
	wrongKey atomic.Pointer[keyRefusal]
	closed   bool

	copies atomic.Pointer[record.Hash] // the authority under which this node only keeps copies (FollowSuccessor), or nil

	etcdGate *EtcdGate // P7's gate (startEtcdGate), or nil; set before the first install

	lease authorityLease // excludes a retention pass; taken before mu
}

// NewReplication returns the wiring for one local launch with no installed
// authority; everything is denied until Install.
func NewReplication(local record.Launch, deps Dependencies) (*Replication, error) {
	auth, err := authz.New(local)
	if err != nil {
		return nil, err
	}
	return &Replication{local: local, deps: deps, auth: auth, sessions: map[fsapi.UUID]*session{}, asked: make(chan struct{}, 1)}, nil
}

// Authorizer is the normal-role transport authorizer of this lifetime.
func (r *Replication) Authorizer() *authz.Authorizer { return r.auth }

// Install installs authority. Every session is closed first: sessions
// renegotiate under the new authority and never import readiness. With a
// readiness gate, any install other than the identical authority also
// forgets the closure statuses (forgetStatusLocked). A failed
// install (an authority the Authorizer refuses, or A's read source failing)
// leaves no authority installed anywhere: neither here nor in the
// Authorizer, whose expectations are cleared too. Only one that is refused for
// the data on the disk changes nothing (installChanging). A retention pass in progress
// is stopped first, and Install waits for it to end (authorityLease); calls
// that wait together install in any order.
func (r *Replication) Install(authority record.NormalAuthority) error {
	return r.install(context.Background(), authority)
}

// ownTry in a context says that the install is the node's own try, which waits at the door to the takeover
// steps under a mark of its own (C80).
type ownTry struct{}

// installOwn is Install for that try.
func (r *Replication) installOwn(ctx context.Context, authority record.NormalAuthority) error {
	return r.install(context.WithValue(ctx, ownTry{}, true), authority)
}

func (r *Replication) install(ctx context.Context, authority record.NormalAuthority) error {
	done, err := r.lease.change(ctx)
	if err != nil {
		return err
	}
	defer done()
	_, err = r.installChanging(ctx, authority)
	return err
}

// installChanging is Install inside a change of the authority lease, which the
// caller holds. It returns the generation it ran as: every call that gets the
// lock before ctx ends, failed or not, starts a new generation. Every way to an
// authority comes through here, a transition too, so with the client path the disk is
// asked here once more (6a), and in every node its stored answers to a takeover: the node of a new A may never have published itself, and
// would show an empty view beside the data. The look is before the lock, since it reads,
// and so before anything is touched: a refusal leaves the installed authority and its
// sessions as they are, like a request that never came.
//
// With runs that is not so (C1 of the review of 4d-4d). The roles of the installed
// authority go before the look and are fenced, for what they wrote behind it would be
// missing in what the new authority begins from (beginRuns). A refusal then leaves the node
// without any authority and without sessions, and says so. Only an install of the very
// authority that runs touches nothing, and so does one whose look is older than what was
// installed since, which is refused under the lock (E2; runLook.stillHoldsLocked).
func (r *Replication) installChanging(ctx context.Context, authority record.NormalAuthority) (uint64, error) {
	hash, err := record.NormalAuthorityHash(authority)
	if err != nil {
		return 0, err
	}
	var look runLook
	runs := r.roles != nil && r.roles.cfg.runs != nil
	if r.roles != nil {
		if err := nextview.CheckRuns(authority, runs); err != nil {
			return 0, err
		}
	}
	if runs {
		if look, err = r.beginRuns(ctx, authority, hash); err != nil {
			return 0, err
		}
	} else if r.earlier != nil {
		if err := r.earlier(ctx, authority); err != nil {
			return 0, err
		}
	}
	installed := false
	if r.before != nil {
		done, err := r.before(ctx, authority)
		if err != nil {
			return 0, err
		}
		defer func() { done(installed) }()
	}
	r.mu.Lock()
	err = r.mayInstallLocked(ctx, runs, look, hash)
	if err != nil {
		r.mu.Unlock()
		return 0, err
	}
	r.generation++
	generation := r.generation
	r.serving.Store(0) // first of all, see stillInstalled
	r.snapshot.installed(generation)
	dropped := r.dropAllLocked()
	hooks := r.hooksLocked()
	r.forgetStatusLocked(authority.Closure, hash) // R22: before the authority changes
	err = r.replaceLocked(authority, hash)
	installed = err == nil
	after := r.onInstall
	r.mu.Unlock()
	notify(hooks, dropped)
	for _, hook := range after {
		hook()
	}
	return generation, err
}

// mayInstallLocked is the last look of an install before it changes anything, under the
// lock. With runs the look at the disk must still hold (runLook.stillHoldsLocked); what the
// authority begins from is then handed to the roles.
func (r *Replication) mayInstallLocked(ctx context.Context, runs bool, look runLook, hash record.Hash) error {
	if r.closed {
		return fmt.Errorf("normalnode: replication closed")
	}
	if err := ctx.Err(); err != nil { // the lock was the last wait
		return err
	}
	if !runs {
		return nil
	}
	begins, err := look.stillHoldsLocked(r, hash)
	if err == nil && begins != nil {
		r.roles.begins = begins
		r.roles.succeeds(hash).uses(begins)
	}
	return err
}

// replaceLocked puts authority in the place of the installed one. If it fails, none is
// installed.
func (r *Replication) replaceLocked(authority record.NormalAuthority, hash record.Hash) error {
	r.authority, r.reads = nil, nil
	if r.hash != hash {
		r.confirmed, r.claims = nil, nil // what a node showed holds for one authority only
	}
	r.resetRolesLocked(hash) // the previous install's roles are released first
	var reads *sequencer.ReadServer
	var err error
	if r.roles != nil {
		err = r.roles.takeRights(authority, hash)
	}
	if err == nil {
		reads, err = r.newReadsLocked(authority) // before the Authorizer sees it
	}
	if err == nil {
		err = r.auth.Install(authority)
	}
	if err == nil && r.roles != nil {
		err = r.roles.joinOrder(context.Background(), authority, hash)
	}
	if err != nil {
		r.auth.Uninstall()
		r.resetRolesLocked(record.Hash{})
		return err
	}
	r.authority, r.hash, r.reads, r.everInstalled = &authority, hash, reads, true
	r.serving.Store(r.generation)
	return nil
}

// stillInstalled reports whether the authority of the install generation is installed. It takes
// no lock: an install holds mu while it waits for A's journal, and a receiver asks this under its
// own lock. A no is final for that generation. After a yes the next install may begin at once.
func (r *Replication) stillInstalled(generation uint64) bool {
	return generation != 0 && r.serving.Load() == generation
}

// onInstalled registers a hook that runs after every change of the installed
// authority, one that left none included, when the new state is visible.
func (r *Replication) onInstalled(hook func()) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.onInstall = append(slices.Clone(r.onInstall), hook)
}

// resetRolesLocked releases the role state of an earlier install, keeping
// A's closure only for the identical authority keep.
func (r *Replication) resetRolesLocked(keep record.Hash) {
	if r.roles != nil {
		r.roles.reset(keep)
	}
}

// ExpectIncarnation installs the expected incarnation of an origin in S
// after its reconciliation (authz.Authorizer.ExpectIncarnation).
func (r *Replication) ExpectIncarnation(l record.Launch) error {
	return r.auth.ExpectIncarnation(l)
}

// OnSessionClose registers a hook called with each closed session ID, for
// example sequencer.ReadServer.DropSession, so per-session state ends with
// its transport session.
func (r *Replication) OnSessionClose(hook func(record.UUID)) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.onClose = append(r.onClose, hook)
}

// Ready returns nil only when an authority is installed, the local launch is
// admitted by it, the installed closure is ServingReady when a readiness
// gate is attached (R22), and a READY session exists with every dependency:
// A for a node other than A, and B for A (its owner-origin memory partner)
// unless a readiness gate is attached or the client path runs (then
// OwnerOriginReady gates B).
func (r *Replication) Ready() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.readyLocked()
}

func (r *Replication) readyLocked() error {
	if r.closed || r.authority == nil || r.auth.Permitted(r.local) == 0 {
		return ErrNotReady
	}
	if err := r.servingReadyLocked(); err != nil {
		return err
	}
	for _, dep := range r.dependenciesLocked() {
		if !r.readyWithLocked(dep) {
			return fmt.Errorf("%w: no READY session with %s", ErrNotReady, dep.Node)
		}
	}
	return nil
}

// dependenciesLocked is the READY dependency set: this node's memory
// recipient. With a readiness gate A has none: remote O+A completions need
// no B (Cluster-and-ownership.md, "loss of B stops owner-origin
// completions"; Replication-protocol.md, "B can remain unavailable under its
// old binding"), and OwnerOriginReady gates B instead. The same holds with the
// client path, which takes no owner-origin work at all.
func (r *Replication) dependenciesLocked() []record.Launch {
	if r.local == r.authority.Sequencer && (r.gate != nil || r.clients) {
		return nil
	}
	return []record.Launch{r.memoryRecipientLocked()}
}

// memoryRecipientLocked is M for this node's own origin: A for O != A, and
// B for O = A (its owner-origin memory partner).
func (r *Replication) memoryRecipientLocked() record.Launch {
	if r.local == r.authority.Sequencer {
		return r.authority.OwnerPartner
	}
	return r.authority.Sequencer
}

func (r *Replication) readyWithLocked(peer record.Launch) bool {
	for _, s := range r.sessions {
		if s.peer == peer && s.ready {
			return true
		}
	}
	return false
}

// Close drops every session, releases the role state and refuses further
// use. It reports fsapi.Busy while A's released closure is still held (its
// view retains published claims): Node.Close then keeps the lifetime pinned,
// so the uncertain state is preserved for inspection. A later Close retries.
func (r *Replication) Close() error {
	r.mu.Lock()
	r.closed = true
	r.serving.Store(0)
	dropped := r.dropAllLocked()
	hooks := r.hooksLocked()
	r.reads = nil
	r.resetRolesLocked(record.Hash{})
	var err error
	if r.roles != nil {
		err = r.roles.heldErr()
	}
	r.mu.Unlock()
	notify(hooks, dropped)
	return err
}

func (r *Replication) dropAllLocked() []fsapi.UUID {
	ids := make([]fsapi.UUID, 0, len(r.sessions))
	for id := range r.sessions {
		r.auth.Drop(id)
		r.noteEndedLocked(id)
		ids = append(ids, id)
	}
	clear(r.sessions)
	return ids
}

func notify(hooks []func(record.UUID), ids []fsapi.UUID) {
	for _, id := range ids {
		for _, hook := range hooks {
			hook(id)
		}
	}
}

// LoadAuthorityFile reads the installed authority (G-06). It reports false
// with no error only when the file does not exist. The file must be private
// exactly as the cluster and daemon configuration files are
// (cluster.openPrivate, daemoncli.readJSON): opened without following a
// symlink or blocking, a regular file of mode exactly 0600, owned by the
// daemon's effective UID, singly linked and bounded, holding exactly the
// canonical encoding.
//
// It syncs the directory before it answers with an authority, and refuses if
// that fails: an installer that ended before its own sync left a name that a
// power cut can still take away, and then another authority could be installed
// beside what was done under this one. So the directory must be readable.
func LoadAuthorityFile(name string) (record.NormalAuthority, bool, error) {
	return loadAuthorityFile(name, syncDirectory)
}

func loadAuthorityFile(name string, syncDir func(string) error) (record.NormalAuthority, bool, error) {
	raw, ok, err := readPrivateFile(name)
	if err != nil || !ok {
		return record.NormalAuthority{}, false, err
	}
	a, err := record.DecodeNormalAuthority(raw)
	if err != nil {
		return record.NormalAuthority{}, false, fmt.Errorf("installed authority: %w", err)
	}
	if canonical, err := record.EncodeNormalAuthority(a); err != nil || !bytes.Equal(canonical, raw) {
		return record.NormalAuthority{}, false, fmt.Errorf("installed authority is not canonical")
	}
	if err := syncDir(filepath.Dir(name)); err != nil {
		return record.NormalAuthority{}, false, fmt.Errorf("installed authority is not durable: %w", err)
	}
	return a, true, nil
}

// readPrivateFile is what LoadAuthorityFile says of the file itself. False with no error is only a name that is not there.
func readPrivateFile(name string) ([]byte, bool, error) {
	fd, err := unix.Open(name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if errors.Is(err, os.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("installed authority: %w", err)
	}
	f := os.NewFile(uintptr(fd), name)
	defer func() { _ = f.Close() }()
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		return nil, false, err
	}
	if err := checkPrivate(st); err != nil {
		return nil, false, fmt.Errorf("%w: %s", err, name)
	}
	raw, err := io.ReadAll(io.LimitReader(f, maxAuthorityBytes+1))
	return raw, err == nil, err
}

// checkPrivate is the private-file rule of cluster.openPrivate: S_IFREG with
// mode exactly 0600 (no setuid, setgid or sticky bit), owner equal to the
// effective UID, one link, bounded size.
func checkPrivate(st unix.Stat_t) error {
	if err := checkPrivateUpTo(st, maxAuthorityBytes); err != nil {
		return fmt.Errorf("installed authority: %w", err)
	}
	return nil
}

func checkPrivateUpTo(st unix.Stat_t, most int64) error {
	if uint32(st.Mode) != unix.S_IFREG|0o600 || st.Uid != uint32(os.Geteuid()) || st.Nlink != 1 || st.Size > most {
		return fmt.Errorf("it must be a private, singly linked regular file of at most %d bytes, owned by the daemon UID", most)
	}
	return nil
}
