package daemoncli

// The W1 options on the replication serve path (task 155, the y45 split's
// Y3; Replication-protocol.md, "W1 daemon configuration"). Every key is off
// by default, allowed only with all_origin and read only by
// replication-serve; serve, mount and the controlled runtime still refuse
// all_origin. With every key absent the serve path builds exactly what it
// built before: no readiness gate, no promise store, no coordination
// client, no admin socket. Defaults recorded under Paul's standing rule
// (fail closed, smallest scope, feature deferred):
//
//   - readiness makes the formation library available. Only an explicit
//     first launch with --ordered-formation-dir and the ordered port runs
//     it in the daemon. The admin socket exposes no formation operation.
//   - the admin socket is a fixed name in the control directory, one per
//     lifetime (the lifetime lock admits one replication-serve per control
//     directory), distinct from the single-node daemon's per-volume socket;
//     it never enables a control: test-fault and every unknown name are
//     denied and audited;
//   - promises without the etcd keys have no grant reader: coordination is
//     unreachable, no startup floor completes and nothing is installed.

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/emergency/gate"
	"git.buetow.org/homelabfs/internal/emergency/hostreg"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/recovery/promise"
	"git.buetow.org/homelabfs/internal/secevent"
	"golang.org/x/sys/unix"
)

// The replication-serve admin socket and its audit log in control_dir.
const (
	serveAdminSocket = "replication-admin.sock"
	serveAdminAudit  = "replication-admin.audit.jsonl"
)

// hasW1Key reports whether any W1 key is set.
func hasW1Key(c Config) bool {
	return c.AllOriginReadiness || c.AllOriginPromises || c.AllOriginPromiseGeneration != "" || len(c.AllOriginEtcdEndpoints) > 0 ||
		c.AllOriginEtcdCA != "" || c.AllOriginEtcdCert != "" || c.AllOriginEtcdKey != "" || c.AllOriginAdmin || c.AllOriginTransition || c.AllOriginAcceptLoss ||
		c.AllOriginAdminPolicy != "" || c.AllOriginAdminRecoveryDir != "" || c.AllOriginEmergency || c.AllOriginEmergencyControl != "" ||
		c.AllOriginEmergencyBootGate || c.AllOriginEmergencyLaunchID != "" || c.AllOriginEmergencyApply ||
		c.AllOriginPlacement || c.AllOriginSnapshotHolder != "" || c.AllOriginSnapshotSigner != "" || c.AllOriginSnapshotCheckpoints || c.AllOriginRetention || c.AllOriginClientIO || hasLabNFSKey(c) || c.AllOriginCheckpoints || c.AllOriginRetirement || c.AllOriginNamelessEnd || c.AllOriginEtcdWatch || c.AllOriginReplicaInspect || c.AllOriginReplicaResync || c.AllOriginReplicationInterface != "" || c.AllOriginSecurityLog || c.AllOriginTakeover ||
		c.AllOriginTakeoverEtcdCert != "" || c.AllOriginTakeoverEtcdKey != "" || c.AllOriginEtcdGate || c.AllOriginRestored || c.AllOriginTransactions || hasFenceKey(c)
}

// checkW1Keys validates the W1 keys. It runs after checkAllOrigin's own
// checks, only with all_origin set.
// Status admission (statusOnly) does not inspect the key file.
func checkW1Keys(c Config, statusOnly bool) error {
	etcd := len(c.AllOriginEtcdEndpoints) > 0 || c.AllOriginEtcdCA != "" || c.AllOriginEtcdCert != "" || c.AllOriginEtcdKey != ""
	switch {
	case c.AllOriginTransition && (!c.AllOriginAdmin || !c.AllOriginReadiness):
		return fmt.Errorf("all_origin_transition requires all_origin_admin and all_origin_readiness")
	case !validInterface(c.AllOriginReplicationInterface):
		return fmt.Errorf("all_origin_replication_interface %q is no name of an interface", c.AllOriginReplicationInterface)
	case c.AllOriginAcceptLoss && !c.AllOriginAdmin:
		return fmt.Errorf("all_origin_accept_loss requires all_origin_admin")
	case c.AllOriginAdminPolicy != "" && !c.AllOriginAdmin:
		return fmt.Errorf("all_origin_admin_policy requires all_origin_admin")
	case c.AllOriginEmergency && (!c.AllOriginAdmin || c.AllOriginAdminPolicy == ""):
		return fmt.Errorf("all_origin_emergency requires all_origin_admin and all_origin_admin_policy")
	case c.AllOriginEmergencyControl != "" && !c.AllOriginEmergency:
		return fmt.Errorf("all_origin_emergency_control requires all_origin_emergency")
	case c.AllOriginEmergencyBootGate && c.AllOriginEmergencyControl == "":
		return fmt.Errorf("all_origin_emergency_boot_gate requires all_origin_emergency_control")
	case c.AllOriginEmergencyLaunchID != "" && !c.AllOriginEmergencyBootGate:
		return fmt.Errorf("all_origin_emergency_launch_id requires all_origin_emergency_boot_gate")
	case c.AllOriginEmergencyApply && !c.AllOriginEmergencyBootGate:
		return fmt.Errorf("all_origin_emergency_apply requires all_origin_emergency_boot_gate")
	case c.AllOriginSnapshotHolder != "" && (!c.AllOriginAdmin || !validHolder(c.AllOriginSnapshotHolder)):
		return fmt.Errorf("all_origin_snapshot_holder requires all_origin_admin and 1 to 255 printable ASCII bytes")
	case c.AllOriginSnapshotSigner != "" && (c.AllOriginSnapshotHolder == "" || snapshotSigner(c.AllOriginSnapshotSigner) == nil):
		return fmt.Errorf("all_origin_snapshot_signer requires all_origin_snapshot_holder and an Ed25519 public key in 64 lowercase hex digits")
	case c.AllOriginSnapshotCheckpoints && (c.AllOriginSnapshotHolder == "" || !c.AllOriginRetention || c.AllOriginTransition):
		// A new authority over a volume with data is refused, so a transition could only stop it.
		return fmt.Errorf("all_origin_snapshot_checkpoints requires all_origin_snapshot_holder and all_origin_retention and excludes all_origin_transition")
	case c.AllOriginRetention && (!c.AllOriginPromises || !c.AllOriginAdmin):
		return fmt.Errorf("all_origin_retention requires all_origin_promises and all_origin_admin")
	case c.AllOriginClientIO && !c.AllOriginRetention && !c.AllOriginNFSLabRestart: // which excludes it
		return fmt.Errorf("all_origin_client_io requires all_origin_retention")
	case c.AllOriginClientIO && c.AllOriginSnapshotHolder != "" && !c.AllOriginSnapshotCheckpoints && !c.AllOriginRetirement && !c.AllOriginTransactions:
		return fmt.Errorf("all_origin_client_io with all_origin_snapshot_holder requires all_origin_snapshot_checkpoints, all_origin_retirement or all_origin_transactions")
	case c.AllOriginClientIO && c.AllOriginSnapshotHolder != "" && c.AllOriginTransition: // whichever producer captures
		return fmt.Errorf("all_origin_client_io with all_origin_snapshot_holder excludes all_origin_transition")
	case c.AllOriginNFSLab && !c.AllOriginNFSLabMount && c.AllOriginSnapshotHolder != "": // its numbered requests are sent once
		return fmt.Errorf("all_origin_nfs_lab with all_origin_snapshot_holder requires all_origin_nfs_lab_mount")
	case c.AllOriginCheckpoints && c.AllOriginSnapshotCheckpoints: // two producers over one store
		return fmt.Errorf("all_origin_checkpoints excludes all_origin_snapshot_checkpoints")
	case c.AllOriginCheckpoints && !c.AllOriginClientIO:
		return fmt.Errorf("all_origin_checkpoints requires all_origin_client_io")
	case c.AllOriginRetirement && !c.AllOriginCheckpoints:
		return fmt.Errorf("all_origin_retirement requires all_origin_checkpoints")
	case c.AllOriginNamelessEnd && !c.AllOriginRetirement && !c.AllOriginTransactions: // either brings the permanent ledger
		return fmt.Errorf("all_origin_nameless_end requires all_origin_retirement or all_origin_transactions")
	case c.AllOriginPromiseGeneration != "" && !c.AllOriginPromises:
		return fmt.Errorf("all_origin_promise_generation requires all_origin_promises")
	case etcd && !c.AllOriginPromises:
		return fmt.Errorf("the all_origin_etcd keys require all_origin_promises")
	case etcd && (len(c.AllOriginEtcdEndpoints) == 0 || c.AllOriginEtcdCA == "" || c.AllOriginEtcdCert == "" || c.AllOriginEtcdKey == ""):
		return fmt.Errorf("all_origin_etcd_endpoints, all_origin_etcd_ca, all_origin_etcd_cert and all_origin_etcd_key go together")
	case c.AllOriginEtcdWatch && !etcd:
		return fmt.Errorf("all_origin_etcd_watch requires the all_origin_etcd keys")
	case c.AllOriginTakeover && (!c.AllOriginRetirement && !c.AllOriginTransactions || !c.AllOriginReadiness || !etcd):
		// Either of the two brings client I/O, retention, promises and admin, and lets A forget: retirement below checkpoints, transactions below the agreed starts.
		return fmt.Errorf("all_origin_takeover requires all_origin_retirement or all_origin_transactions, all_origin_readiness and the all_origin_etcd keys")
	case len(c.AllOriginEtcdEndpoints) > 16:
		return fmt.Errorf("at most 16 all_origin_etcd_endpoints")
	}
	for _, endpoint := range c.AllOriginEtcdEndpoints {
		// coord.NewEtcd's rule, checked here so loadConfig refuses it.
		u, err := url.Parse(endpoint)
		if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
			return fmt.Errorf("all_origin_etcd_endpoints must be https authorities: %q", endpoint)
		}
	}
	if c.AllOriginPromises {
		if g, err := fsapi.ParseUUID(c.AllOriginPromiseGeneration); err != nil || !g.Valid() {
			return fmt.Errorf("all_origin_promises requires a valid all_origin_promise_generation UUID: %q", c.AllOriginPromiseGeneration)
		}
	}
	for _, key := range []struct{ field, path string }{{"all_origin_etcd_ca", c.AllOriginEtcdCA}, {"all_origin_etcd_cert", c.AllOriginEtcdCert}, {"all_origin_etcd_key", c.AllOriginEtcdKey},
		{"all_origin_admin_policy", c.AllOriginAdminPolicy}, {"all_origin_admin_recovery_dir", c.AllOriginAdminRecoveryDir}, {"all_origin_emergency_control", c.AllOriginEmergencyControl}} {
		if key.path == "" {
			continue
		}
		if err := checkKeyPath(c, key.field, key.path); err != nil {
			return err
		}
	}
	if err := errors.Join(checkTakeoverRights(c, statusOnly), checkEtcdGate(c), checkTakeoverFence(c)); err != nil {
		return err
	}
	if _, err := labNFSSettingsOf(c); err != nil {
		return err
	}
	if err := checkRecoveryDir(c); err != nil {
		return err
	}
	if err := errors.Join(checkReplicaInspect(c), checkReplicaResync(c), checkTransactions(c)); err != nil {
		return err
	}
	if statusOnly || c.AllOriginEtcdKey == "" {
		return nil
	}
	return checkPrivateKeyFile("all_origin_etcd_key", c.AllOriginEtcdKey)
}

// checkKeyPath is the rule for a file that a key names: a clean path outside the served trees.
func checkKeyPath(c Config, field, path string) error {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path || path == "/" {
		return fmt.Errorf("%s must be clean, absolute and below root: %q", field, path)
	}
	for _, tree := range []struct{ field, path string }{{"volume_dir", c.VolumeDir}, {"mountpoint", c.Mountpoint}} {
		if containsPath(tree.path, path) || containsPath(path, tree.path) {
			return fmt.Errorf("%s overlaps %s %s", field, tree.field, tree.path)
		}
	}
	return nil
}

// checkPrivateKeyFile refuses a client key that is not a regular file (a
// symlink included), not owned by the daemon's effective UID, or readable
// or writable by group or others, as ssh refuses a private key.
func checkPrivateKeyFile(field, name string) error {
	var st unix.Stat_t
	if err := unix.Lstat(name, &st); err != nil {
		return fmt.Errorf("%s: %w", field, err)
	}
	if st.Mode&unix.S_IFMT != unix.S_IFREG || st.Uid != uint32(os.Geteuid()) || st.Mode&0o077 != 0 {
		return fmt.Errorf("%s must be a regular file owned by the daemon uid with no group or other access: %s", field, name)
	}
	return nil
}

// isEmergency tells an emergency that is there from a look at it that failed.
func isEmergency(err error) bool {
	return errors.Is(err, hostreg.ErrEmergency) || errors.Is(err, gate.ErrInEmergency)
}

// emergencyChanged tells that no emergency is there now, but that this launch can no longer say whether there was one. A
// later look says the same.
func emergencyChanged(err error) bool { return errors.Is(err, hostreg.ErrChanged) }

// serveReplication is the serve path's replication wiring. With every W1
// key absent it is what replication-serve built before task 155: Enabled,
// the authority file, the role state and a carrier, and nothing else.
// grants is nil unless the etcd keys are set.
func serveReplication(c Config, roles *normalnode.RoleConfig, grants promise.GrantReader) normalnode.ReplicationConfig {
	r := normalnode.ReplicationConfig{Enabled: true, AuthorityFile: c.AllOriginAuthority, Roles: roles, Carrier: &normalnode.CarrierOptions{},
		SnapshotGate: c.AllOriginSnapshotHolder != ""}
	if c.AllOriginReadiness {
		r.Readiness = &normalnode.ReadinessOptions{}
	}
	if c.AllOriginPromises {
		generation, _ := fsapi.ParseUUID(c.AllOriginPromiseGeneration) // checked by loadConfig
		r.Promises = &normalnode.PromiseOptions{Generation: generation, Grants: grants}
	}
	if c.AllOriginTakeover {
		attempts, _ := grants.(participant.Attempts)                                                                                                           // the client of the grants
		r.Takeover = &normalnode.TakeoverOptions{Attempts: attempts, IsEmergency: isEmergency, EmergencyChanged: emergencyChanged, FrontEnd: frontEndStays(c)} // T6, T9
		r.EtcdGate = c.AllOriginEtcdGate                                                                                                                       // T13
		if c.AllOriginRestored {
			r.Restored, _ = grants.(normalnode.ActivationReader)
		}
	}
	if c.AllOriginPlacement {
		r.Placement = &normalnode.PlacementOptions{} // W6 (task q15)
	}
	if c.AllOriginSnapshotCheckpoints {
		r.Checkpoints, r.PlanSnapshotRequests = &normalnode.CheckpointOptions{FromCatchUp: true}, !c.AllOriginClientIO // 9b5: clients have a planner
	}
	if c.AllOriginClientIO {
		r.Client = &normalnode.ClientOptions{Retirement: c.AllOriginRetirement || c.AllOriginTransactions} // 9d5
		r.Transactions = transactionsOf(c)
		if c.AllOriginCheckpoints {
			r.Client.Checkpoints = &normalnode.ClientCheckpoints{} // slice 6b
		}
		if c.AllOriginNFSLab {
			r.Client.Barriers, r.Client.ReplyTimeout, r.Client.LabMount = true, labReplyTimeout, c.AllOriginNFSLabMount
			// Beside transactions the volume outlives a lost session with C, so C has to come back to it, with its mount.
			r.Client.LabRestart, r.Client.LabTakeover = c.AllOriginNFSLabRestart, c.AllOriginNFSLabTakeover || c.AllOriginTransactions
			r.Client.LabPartner = c.AllOriginNFSLabPartner
			r.Client.LabNFS, r.Client.Numbered = !c.AllOriginNFSLabMount, !c.AllOriginNFSLabMount
		}
	}
	return r
}

// openGrants opens the etcd grant client (daemon capability, verified
// mutual TLS) for cluster when the etcd keys are set; otherwise it returns
// nil and opens nothing.
func openGrants(ctx context.Context, c Config, cluster fsapi.UUID, timeout time.Duration) (*coord.Client, error) {
	if !c.AllOriginPromises || len(c.AllOriginEtcdEndpoints) == 0 {
		return nil, nil
	}
	client, err := coord.NewEtcd(ctx, etcdConfig(c, cluster, timeout))
	if err != nil {
		return nil, fmt.Errorf("all_origin_etcd: %w", err)
	}
	return client, nil
}

func etcdConfig(c Config, cluster fsapi.UUID, timeout time.Duration) coord.EtcdConfig {
	return coord.EtcdConfig{Cluster: cluster, Capability: coord.Daemon, Endpoints: c.AllOriginEtcdEndpoints,
		CAFile: c.AllOriginEtcdCA, CertFile: c.AllOriginEtcdCert, KeyFile: c.AllOriginEtcdKey, DialTimeout: timeout, RequestTimeout: timeout}
}

// grantReader is client as a GrantReader, and a nil interface (not a typed
// nil) without one: PromiseOptions reads nil as unreachable coordination.
func grantReader(client *coord.Client) promise.GrantReader {
	if client == nil {
		return nil
	}
	return client
}

// startServeAdmin opens the replication-serve admin socket when
// all_origin_admin is set. Status names the node and no volume (the serve
// path serves no filesystem), except with a lab mount (labstatus.go); readiness and transition are admitted only
// with their keys. The target generation is this lifetime's incarnation.
func startServeAdmin(ctx context.Context, c Config, node *normalnode.Node, installed *hostreg.Installed, boot *hostreg.Boot, snapshot *snapshotServe, catchUp *normalnode.CatchUp, watch *etcdWatch, gate *etcdGate, takeover *takeoverControl, lab *labNFS, formation *firstFormation, security secevent.Hook) (_ *adminService, retErr error) {
	if !c.AllOriginAdmin {
		return nil, nil
	}
	a, err := admin.OpenAudit(ctx, filepath.Join(c.ControlDir, serveAdminAudit))
	if err != nil {
		return nil, err
	}
	defer func() {
		if retErr != nil {
			retErr = errors.Join(retErr, a.Close())
		}
	}()
	config := admin.Config{SocketPath: filepath.Join(c.ControlDir, serveAdminSocket), NodeID: c.NodeID, VolumeID: c.VolumeID,
		Generation: node.Identity().Incarnation.String(), Audit: a.Record, Status: func(ctx context.Context) (admin.Status, error) {
			if err := ctx.Err(); err != nil {
				return admin.Status{}, err
			}
			return admin.Status{NodeID: c.NodeID, Volumes: []admin.VolumeStatus{}, EnabledFaults: []string{}, Formation: formation.status()}, nil
		}}
	addServeHooks(&config, c, node, snapshot, catchUp, watch, gate, takeover)
	addLabStatus(&config, c, node, lab)
	if c.AllOriginTakeover {
		config.TakeoverPlan, config.TakeoverCommand = takeover.withFloors(takeoverPlanHook(ctx, c, node, takeover.attemptRuns)), takeover.hook()
	}
	if err := applyAdminPolicy(c, &config, a, installed); err != nil {
		return nil, err
	}
	if config.Recovery != nil {
		config.Recovery.Refused = func(uid uint32) { security.Emit(secevent.Event{Reason: secevent.AdminPeerRefused, UID: uid}) }
	}
	if cmd, ok := config.Emergency.(*emergencyCommand); ok {
		cmd.boot = boot
	}
	self := lab.report(c) // before the socket answers
	m := serveMetrics(c, &config, node, nil)
	s, err := admin.Listen(ctx, config)
	if err != nil {
		m.close()
		self.close()
		return nil, err
	}
	return &adminService{server: s, audit: a, metrics: m, self: self}, nil
}

// addServeHooks admits the operations whose keys are set.
func addServeHooks(config *admin.Config, c Config, node *normalnode.Node, snapshot *snapshotServe, catchUp *normalnode.CatchUp, watch *etcdWatch, gate *etcdGate, takeover *takeoverControl) {
	if c.AllOriginReadiness {
		config.Readiness = node.AdminReadiness
	}
	if c.AllOriginTransition {
		config.Transition = node.AdminTransitions
	}
	if c.AllOriginPlacement {
		config.Placement = node.AdminPlacement
	}
	if c.AllOriginTransactions {
		config.Transact = node.AdminTransaction
	}
	if snapshot != nil {
		config.Snapshot = snapshot
		config.BackupRelease = &admin.BackupReleaseHook{Service: snapshot} // its policy admits nobody until applyAdminPolicy
	}
	if catchUp != nil {
		lag := catchUp.AdminReplicationLag
		if c.AllOriginTakeover {
			lag = notInstalledLag(node, takeover, lag)
		}
		config.ReplicationLag = markedLag(c.ControlDir, gate.lag(watch.lag(lag)))
		if c.AllOriginReplicaInspect {
			config.InspectReplica = catchUp.AdminInspectReplica
		}
		if c.AllOriginReplicaResync {
			config.RequestResync = catchUp.AdminRequestResync
		}
	}
}
