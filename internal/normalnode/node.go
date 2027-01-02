// Package normalnode owns the durable normal-node startup ordering. It is
// separate from the disposable local validation CLI and grants no serving rights.
//
// The all-origin replication wiring (R11; Replication-protocol.md, "Daemon
// wiring (R11, first slice)") is off by default: only a Config whose
// Replication.Enabled is set builds the authorizer, loads the installed
// authority and gates serving behind session READY. The async delivery
// daemon (R21) runs only when Replication.Delivery is also set, the
// retention GC (W3) only when Replication.Retention is set too, and
// readiness gating (R22) only when Replication.Readiness is set. W1's
// first-start formation and transition observation need Readiness too, and
// the promise floor needs Replication.Promises; nil, the default, builds
// none of it.
package normalnode

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sync"
	"sync/atomic"
	"time"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/recovery/fence"
	"git.buetow.org/homelabfs/internal/recovery/promise"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
	"git.buetow.org/homelabfs/internal/secevent"
	"git.buetow.org/homelabfs/internal/transport"
)

// Config loads a validated registry before durable lifecycle admission. Transport
// Identity and Registry must be unset: Start supplies them from the held lifetime.
type Config struct {
	ControlDir string
	Node       fsapi.UUID
	Loader     cluster.Loader
	Transport  transport.Config
	// Inventory is required with Transport.VersionGate. The check runs
	// under node exclusion, before the first lifetime write.
	Inventory func(cluster fsapi.UUID) error
	// OrderLaunches requires a full history from the first lifetime (9d5).
	OrderLaunches bool
	// ReplicaOnlyBoot is the kernel boot ID on an ordered test deployment
	// that cannot enroll clients or publish a frontend in this lifetime. The
	// lab mount's NFS server is none: it ends with this process, holds nothing
	// for its clients and promises them no cache (LabMount).
	ReplicaOnlyBoot fsapi.UUID
	// Replication is the all-origin wiring (R11). Its zero value is off: no
	// replication service is built and startup is unchanged.
	Replication ReplicationConfig
	// Emergency is the emergency boot gate (EW1b C3). Nil, the default,
	// changes nothing. Set, Start calls it once the incarnation is fixed
	// and before any replication state or listener exists; an error
	// refuses the start. It needs a Normal endpoint.
	Emergency EmergencyGate
	// Launched, if set, is called once the incarnation is durable and before any replication
	// state or listener exists (task cl5-traces: the birth record of the journal, and the note
	// of the ends, which goes here). An error ends the start before the first frame.
	Launched func(context.Context, cluster.Identity) error
}

// EmergencyGate decides the boot of one lifetime from evidence it loads
// itself. Whatever it must persist is durable when it returns.
type EmergencyGate func(ctx context.Context, self cluster.Identity) (*EmergencyBoot, error)

// EmergencySessions pins or revokes a peer's sessions at the endpoint.
type EmergencySessions interface {
	Revoke(peer fsapi.UUID)
	ExpectIncarnation(peer, incarnation fsapi.UUID) error
}

// EmergencyBoot is a boot the gate did not refuse.
type EmergencyBoot struct {
	// Active: an emergency is active. This lifetime installs no normal
	// authority, at startup or later, so it is never READY and dials nobody.
	Active bool
	// Authorizer wraps the lifetime's normal Authorizer; the result is the
	// endpoint's Authorizer.
	Authorizer func(normal transport.Authorizer) (transport.Authorizer, error)
	// Install runs after the endpoint exists and before it listens.
	Install func(sessions EmergencySessions) error
	// Barred tells why the gate is not in normal mode now, or nil. It never waits. Needed
	// with ReplicationConfig.Takeover, whose session asks no Authorizer.
	Barred func() error
}

// ErrEmergencyActive refuses a normal authority while the emergency boot
// gate found an active emergency.
var ErrEmergencyActive = errors.New("normalnode: the emergency boot gate found an active emergency; no normal authority in this lifetime")

// Node holds exclusive incarnation admission until sockets and attached services
// have drained. Every fresh lifetime starts RECOVERING; this API exposes no gate
// that can turn transport reachability into workload serving authority.
type Node struct {
	mu          sync.Mutex // not held while anything closes (close)
	lifetime    *cluster.Lifetime
	endpoint    *transport.Endpoint
	repl        *Replication
	carrier     *SessionCarrier        // ReplicationConfig.Carrier, or nil
	delivery    *asyncDelivery         // ReplicationConfig.Delivery, or nil
	retention   *retentionGC           // ReplicationConfig.Retention (W3), or nil
	checkpoints *checkpointer          // ReplicationConfig.Checkpoints (fb5), or nil
	readiness   *ReadinessGate         // ReplicationConfig.Readiness, or nil
	formation   *formationStore        // with Readiness only (W1), or nil
	promises    *promise.Store         // ReplicationConfig.Promises (W1), or nil
	placement   *placementCounters     // ReplicationConfig.Placement (W6), or nil
	exchange    *placementExchange     // with Placement and Carrier (W6), or nil
	client      *Client                // ReplicationConfig.Client (9d5), or nil
	grants      promise.GrantReader    // the promise startup grant read, or nil
	takeover    *takeoverStart         // ReplicationConfig.Takeover (T6), or nil
	registry    *cluster.Registry      // of the start
	transitions []attachedTransition   // AttachTransition (W1), guarded by mu
	participant *TransitionParticipant // Node.TransitionParticipant (task 255), or nil
	services    []io.Closer
	catchUp     atomic.Pointer[CatchUp] // StartCatchUp (gb5), or nil
	copyUse     copyUse                 // guarded by mu, fixed until shutdown

	transactTrying atomic.Uint64 // the number that a rename or link of AdminTransaction asks for again and again, or 0
	transactStop   atomic.Uint64 // the number whose tries a cancel ends

	formationMu sync.Mutex // serializes the formation steps (W1)

	emergencyActive bool                 // EmergencyBoot.Active: no normal authority
	emergencyBarred func() error         // EmergencyBoot.Barred, or nil without the gate
	authorizer      transport.Authorizer // what the endpoint was built with

	issuedMu sync.Mutex                           // guards issued
	rightsMu sync.Mutex                           // guards rights
	rights   map[record.Hash][]*fence.Participant // per authority, for the life of this launch (rightsUnder)
	issued   map[record.Hash]*sequencer.Issued    // A's grants per authority (issuedUnder)

	installMu     sync.Mutex // serializes InstallAuthority
	authorityFile string
	restored      ActivationReader // ReplicationConfig.Restored, or nil
	journal       segment.Backend  // the journal root (takeJournal), or nil: no check for earlier data
	earlierMu     sync.Mutex       // guards earlier and whole; a transition looks without installMu
	earlier       earlierFinding
	// phaseLook lets the look for earlier data read the whole disk for phase slots, and
	// refuse this node's own chain if it holds one (lookAtEarlierData). markPhaseSlots sets
	// it on a node without runs whose control directory says that there may be one.
	phaseLook bool
	whole     wholePass     // guarded by earlierMu
	askTime   time.Duration // of one ask of a takeover step
	answered  answeredGates // without Takeover: the answers of an earlier launch with it
	closed    bool          // guarded by mu
	closeOnce sync.Once
	closeErr  error // written inside closeOnce
}

// An uncertain closer cannot safely release its local exclusion even if its
// caller drops the Node. Pin these exceptional lifetimes until process exit so
// an os.File finalizer cannot accidentally reopen incarnation admission.
var undrainedLifetimes = struct {
	sync.Mutex
	entries []*cluster.Lifetime
}{}

// Start loads admission, persists a fresh exclusive incarnation, then opens the
// configured listener. Any failure closes sockets before releasing the lifetime.
func Start(ctx context.Context, cfg Config) (*Node, error) {
	if cfg.Transport.Registry != nil || cfg.Transport.Identity != (cluster.Identity{}) {
		return nil, fmt.Errorf("normal startup supplies transport identity/registry")
	}
	registry, err := cluster.Load(ctx, cfg.Loader)
	if err != nil {
		return nil, err
	}
	if err := registry.CheckPeer(registry.Cluster(), cfg.Node, cfg.Transport.Local.Addr()); err != nil {
		return nil, err
	}
	lifetime, err := cfg.startLifetime(ctx, registry.Cluster())
	if err != nil {
		return nil, err
	}
	n := &Node{lifetime: lifetime, registry: registry, askTime: cfg.Transport.Timeout * 2 / 3}
	if cfg.Launched != nil {
		if err := cfg.Launched(ctx, lifetime.Identity()); err != nil {
			return nil, errors.Join(err, n.Close())
		}
	}
	var boot *EmergencyBoot
	if cfg.Emergency != nil {
		if boot, err = cfg.Emergency(ctx, lifetime.Identity()); err == nil && (boot == nil || boot.Authorizer == nil || boot.Install == nil || !cfg.Transport.Normal || boot.Barred == nil && cfg.Replication.Takeover != nil) {
			err = fmt.Errorf("the emergency boot gate needs a normal endpoint and a complete decision")
		}
		if err != nil {
			return nil, errors.Join(err, n.Close())
		}
		n.emergencyActive, n.emergencyBarred = boot.Active, boot.Barred
	}
	return n.startEndpoint(ctx, cfg, registry, boot)
}

func (cfg Config) startLifetime(ctx context.Context, id fsapi.UUID) (*cluster.Lifetime, error) {
	if cfg.Transport.VersionGate || cfg.Inventory != nil {
		// An endpoint with takeover sessions has no gate of its own (transport.New): its greeting compares the whole capability anyway.
		if cfg.Transport.VersionGate == cfg.Transport.Takeover || cfg.Inventory == nil || cfg.OrderLaunches || cfg.ReplicaOnlyBoot.Valid() || cfg.Emergency != nil {
			return nil, errors.New("version gate requires inventory and an ordinary lifetime, and has no gate of the sessions beside takeovers")
		}
		return cluster.StartChecked(ctx, cfg.ControlDir, id, cfg.Node, func() error { return cfg.Inventory(id) })
	}
	if cfg.ReplicaOnlyBoot.Valid() {
		r := cfg.Replication
		if !cfg.OrderLaunches || !r.Enabled || r.Readiness == nil || r.Client != nil && !r.Client.LabRestart || cfg.Emergency != nil {
			return nil, errors.New("replica-only boot requires ordered replication with readiness and no client (but a lab mount's) or emergency service")
		}
		return cluster.StartReplicaOnly(ctx, cfg.ControlDir, id, cfg.Node, cfg.ReplicaOnlyBoot)
	}
	if cfg.OrderLaunches {
		return cluster.StartOrdered(ctx, cfg.ControlDir, id, cfg.Node)
	}
	return cluster.Start(ctx, cfg.ControlDir, id, cfg.Node)
}

// startEndpoint opens replication and the listener under the held lifetime.
func (n *Node) startEndpoint(ctx context.Context, cfg Config, registry *cluster.Registry, boot *EmergencyBoot) (*Node, error) {
	var err error
	if err = n.startReplication(ctx, cfg.Replication, registry.Cluster(), cfg.ControlDir, cfg.OrderLaunches); err != nil {
		return nil, errors.Join(err, n.Close())
	}
	if n.repl != nil && cfg.Transport.SecurityEvents != nil {
		n.repl.auth.SetEventHook(othersFrames(cfg.Transport.SecurityEvents))
	}
	if n.readiness != nil { // W1 first-start formation; touches no file here
		n.formation = newFormationStore(cfg.ControlDir, registry.Cluster())
	}
	if err = n.normalAuthorizer(&cfg.Transport); err != nil {
		return nil, errors.Join(err, n.Close())
	}
	if boot != nil {
		if cfg.Transport.Authorizer, err = boot.Authorizer(cfg.Transport.Authorizer); err != nil {
			return nil, errors.Join(err, n.Close())
		}
	}
	n.authorizer = cfg.Transport.Authorizer
	cfg.Transport.Registry, cfg.Transport.Identity = registry, n.lifetime.Identity()
	n.endpoint, err = transport.New(cfg.Transport)
	if err != nil {
		return nil, errors.Join(err, n.Close())
	}
	if boot != nil {
		if err = boot.Install(n.endpoint); err != nil {
			return nil, errors.Join(err, n.Close())
		}
	}
	if err = n.endpoint.Listen(ctx); err != nil {
		return nil, errors.Join(err, n.Close())
	}
	return n, nil
}

// othersFrames passes what the Authorizer refused of others. That it keeps this node from
// sending something is no word about anybody else.
func othersFrames(h secevent.Hook) secevent.Hook {
	return func(e secevent.Event) {
		if transport.Direction(e.Direction) != transport.Outgoing {
			h(e)
		}
	}
}

// normalAuthorizer supplies a Normal Endpoint's Authorizer: this lifetime's
// normal-role Authorizer (endpointAuthorizer). Normal needs the all-origin
// wiring and no caller Authorizer; without Normal the caller's is kept.
func (n *Node) normalAuthorizer(t *transport.Config) error {
	switch {
	case !t.Normal:
		return nil
	case n.repl == nil || t.Authorizer != nil:
		return fmt.Errorf("a normal endpoint needs the all-origin wiring and takes its authorizer from it")
	}
	t.Authorizer = endpointAuthorizer{n.repl}
	return nil
}

// startReplication builds the replication wiring only when enabled, attaches
// the readiness gate (R22), binds the promise floor (W1) and starts the
// async delivery loop (R21) when configured, and installs the authority from
// the local installer file when one exists. With a promise floor, an
// authority whose startup floor is not ready is not installed: the node
// stays unready and InstallAuthority retries (fail closed).
func (n *Node) startReplication(ctx context.Context, c ReplicationConfig, clusterID fsapi.UUID, controlDir string, ordered bool) error {
	if !c.Enabled {
		if c.Roles != nil || c.Carrier != nil || c.Delivery != nil || c.Retention != nil || c.Readiness != nil || c.Promises != nil || c.Placement != nil || c.SnapshotGate || c.Checkpoints != nil || c.Client != nil || c.Takeover != nil || c.EtcdGate || c.Restored != nil || c.Transactions != nil {
			return fmt.Errorf("replication role state, carrier, delivery, retention, readiness, promises, placement, snapshot gate, checkpoints, client path, takeover or transactions start without the all-origin wiring enabled")
		}
		return nil
	}
	id := n.lifetime.Identity()
	r, err := NewReplication(record.Launch{Node: id.Node, Incarnation: id.Incarnation}, c.Dependencies)
	if err != nil {
		return err
	}
	r.ordered = ordered || c.OrderedReplica
	n.repl = r
	n.services = append(n.services, r)
	if err := n.startPlacement(c.Placement); err != nil {
		return err
	}
	if err := n.startReadiness(c.Readiness); err != nil {
		return err
	}
	if err := n.startPromises(ctx, controlDir, clusterID, c.Promises); err != nil {
		return err
	}
	if err := n.startTakeover(ctx, controlDir, clusterID, c.Takeover, c.AuthorityFile); err != nil {
		return err
	}
	if err := n.startEtcdGate(c); err != nil {
		return err
	}
	if c.AuthorityFile == "" {
		return fmt.Errorf("replication enabled without an authority file")
	}
	n.authorityFile = c.AuthorityFile
	if n.restored = c.Restored; n.restored != nil && (c.Takeover == nil || !c.EtcdGate || c.Roles == nil) {
		return errors.New("normalnode: an authority that begins with a snapshot set needs the roles, takeovers and the etcd gate")
	}
	n.answered.controlDir, r.before = controlDir, n.beforeInstall
	if err := n.takeJournal(c); err != nil {
		return err
	}
	if c, err = n.startTransactions(ctx, controlDir, c); err != nil {
		return err
	}
	if c, err = n.prepareClient(c); err != nil {
		return err
	}
	if c, err = n.startCarrier(c); err != nil {
		return err
	}
	n.startClient()
	if c.OrderedReplica && (n.promises == nil || c.Readiness == nil || c.Client != nil && !c.Client.LabRestart || c.Takeover != nil || c.Delivery != nil) {
		return errors.New("normalnode: ordered installation needs replica-only roles or the restart of a lab mount, readiness and promises")
	}
	if (n.takeover != nil || c.OrderedReplica) && c.Roles != nil {
		roles := *c.Roles
		roles.rights, roles.successors = n.rightsUnder, n.takeover != nil
		c.Roles = &roles
	}
	if err := attachConfigured(r, c); err != nil {
		return err
	}
	if r.roles != nil && n.takeover != nil && n.takeover.successors != nil {
		r.roles.restoredBase = n.takeover.successors.base
	}
	if c.SnapshotGate {
		if c.Roles == nil {
			return fmt.Errorf("the snapshot gate needs role state")
		}
		r.attachSnapshotGate(n.carrier, n.promises)
	}
	if err := n.startDelivery(c.Delivery); err != nil {
		return err
	}
	if err := n.startRetention(c); err != nil {
		return err
	}
	if err := n.startCheckpoints(c); err != nil {
		return err
	}
	if c.PlanSnapshotRequests {
		n.services = append(n.services, startHolderWatch(r))
	} else if c.ownSlotUnwatched() {
		n.services = append(n.services, startOwnSlotWatch(r, time.Now, slotHolderWait/10))
	}
	n.startPlacementExchange()
	if err := n.markPhaseSlots(ctx, c); err != nil {
		return err
	}
	if n.emergencyActive {
		return nil // no normal authority in an active emergency: unready
	}
	return n.installAtStart(ctx, clusterID)
}

// markPhaseSlots notes in the control directory that this node's journals may hold phase
// slots, if they may from now on, and says so to A (earlierRule). It comes before the first
// install of this launch, and without an installed authority no frame of a chain is written
// here. A node without runs over such a directory, marked now or by an earlier launch, looks
// for phase slots in the whole disk and takes no authority if it finds one. One that has no
// look takes none at all: it could go on over a chain that it cannot read.
func (n *Node) markPhaseSlots(ctx context.Context, c ReplicationConfig) error {
	runs := c.Roles != nil && c.Roles.runs != nil
	if runs || c.phaseSlots {
		if err := n.lifetime.MarkPhaseSlots(ctx); err != nil {
			return err
		}
	}
	if !n.lifetime.PhaseSlots() {
		return nil
	}
	n.repl.mu.Lock()
	n.repl.phaseSlots = true
	n.repl.mu.Unlock()
	n.phaseLook = !runs
	if n.phaseLook && n.journal == nil {
		n.repl.earlier = func(context.Context, record.NormalAuthority) error { return errNoPhaseLook }
	}
	return nil
}

// installAtStart installs the authority file, if there is one and nothing holds
// it back. A node that is held back starts unready, and InstallAuthority tries
// again.
func (n *Node) installAtStart(ctx context.Context, clusterID fsapi.UUID) error {
	authority, ok, err := LoadAuthorityFile(n.authorityFile)
	switch {
	case err != nil:
		return err
	case !ok:
		return nil // not installed: unready, serves nothing
	case authority.Cluster != clusterID:
		return fmt.Errorf("installed authority names another cluster")
	case n.heldRestored(ctx, authority) != nil:
		return nil // unready, serves nothing; InstallAuthority reports why
	case n.takeover != nil:
		if held, err := n.installOrHold(ctx, authority); !held && ctx.Err() == nil {
			return err
		} // a stop fails no start: the caller sees it at ctx
		return nil // the node runs on without it (Held)
	case n.refuseStoppedGates(ctx, authority) != nil, n.refuseEarlierData(ctx, authority) != nil:
		return nil // unready, serves nothing; InstallAuthority reports why
	case n.promiseStartup(ctx, authority) != nil:
		return nil // promise floor not ready: unready, serves nothing
	}
	// The install looks at the disk once more. What only that look meets, a read error,
	// holds the node back as the first look does.
	if err := n.repl.install(ctx, authority); ctx.Err() == nil && !errors.Is(err, ErrEarlierData) && !errors.Is(err, ErrStoppedGates) {
		return err
	}
	return nil
}

// startCarrier builds the SessionCarrier when c.Carrier asks for one and
// makes it the role state's Carrier. It needs role state without a carrier
// of its own. The carrier is closed before the Replication.
func (n *Node) startCarrier(c ReplicationConfig) (ReplicationConfig, error) {
	if err := c.checkOrderedPlanner(); err != nil {
		return c, err
	}
	if err := c.checkSnapshotPlanner(); err != nil {
		return c, err
	}
	if c.Carrier == nil {
		return c, nil
	}
	if c.Roles == nil || c.Roles.Carrier != nil {
		return c, fmt.Errorf("a session carrier needs role state without a carrier")
	}
	cfg := CarrierConfig{Replication: n.repl, Planner: c.Carrier.Planner, Observe: c.Carrier.Observe}
	if c.PlanSnapshotRequests {
		cfg.Planner = n.repl.planSnapshotRequest
	}
	if c.Roles.runs != nil {
		cfg.Order = n.repl.order.end.Load
	}
	carrier, err := NewSessionCarrier(cfg)
	if err != nil {
		return c, err
	}
	n.carrier = carrier
	n.services = append(n.services, carrier)
	roles := *c.Roles
	roles.Carrier = carrier
	if c.PlanSnapshotRequests {
		roles.exactWrites, roles.snapshotRequests = newDiskRoom(c.Checkpoints.Space, roles.Limits), true
		carrier.limit = slotHolderWait // as on the client path: a send may hold A's stream lock
	} else if c.Roles.OrderedRequestSpace != nil {
		roles.exactWrites = newDiskRoom(c.Roles.OrderedRequestSpace, roles.Limits)
	}
	c.Roles = &roles
	return c, nil
}

// attachConfigured attaches the configured role state or read source.
func attachConfigured(r *Replication, c ReplicationConfig) error {
	switch {
	case c.Roles != nil && (c.Dependencies != nil || c.Reads != nil):
		return fmt.Errorf("replication role state replaces dependencies and reads")
	case c.Roles != nil:
		roles := *c.Roles
		if c.Checkpoints != nil && c.Checkpoints.FromCatchUp || c.SnapshotGate && c.Client != nil && c.Client.Checkpoints != nil {
			if _, err := sharedJournals(c); err != nil {
				return err
			}
			roles.reserveSnapshots = true
		}
		return r.AttachRoles(roles)
	case c.Reads != nil:
		return r.AttachReads(c.Reads)
	}
	return nil
}

// Replication returns the replication wiring, or nil when it is off.
func (n *Node) Replication() *Replication { return n.repl }

// Transport exposes the authenticated transport while this Node remains open.
func (n *Node) Transport() *transport.Endpoint { return n.endpoint }

// Attach retains a service until node shutdown. Only services constructed from
// this node's lifetime may be attached. Shutdown closes transport first, then
// attached services in reverse order, and releases local exclusivity last.
func (n *Node) Attach(service io.Closer) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.closed || service == nil {
		return fmt.Errorf("closed node or absent service")
	}
	n.services = append(n.services, service)
	return nil
}

// Close drains sockets and services before releasing the durable lifetime.
// Any service close failure retains exclusivity until process exit/inspection;
// retry does not release admission after an uncertain drain.
// Every call waits for the end of the first one and returns its result. So a
// service must not call it from its own Close: that waits for itself for ever.
// And if a service panics in its Close and the caller recovers, there is no
// result: later calls return nil, although the lifetime is still held.
func (n *Node) Close() error {
	n.closeOnce.Do(func() { n.closeErr = n.close() })
	return n.closeErr
}

// close is the one run of Close. The takeover steps end first; beside one that does not, nothing
// is closed at all (EndSteps). A service waits for its goroutines when it
// closes, and they may ask the node something first (the driver of a snapshot
// barrier does: SnapshotCurrent), so mu is not held here while anything closes.
func (n *Node) close() error {
	if err := n.EndSteps(); err != nil {
		undrainedLifetimes.Lock()
		defer undrainedLifetimes.Unlock()
		undrainedLifetimes.entries = append(undrainedLifetimes.entries, n.lifetime)
		return err
	}
	n.mu.Lock()
	n.closed = true // Attach adds nothing from here on
	services := n.services
	n.mu.Unlock()
	switch { // needs the sessions, which the endpoint closes
	case n.endpoint == nil:
	case n.client != nil:
		n.client.drain()
	case n.repl != nil && n.repl.resumes(): // the snapshot planner
		idle := make(chan struct{})
		close(idle)
		n.repl.drainOrigin(idle)
	}
	if catchUp := n.catchUp.Load(); catchUp != nil && n.endpoint != nil {
		catchUp.handOver()
	}
	var err error
	if n.endpoint != nil {
		err = n.endpoint.Close()
	}
	for i := len(services) - 1; i >= 0; i-- {
		err = errors.Join(err, services[i].Close())
	}
	if err != nil {
		undrainedLifetimes.Lock()
		undrainedLifetimes.entries = append(undrainedLifetimes.entries, n.lifetime)
		undrainedLifetimes.Unlock()
		return err
	}
	return n.lifetime.Close()
}
