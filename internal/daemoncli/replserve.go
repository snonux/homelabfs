package daemoncli

import (
	"context"
	"crypto/rand"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/netip"
	"os"
	"path/filepath"
	"sync"
	"time"

	"git.buetow.org/homelabfs/internal/admission"
	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/emergency/hostreg"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/recovery/promise"
	"git.buetow.org/homelabfs/internal/snapshot/barrier"
	"git.buetow.org/homelabfs/internal/storage"
	"git.buetow.org/homelabfs/internal/transport"
	"git.buetow.org/homelabfs/internal/vfs"
)

// The replication serve path (task 435, R11, off by default;
// Replication-protocol.md, "Daemon serve path (R11)"). Only
// "replication-serve" with all_origin set constructs it: the static cluster
// registry, a Normal transport Endpoint, the role state, the SessionCarrier
// and the accept and dial loops that call OpenSocket. It mounts nothing,
// publishes nothing and never opens the disposable local volume; serve,
// mount and the controlled runtime still refuse all_origin.

// serveOptions are the serve path's fixed resources. Owner defaults of
// 2026-12-15 (standing rule; no calibrated profile exists): a 30 s transport
// timeout, which is also how long an idle normal session lives (no PING on
// 3.0, except with all_origin_nfs_lab), a 1 s dial tick, which redials a closed session, and a failed
// dial's backoff doubling from the tick up to 30 s (review round 1).
// etcdTimeout (task 155) is the grant client's dial and request timeout.
// restart is the --restart flag (task 355, w1restart.go), off by default.
type serveOptions struct {
	timeout, tick, maxBackoff, etcdTimeout time.Duration
	restart                                bool
	// versionGate checks an existing normal unit at start and each session.
	versionGate bool
	configFile  string // for that check: it may lie in the control directory
	// orderLaunches enables local restart ordering from the first launch.
	// restartPort selects the separate recovery listener on ordered launches.
	formationDir       string // explicit first-start exchange only
	orderLaunches      bool
	restartPort        int
	orderedRequests    bool                        // internal requests on fresh unmounted test replicas only
	orderedReadReplies chan<- record.NormalControl // optional test observer on the unmounted successor
	orderedPublished   bool                        // in-process successor of one ordered test origin
	activations        normalnode.ActivationReader // in-process coordination fixture only
	// Test substitute for the kernel boot ID on ordered launches only.
	replicaBoot func() string
	// etcdWatch is the pause between two rounds of the etcd watch
	// (all_origin_etcd_watch); the spec's calls per minute follow from it.
	etcdWatch time.Duration
	// guard is the launch-guard source of the emergency boot gate. No
	// configuration sets it: the daemon has none until the broker store
	// exists (C4), so outside tests every gated boot refuses at the guard.
	guard hostreg.GuardReader
	// capture builds the snapshot barrier's capturer of one install in place of
	// the node's checkpoint producer (all_origin_snapshot_checkpoints). Only tests
	// set it.
	capture func(r *normalnode.Replication, generation uint64) barrier.Capturer
	// trackSnapshotPins records local signs of a lost snapshot book. Only
	// tests enable it. It supplies neither a lease nor a survey of other nodes.
	trackSnapshotPins bool
	// assemble completes the replication wiring right before the node starts.
	// No configuration sets it. It stands in for other journals and copies, a
	// REQUEST planner and a trust delegate than those of
	// all_origin_snapshot_checkpoints.
	assemble func(c Config, journal *vfs.OS, r *normalnode.ReplicationConfig)
	// grants replaces the etcd grant client and journals the size limits of
	// the journals with all_origin_retention. Only tests set them.
	grants   promise.GrantReader
	journals segment.OriginLimits
	// retention supplies the lease holder that all_origin_retention needs to
	// trim anything. No configuration sets it: nobody surveys what the frames
	// are still needed for, so outside tests the daemon keeps them all, unless it has
	// all_origin_transactions (withTrim).
	retention *normalnode.CatchUpRetention
	// trimPause takes the place of the constant of that name (transactions.go). Only tests set it.
	trimPause time.Duration
	// checkpoints changes the producer of all_origin_checkpoints. Only tests set
	// it.
	checkpoints func(*normalnode.ClientCheckpoints)
	// snapshotCheckpoints changes the producer of all_origin_snapshot_checkpoints.
	// Only tests set it.
	snapshotCheckpoints func(*normalnode.CheckpointOptions)
	// wrapJournals puts something between the roles and their journals. Only tests set it.
	wrapJournals func(normalnode.Journals) normalnode.Journals
	// bulk takes the place of dial, which opens a bulk connection to peer. Only tests set it.
	bulk func(ctx context.Context, peer fsapi.UUID, dial normalnode.BulkDialer) (*transport.Conn, error)
	// network is put around the network of the replication. Only tests set it.
	network func(c Config, below transport.Network) transport.Network
	// endSteps takes the place of the node's EndSteps. Only tests set it.
	endSteps func(*normalnode.Node) error
	// unfinishedTakeover lets takeover-start begin an attempt, which this version cannot finish. No configuration, flag or
	// environment sets it, only tests.
	unfinishedTakeover bool
	takeoverSeams      takeoverSeams // where a test ends the controller of a takeover; only tests set one
}

var defaultServeOptions = serveOptions{timeout: 30 * time.Second, tick: time.Second, maxBackoff: 30 * time.Second, etcdTimeout: 5 * time.Second, etcdWatch: 10 * time.Second}

// serveStoreLimits are the storage defaults a zero storage.Config selects.
var serveStoreLimits = storage.Limits{Objects: 4096, Entries: 16384, Operations: 16384, Pins: 4096, FileBytes: 16 << 20}

// serveViewLimits bound A's committed view over the empty baseline.
var serveViewLimits = logicalview.Limits{MaxSnapshotBytes: 64 << 10, MaxClaimBytes: 64 << 10, Versions: 64, Claims: 64, Handles: 256, Readers: 8, Dependencies: 64, Identities: 128}

type replicationServe struct {
	node     *normalnode.Node
	registry *cluster.Registry
	cluster  *cluster.Once // the file behind registry
	port     uint16
	journal  *vfs.OS
	// controlDir is set once the journal root is open: a clean stop notes the journals' ends there.
	controlDir       string
	store            *vfs.OS  // a checkpoint producer's: the journal root again, or nil
	inUse            *os.File // holds the journal's directory against a start with trim
	log              *slog.Logger
	tookJournals     bool // only the dial loop
	opts             serveOptions
	roles            *normalnode.RoleConfig // the role state handed to Start
	unused           fsapi.UUID             // the journal ID that continueJournal replaced, or zero
	grants           *coord.Client          // all_origin_etcd grant client, or nil
	reopening        *reopeningGrants       // in its place with all_origin_takeover, or nil
	formation        *firstFormation
	recoveryEndpoint *transport.Endpoint
	admin            *adminService       // all_origin_admin socket, or nil
	snapshot         *snapshotServe      // all_origin_snapshot_holder, or nil; the node closes it
	catchUp          *normalnode.CatchUp // all_origin_retention, or nil; the node closes it
	returned         chan struct{}       // of a node C that comes back on a volume that goes on: closed once it is
	watch            *etcdWatch          // all_origin_etcd_watch, or nil
	etcdGate         *etcdGate           // all_origin_etcd_gate, or nil
	lab              *labNFS             // all_origin_nfs_lab, or nil
	takeover         *takeoverControl    // all_origin_takeover, or nil
	takeoverLogs     takeoverLogs        // takeover for the facts of the node, once it is whole
	fence            *takeoverFence      // all_origin_takeover_fence_dir, or nil
	// emergency is the read-only registry of all_origin_emergency_control
	// and boot the decision of all_origin_emergency_boot_gate (nil without
	// their keys). The registry is opened before the node starts.
	emergency *hostreg.Installed
	boot      *hostreg.Boot
	ready     bool              // dial loop only
	backoff   dialBackoff       // dial loop only
	ledger    ledgerLog         // dial loop only
	faults    *faultLog         // what report logs
	network   transport.Network // of the replication and of --ordered-restart
	security  *securityLog      // what the transport and the takeover sessions refuse; nil without all_origin_takeover and all_origin_security_log
	takeovers bool              // all_origin_takeover
}

// runReplicationServe is "replication-serve --config FILE": it runs the
// serve path until ctx is canceled.
func runReplicationServe(ctx context.Context, args []string, stderr io.Writer) error {
	f := flag.NewFlagSet("replication-serve", flag.ContinueOnError)
	f.SetOutput(stderr)
	config := f.String("config", "", "private version 1 JSON configuration file with all_origin, all_origin_cluster and all_origin_port set")
	versionGate := f.Bool("version-gate", false, "require a compatible existing normal control tree and exact session versions")
	formation := f.String("ordered-formation-dir", "", "private, empty exchange directory named by a fresh formation UUID (first launch only)")
	restartPort := f.Int("ordered-restart-port", 0, "enable ordered replica recovery on a separate port from first launch")
	restart := f.Bool("restart", false, "run one restart driver pass at start (needs all_origin_readiness; off by default)")
	if err := f.Parse(args); err != nil {
		return err
	}
	if *config == "" || f.NArg() != 0 {
		return fmt.Errorf("replication-serve requires --config FILE and no positional arguments")
	}
	c, err := withSockets(loadConfig(ctx, *config))
	if err != nil {
		return err
	}
	opts := defaultServeOptions
	opts.versionGate, opts.configFile = *versionGate, *config
	opts.restart = *restart
	opts.restartPort = *restartPort
	opts.formationDir = *formation
	return serveUntil(ctx, c, slog.New(slog.NewJSONHandler(stderr, nil)), opts)
}

// serveUntil starts the daemon and runs it until ctx is canceled. With all_origin_takeover the end waits for
// a start no longer than for a takeover step (C78): the startup floor or the install of the start may be at a
// disk that hangs. Then the process ends without closing anything, which is a crash.
func serveUntil(ctx context.Context, c Config, log *slog.Logger, opts serveOptions) error {
	var s *replicationServe
	var err error
	started := make(chan struct{})
	go func() { defer close(started); s, err = startReplicationServe(ctx, c, log, opts) }()
	select {
	case <-started:
	case <-ctx.Done():
		var late <-chan time.Time // never without the key
		if c.AllOriginTakeover {
			late = time.After(opts.timeout * 2 / 3)
		}
		select {
		case <-started:
		case <-late:
			hangs := fmt.Errorf("%w: the start, most likely its startup floor or its install", normalnode.ErrOwnWork)
			log.Error(endsAsItIs, "error", hangs)
			return hangs
		}
	}
	if err != nil {
		return err
	}
	return s.run(ctx)
}

const endsAsItIs = "takeover: something is most likely at a disk that does not return; this daemon ends without closing anything"

func newReplicationServe(c Config, log *slog.Logger, opts serveOptions) *replicationServe {
	s := &replicationServe{port: uint16(c.AllOriginPort), network: replicationNetwork(c, log), log: log, opts: opts}
	if opts.network != nil {
		s.network = opts.network(c, s.network)
	}
	s.faults = newFaultLog(time.Now, s.logFault)
	if s.takeovers = c.AllOriginTakeover; s.takeovers || c.AllOriginSecurityLog {
		s.security = newSecurityLog(log)
	}
	return s
}

// checkStart selects ordered lifetime recording before any journal opens.
func (opts *serveOptions) checkStart(c Config) error {
	if !c.AllOrigin || c.AllOriginCluster == "" || c.AllOriginPort < 1 {
		return fmt.Errorf("replication-serve requires all_origin, all_origin_cluster and all_origin_port (the all-origin wiring is off by default)")
	}
	if c.AllOriginNFSLabRestart && opts.restartPort == 0 {
		return errors.New("all_origin_nfs_lab_restart needs --ordered-restart-port on every start of every node")
	}
	if opts.restartPort != 0 {
		if err := checkRestartPort(c, *opts); err != nil {
			return err
		}
		opts.orderLaunches = true
	}
	if opts.restart && !c.AllOriginReadiness {
		return fmt.Errorf("replication-serve --restart requires all_origin_readiness")
	}
	if opts.restart && c.AllOriginTransactions {
		return errors.New("--restart excludes all_origin_transactions: with nothing to restart the copies of the other nodes would never begin, and no start would be agreed")
	}
	if opts.restart && opts.orderLaunches && (c.AllOriginClientIO && !c.AllOriginNFSLabRestart || c.AllOriginSnapshotHolder != "" || opts.retention != nil || opts.assemble != nil) {
		return errors.New("ordered restart requires a replica without clients, snapshots, trim or a custom assembly")
	}
	if opts.orderedReadReplies != nil && !opts.orderedPublished {
		return errors.New("ordered read observation requires the in-process published successor")
	}
	if opts.orderedPublished && (!opts.restart || opts.restartPort == 0 || !c.AllOriginPromises || opts.activations == nil || opts.grants == nil) {
		return errors.New("published restart requires in-process ordered coordination")
	}
	if opts.orderedRequests && (opts.formationDir == "" || opts.activations == nil || opts.grants == nil) {
		return errors.New("ordered requests require an in-process first formation")
	}
	if opts.formationDir != "" {
		opts.orderLaunches = true // with the ordered port it is so already
		return checkFormationDir(c, *opts)
	}
	return nil
}

// startReplicationServe builds the normal node start. Without all_origin it
// constructs nothing.
func startReplicationServe(ctx context.Context, c Config, log *slog.Logger, opts serveOptions) (*replicationServe, error) {
	if err := errors.Join(opts.checkStart(c), cluster.CheckNotShut(c.ControlDir)); err != nil {
		return nil, err
	}
	s := newReplicationServe(c, log, opts)
	loader := &cluster.Once{File: cluster.JSONFile{Path: c.AllOriginCluster}}
	s.cluster = loader
	local, err := s.localAddress(ctx, loader, c.NodeID)
	if p, ok := s.network.(*transport.Pinned); ok && err == nil {
		err = p.Ready(local.Addr()) // before this start leaves anything
	}
	if err == nil {
		err = checkFourthRegistry(ctx, c, loader)
	}
	inventory := s.versionInventory(c)
	if err == nil && inventory != nil {
		err = inventory(s.registry.Cluster())
	}
	var newRoot bool
	if err == nil {
		newRoot, err = s.prepareReplication(ctx, c)
	}
	if err == nil && opts.formationDir != "" {
		err = s.beginFormation(ctx, newRoot)
	}
	if err == nil {
		if s.lab, err = openLabNFS(c, newRoot, opts.restart, local); s.lab != nil {
			s.lab.space = s.journal.Space
		}
	}
	if err != nil {
		return nil, s.closeJournal(err)
	}
	node, _ := fsapi.ParseUUID(c.NodeID) // checked by loadConfig and localAddress
	replication := s.replication(c)
	if err := s.checkLabReturn(ctx, c, node, s.orderedBoot(replication)); err != nil {
		return nil, s.closeJournal(err)
	}
	s.node, err = normalnode.Start(ctx, normalnode.Config{ControlDir: c.ControlDir, Node: node, Loader: loader, OrderLaunches: opts.orderLaunches,
		Inventory: inventory,
		Transport: transport.Config{VersionGate: opts.versionGate && !c.AllOriginTakeover, VersionRefused: s.versionRefused(), Local: local, Network: s.network, Limits: transport.Limits{Message: 1 << 20, Queue: 64, Bytes: 4 << 20, Operations: 64},
			MaxConnections: serveConnections(c), Timeout: opts.timeout, Normal: true, Takeover: c.AllOriginTakeover, SecurityEvents: s.security.hook()},
		ReplicaOnlyBoot: s.orderedBoot(replication), Replication: replication, Emergency: s.emergencyGate(c), Launched: s.launched(c, newRoot)})
	if err != nil {
		return nil, s.closeJournal(err)
	}
	if err := s.startServices(ctx, c); err != nil {
		return nil, s.closeJournal(errors.Join(err, s.node.Close()))
	}
	s.logBlockedAttempts()
	s.serveRestart(ctx) // --restart only (task 355)
	return s, nil
}

// prepareReplication opens the resources that must precede the lifetime.
func (s *replicationServe) prepareReplication(ctx context.Context, c Config) (bool, error) {
	var err error
	opts := s.opts
	if err := clearServeSocket(c); err != nil {
		return false, err
	}
	if c.AllOriginTakeover {
		s.reopening, err = openTakeoverGrants(ctx, c, s.registry.Cluster(), opts)
	} else {
		s.grants, err = openGrants(ctx, c, s.registry.Cluster(), opts.etcdTimeout)
	}
	var newRoot bool // nothing was ever written into the journal root (birth.go)
	if err == nil {
		newRoot, err = s.openJournal(ctx, c)
	}
	if err == nil {
		s.fence, err = s.openTakeoverFence(ctx, c)
	}
	if err == nil { // again, now that a start with trim can see this node's journal
		err = checkTrimData(ctx, c)
	}
	if err == nil && (c.AllOriginCheckpoints || c.AllOriginSnapshotCheckpoints) {
		s.store, err = openJournalRoot(ctx, filepath.Join(c.ControlDir, "normal-journal"))
	}
	if err == nil {
		s.roles, err = serveRoles(s.journal)
	}
	if err == nil && (c.AllOriginClientIO || c.AllOriginSnapshotCheckpoints) {
		clientRoles(s.roles, s.registry.Cluster())
		s.roles.ExactRequests = c.AllOriginSnapshotCheckpoints // with clients it is always so
	}
	if err == nil && (c.AllOriginRetirement || c.AllOriginTransactions) {
		err = retirementRoles(s.roles)
		s.roles.NamelessEnd, s.roles.Resync = c.AllOriginNamelessEnd, c.AllOriginReplicaResync
	}
	if err == nil && c.AllOriginNFSLabLarge {
		err = largeRoles(s.roles)
	}
	if err == nil && (c.AllOriginRetention || opts.restartPort != 0 && c.AllOriginPromises) {
		s.roles.Journals = normalnode.NewSharedJournals(s.journal, journalLimits(c, opts.journals))
	}
	if err == nil && opts.wrapJournals != nil {
		s.roles.Journals = opts.wrapJournals(s.roles.Journals)
	}
	if err == nil {
		s.emergency, err = installEmergencyControl(ctx, c)
	}
	return newRoot, err
}

// replication is the node's replication configuration, with what only a running
// daemon has: the journal root, which the client path checks for earlier data.
func (s *replicationServe) replication(c Config) normalnode.ReplicationConfig {
	r := serveReplication(c, s.roles, s.grantSource())
	r.OrderedReplica = s.opts.restartPort != 0 && r.Promises != nil
	if s.opts.orderedRequests {
		volume, _ := fsapi.ParseUUID(c.VolumeID) // checked by loadConfig
		clientRoles(r.Roles, s.registry.Cluster())
		r.Roles.ExactRequests = true
		r.Roles.OrderedRequestSpace = s.journal.Space
		r.Carrier.Planner = normalnode.InternalPlanner(volume, r.Roles.PermissionView)
	}
	if ch := s.opts.orderedReadReplies; ch != nil && s.opts.orderedPublished {
		r.Carrier.Observe = func(reply record.NormalControl) {
			if _, ok := reply.Payload.(record.ReadReply); ok {
				select {
				case ch <- reply:
				default: // a test observer can never hold the session worker
				}
			}
		}
	}
	if r.Client != nil {
		r.Client.Journal, r.Client.Space = s.journal, s.journal.Space
		r.Client.LabAgain = s.lab != nil && s.lab.waits != labStarts
		s.clientCheckpoints(r.Client.Checkpoints)
	}
	if c.AllOriginSnapshotCheckpoints {
		s.snapshotCheckpoints(r.Checkpoints)
	}
	if r.Takeover != nil {
		r.Takeover.Pause, r.Takeover.Begun, r.Takeover.Fence = startupPauseTicks*s.opts.tick, s.begunHere(c), s.fence.options()
		if s.emergency != nil { // with the boot gate or without it
			r.Takeover.Barred = s.emergency.StillNormal(s.opts.timeout / 6) // three looks of an ask take three quarters of its time at most
		}
	}
	if s.opts.assemble != nil {
		s.opts.assemble(c, s.journal, &r)
	}
	return r
}

// startServices starts what runs beside the node, each only with its key. On an
// error the caller closes the node, and with it the services that started.
func (s *replicationServe) startServices(ctx context.Context, c Config) (err error) {
	if s.opts.restartPort != 0 {
		if err := s.startRestartEndpoint(ctx); err != nil {
			return err
		}
	}
	s.snapshot, err = startSnapshotServe(ctx, c, s.node, s.journal, s.roles.Journal, s.opts, func(op string, err error) { s.report(op, fsapi.UUID{}, err) })
	if err != nil {
		return err
	}
	if s.catchUp, err = s.startCatchUp(c); err != nil {
		return err
	}
	if s.watch, err = s.openEtcdWatch(ctx, c); err != nil {
		return err
	}
	if s.etcdGate, err = s.openEtcdGate(ctx, c); err != nil {
		return err
	}
	if s.takeover, err = s.openTakeoverControl(ctx, c); err != nil {
		return err
	}
	s.admin, err = startServeAdmin(ctx, c, s.node, s.emergency, s.boot, s.snapshot, s.catchUp, s.watch, s.etcdGate, s.takeover, s.lab, s.formation, s.security.hook())
	return err
}

// localAddress loads the static registry and returns this admitted node's
// first replication address at the configured port.
func (s *replicationServe) localAddress(ctx context.Context, loader cluster.Loader, nodeID string) (netip.AddrPort, error) {
	id, err := fsapi.ParseUUID(nodeID)
	if err != nil {
		return netip.AddrPort{}, err
	}
	if s.registry, err = cluster.Load(ctx, loader); err != nil {
		return netip.AddrPort{}, err
	}
	n, ok := s.registry.Node(id)
	if !ok || n.Admission != cluster.Admitted || len(n.Addresses) == 0 {
		return netip.AddrPort{}, fmt.Errorf("node %s is not an admitted registry node with a replication address", id)
	}
	return netip.AddrPortFrom(n.Addresses[0], s.port), nil
}

// openJournal opens the journal root of a start, says whether nothing was ever written into
// it, and compares the journals with the note of the last clean stop before anything is
// written to one (journal_ends.go).
func (s *replicationServe) openJournal(ctx context.Context, c Config) (newRoot bool, err error) {
	node, err := fsapi.ParseUUID(c.NodeID)
	if err == nil {
		err = cluster.CheckNode(c.ControlDir, node)
	}
	if err != nil {
		return false, err
	}
	dir := filepath.Join(c.ControlDir, "normal-journal")
	if s.inUse, s.journal, err = openServedJournal(ctx, dir); err != nil {
		return false, err
	}
	if err := cluster.CheckNotShut(c.ControlDir); err != nil { // again, behind the lock that a shut takes too
		return false, err
	}
	newRoot, s.controlDir = emptyDir(dir), c.ControlDir
	return newRoot, s.compareEnds(ctx, c.ControlDir)
}

// openJournalRoot opens (creating it 0700 once) the private directory of
// this node's origin journals. Each lifetime writes a fresh journal stream;
// earlier streams are preserved.
func openJournalRoot(ctx context.Context, dir string) (*vfs.OS, error) {
	if err := os.Mkdir(dir, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
		return nil, err
	}
	if err := checkPath(dir, false); err != nil {
		return nil, err
	}
	return vfs.NewOS(ctx, dir)
}

// closeJournal closes the journal root, the etcd watch and the grant client, the
// resources a start opens around the node.
func (s *replicationServe) closeJournal(err error) error {
	if s.formation != nil {
		err = errors.Join(err, s.formation.dir.Close())
	}
	if s.recoveryEndpoint != nil {
		err = errors.Join(err, s.recoveryEndpoint.Close())
	}
	err = errors.Join(err, s.takeover.close(), s.watch.close(), s.etcdGate.close(), s.reopening.Close())
	if s.grants != nil {
		err = errors.Join(err, s.grants.Close())
	}
	for _, root := range []*vfs.OS{s.store, s.journal} {
		if root != nil {
			err = errors.Join(err, root.Close())
		}
	}
	if s.inUse != nil {
		err = errors.Join(err, s.inUse.Close())
	}
	return errors.Join(err, s.emergency.Close())
}

// serveRoles is the serve path's role state: the empty committed baseline,
// the baseline-only trust delegate, origin journals on disk, a fresh journal
// and permission view ID per lifetime, and a fixed small budget.
func serveRoles(journal *vfs.OS) (*normalnode.RoleConfig, error) {
	var ids [2]fsapi.UUID
	for i := range ids {
		if _, err := rand.Read(ids[i][:]); err != nil {
			return nil, err
		}
	}
	budget, err := serveBudget(64 << 20)
	if err != nil {
		return nil, err
	}
	return &normalnode.RoleConfig{Committed: normalnode.EmptyBaseline{Limits: serveStoreLimits, MaxBytes: 1 << 20}, Trust: baselineOnlyTrust{},
		Journals: normalnode.SegmentJournals{Backend: journal}, Journal: ids[0], PermissionView: ids[1], Budget: budget, Limits: serveViewLimits}, nil
}

// serveBudget is the serve path's budget, with recovery bytes for one volume.
func serveBudget(recovery uint64) (*admission.Budget, error) {
	return admission.New(serveBudgetConfig(recovery))
}

func serveBudgetConfig(recovery uint64) admission.Config {
	config := admission.DefaultConfig()
	pool := &config.Pools[admission.Recovery]
	pool.Global.Bytes, pool.Global.OwnerRAM, pool.PerPeer.Bytes, pool.PerPeer.OwnerRAM = 128<<20, 128<<20, 128<<20, 128<<20
	pool.PerVolume.Bytes, pool.PerVolume.OwnerRAM = recovery, recovery
	return config
}

// baselineOnlyTrust is the serve path's trust delegate (owner default,
// standing rule: fail closed). It accepts only the Baseline phase, whose
// baseline is the empty store A formatted itself (normalnode.EmptyBaseline),
// and refuses every other phase: reads, handles, candidates, selection,
// publication, backing, retirement and recovery stay refused until a real
// trust delegate exists.
type baselineOnlyTrust struct{}

func (baselineOnlyTrust) Check(ctx context.Context, c logicalview.Check) error {
	if c.Phase != logicalview.Baseline {
		return fmt.Errorf("replication-serve: no trust delegate for phase %d (fail closed)", c.Phase)
	}
	return ctx.Err()
}

// run runs the accept and dial loops, and with all_origin_takeover reads the
// asks, until ctx is canceled. Then it ends the controller of a takeover, the takeover steps, after them the
// takeover sessions (C85), and closes the admin socket (if any), the node (sockets,
// carrier, replication, lifetime), the grant client (if any) and the journal
// root. If a takeover step hangs at the disk (C68), or with the key the dial
// loop, which writes the startup floor and installs (C78), it closes none of
// them and waits for nobody else: the process ends with the error, which is a
// crash. Both have one end, a whole ask after that of ctx.
func (s *replicationServe) run(ctx context.Context) error {
	ctx, cancel := context.WithCancel(ctx)
	var wg sync.WaitGroup
	wg.Go(func() { s.acceptLoop(ctx) })
	if s.recoveryEndpoint != nil {
		wg.Go(func() { s.acceptRestart(ctx) })
	}
	s.startEtcdLooks(ctx, &wg)
	wg.Go(func() { s.lab.run(ctx, s) })
	wg.Go(func() { s.security.run(ctx, securityLogEvery) })
	endAsks := s.serveAsks(ctx)
	dialed := make(chan struct{})
	go func() { defer close(dialed); s.dialLoop(ctx) }()
	<-ctx.Done()
	labErr := s.lab.close() // first: its last answer needs the sessions
	endSteps := (*normalnode.Node).EndSteps
	if s.opts.endSteps != nil {
		endSteps = s.opts.endSteps
	}
	since := time.Now()
	err := s.takeover.stop() // before the steps and the sessions that an attempt of this node asks
	if err == nil {
		err = endSteps(s.node)
	}
	if err == nil {
		err = endAsks()
	}
	if err == nil {
		err = s.node.EndInstalls(dialed, since)
	}
	cancel()
	if err != nil {
		s.security.tell()
		s.log.Error(endsAsItIs, "error", cutError(err))
		return errors.Join(err, labErr)
	}
	if s.admin != nil {
		err = s.admin.close()
	}
	err = errors.Join(err, s.node.Close(), s.etcdGate.stop())
	wg.Wait()
	if err == nil && s.controlDir != "" { // a clean stop: nothing writes to a journal any more
		if err = noteEnds(s.controlDir); err != nil {
			s.log.Warn("the ends of the journals were not noted at this stop, so a journal that is set back before the next start is not told", "error", err)
			err = nil
		}
	}
	s.security.tell() // the last of them, now that nothing is left that refuses
	return s.closeJournal(errors.Join(err, labErr))
}
