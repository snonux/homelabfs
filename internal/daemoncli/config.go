// Package daemoncli implements the local disposable daemon lifecycle. It does
// not implement ownership admission or production mounts; normal replication
// is limited to the off-by-default replication-serve path (task 435), which
// serves no filesystem, and the NFS front end to the off-by-default
// nfs-serve command (task 855).
package daemoncli

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/sockpath"
	"golang.org/x/sys/unix"
)

const formatVersion = 1

// Config selects exact local identities and disjoint administrative paths.
// Paths must be absolute, clean and contain no symlink components.
type Config struct {
	layout          *behaviorLayout // fixture-only; never decoded from normal configuration
	tightStart      bool            // nfs-serve --start-with-less-space (start_room.go); never decoded either
	FormatVersion   int             `json:"format_version"`
	NodeID          string          `json:"node_id"`
	VolumeID        string          `json:"volume_id"`
	ControlDir      string          `json:"control_dir"`
	VolumeDir       string          `json:"volume_dir"`
	Mountpoint      string          `json:"mountpoint"`
	EnableTestHooks bool            `json:"enable_test_hooks,omitempty"`
	// AllOrigin turns on the all-origin replication wiring (R11). It is off by
	// default; AllOriginAuthority names the installed authority file (G-06)
	// and is allowed only with AllOrigin.
	AllOrigin          bool   `json:"all_origin,omitempty"`
	AllOriginAuthority string `json:"all_origin_authority,omitempty"`
	// AllOriginCluster names the static cluster file (format 1) and
	// AllOriginPort the TCP port every node's replication address listens
	// on. Both are allowed only with AllOrigin and needed only by
	// replication-serve (task 435).
	AllOriginCluster string `json:"all_origin_cluster,omitempty"`
	AllOriginPort    int    `json:"all_origin_port,omitempty"`
	// The W1 options (task 155), each off by default, allowed only with
	// AllOrigin and read only by replication-serve (w1keys.go).
	AllOriginReadiness         bool     `json:"all_origin_readiness,omitempty"`
	AllOriginPromises          bool     `json:"all_origin_promises,omitempty"`
	AllOriginPromiseGeneration string   `json:"all_origin_promise_generation,omitempty"`
	AllOriginEtcdEndpoints     []string `json:"all_origin_etcd_endpoints,omitempty"`
	AllOriginEtcdCA            string   `json:"all_origin_etcd_ca,omitempty"`
	AllOriginEtcdCert          string   `json:"all_origin_etcd_cert,omitempty"`
	AllOriginEtcdKey           string   `json:"all_origin_etcd_key,omitempty"`
	AllOriginAdmin             bool     `json:"all_origin_admin,omitempty"`
	AllOriginTransition        bool     `json:"all_origin_transition,omitempty"`
	// AllOriginAcceptLoss serves the accept-loss operations on the admin
	// socket (W2, acceptloss.go); needs AllOriginAdmin.
	AllOriginAcceptLoss bool `json:"all_origin_accept_loss,omitempty"`
	// AllOriginAdminPolicy names the EM24 admin policy file applied to the
	// admin socket (EW1, emergency.go); needs AllOriginAdmin. Absent, the
	// Recovery level stays denied to every peer.
	AllOriginAdminPolicy string `json:"all_origin_admin_policy,omitempty"`
	// AllOriginAdminRecoveryDir is the directory of the recovery administrator's entrance
	// (o15, recoveryentrance.go), mode 0750, owned by the daemon's user, with the group whose
	// members may knock; needs AllOriginAdminPolicy. Absent, only the daemon's own user
	// reaches the admin socket, whom no policy lists for recovery.
	AllOriginAdminRecoveryDir string `json:"all_origin_admin_recovery_dir,omitempty"`
	// AllOriginEmergency serves the hfsctl emergency operations on the
	// admin socket (EW1); needs AllOriginAdmin and AllOriginAdminPolicy.
	AllOriginEmergency bool `json:"all_origin_emergency,omitempty"`
	// AllOriginEmergencyControl names the emergency binding file (EW1b C2,
	// internal/emergency/hostreg); needs AllOriginEmergency. Set, the
	// daemon opens the enrolled host registry read-only at startup and
	// refuses to start if it cannot. Absent, no registry is installed.
	AllOriginEmergencyControl string `json:"all_origin_emergency_control,omitempty"`
	// AllOriginEmergencyBootGate runs the emergency boot gate before the
	// replication listener opens (EW1b C3, bootgate.go); needs
	// AllOriginEmergencyControl. Absent, the start is as before.
	AllOriginEmergencyBootGate bool `json:"all_origin_emergency_boot_gate,omitempty"`
	// AllOriginEmergencyLaunchID is this launch's ID, the only source the
	// boot gate takes it from (owner default 2026-12-18: nothing implicit;
	// never the hostname, the machine ID, a PID or another file); needs
	// AllOriginEmergencyBootGate. Absent or malformed, the gate refuses the
	// start ("no launch id configured").
	AllOriginEmergencyLaunchID string `json:"all_origin_emergency_launch_id,omitempty"`
	// AllOriginEmergencyApply gives approve, apply and resume their audit
	// lines and the durable approval replay state (EW1b C5,
	// emergencyapply.go); needs AllOriginEmergencyBootGate. Absent, every
	// such request is denied as before.
	AllOriginEmergencyApply bool `json:"all_origin_emergency_apply,omitempty"`
	// AllOriginPlacement counts original frontend requests for the
	// preferred-owner policy (task q15, W6). Absent, nothing is counted.
	AllOriginPlacement bool `json:"all_origin_placement,omitempty"`
	// AllOriginSnapshotHolder names the hold tool whose hold-acks the snapshot
	// barrier accepts and turns the barrier on (9b5, snapshotserve.go); needs
	// AllOriginAdmin. Absent, no gate, log or barrier service exists.
	AllOriginSnapshotHolder string `json:"all_origin_snapshot_holder,omitempty"`
	// AllOriginSnapshotSigner is the Ed25519 public key, 64 lowercase hex
	// digits, that recovery-set seals must verify against (ab5). Without it
	// backup-release refuses every REPLACE.
	AllOriginSnapshotSigner string `json:"all_origin_snapshot_signer,omitempty"`
	// AllOriginSnapshotCheckpoints gives the barrier what it captures (9b5): while
	// this node is A it publishes closure checkpoints with admission closed, over
	// the copies of AllOriginRetention. With AllOriginClientIO a client's write
	// waits a moment meanwhile. Needs
	// AllOriginSnapshotHolder and AllOriginRetention. Every node of the cluster sets
	// it, or none. Absent, every barrier request is refused.
	AllOriginSnapshotCheckpoints bool `json:"all_origin_snapshot_checkpoints,omitempty"`
	// AllOriginEtcdWatch lets this node say, in its log and in replication-lag,
	// when etcd does not answer, has no quorum or names another authority
	// (ad5, etcdwatch.go); needs the etcd keys. It decides nothing. Absent, no
	// watch exists.
	AllOriginEtcdWatch bool `json:"all_origin_etcd_watch,omitempty"`
	// AllOriginRetention turns on rolling own journals, the receiver and the
	// delivery between all nodes (gb5, retentionserve.go); needs
	// AllOriginPromises and AllOriginAdmin. A node without it gets no copies.
	// It deletes nothing: no daemon has a retention lease holder yet. Absent,
	// none of it exists.
	AllOriginRetention bool `json:"all_origin_retention,omitempty"`
	// AllOriginClientIO lets this node take a client's writes and reads and
	// bring them to A, and lets A plan and answer them (9d5, clientio.go);
	// needs AllOriginRetention. Every node of the cluster sets it, or none.
	// Absent, no client path exists and A refuses every REQUEST.
	AllOriginClientIO bool `json:"all_origin_client_io,omitempty"`
	// AllOriginNFSLab serves milestone M1's NFS export at A and at C, for one
	// uncached test client and one disposable volume (9d5, labnfs.go); needs
	// AllOriginClientIO and the two addresses, on every node or on none. It takes
	// only the first start of an empty node. Absent, there is no such export.
	AllOriginNFSLab bool `json:"all_origin_nfs_lab,omitempty"`
	// AllOriginNFSLabMount makes it the export for a kernel NFS client, on all
	// three nodes (labmount.go).
	AllOriginNFSLabMount bool `json:"all_origin_nfs_lab_mount,omitempty"`
	// AllOriginNFSLabRestart lets node C come back with its data
	// (labrestart.go), on all three nodes; needs AllOriginNFSLabMount. It takes
	// AllOriginRetention and AllOriginRetirement together or neither.
	AllOriginNFSLabRestart bool `json:"all_origin_nfs_lab_restart,omitempty"`
	// AllOriginNFSLabTakeover lets the mount go on at node C while B takes over from A (task ad5), on all three
	// nodes; needs AllOriginNFSLabMount and the keys of the fence broker, without a restart or more room.
	AllOriginNFSLabTakeover bool `json:"all_origin_nfs_lab_takeover,omitempty"`
	// AllOriginNFSLabPartner lets node B serve the mount too, and node A hand its clients' calls to B while C is gone
	// (docs/design/Lab-mount-without-C.md), on all three nodes or on none; needs AllOriginNFSLabTakeover or AllOriginTransactions.
	AllOriginNFSLabPartner bool `json:"all_origin_nfs_lab_partner,omitempty"`
	// AllOriginNFSLabLarge gives the volume of the mount more room (labmount.go), on all
	// three nodes or on none; needs AllOriginNFSLabMount, without snapshot checkpoints or takeover.
	AllOriginNFSLabLarge  bool   `json:"all_origin_nfs_lab_large,omitempty"`
	AllOriginNFSLabListen string `json:"all_origin_nfs_lab_listen,omitempty"`
	AllOriginNFSLabClient string `json:"all_origin_nfs_lab_client,omitempty"`
	// AllOriginNFSLabSecondClient is the address of a second guest that this node's export
	// admits; needs AllOriginNFSLabMount. Absent, only AllOriginNFSLabClient is admitted.
	AllOriginNFSLabSecondClient string `json:"all_origin_nfs_lab_second_client,omitempty"`
	// AllOriginCheckpoints lets this node, while it is A, publish closure
	// checkpoints beside the clients (9d5 slice 6b, clientio.go); needs
	// AllOriginClientIO. Nothing reads or deletes them yet. Absent, no store and
	// no producer exist.
	AllOriginCheckpoints bool `json:"all_origin_checkpoints,omitempty"`
	// AllOriginRetirement lets this node give up the memory of finished mutations
	// (9d5 slice 6c; docs/spec/Configuration.md); needs AllOriginCheckpoints. While it
	// is A, its memory role and its view do, and the ledger of IDs is a permanent one
	// that refused requests do not fill; otherwise its origin does, for its own
	// clients. Absent, everything stays.
	AllOriginRetirement bool `json:"all_origin_retirement,omitempty"`
	// AllOriginNamelessEnd lets a file end with its last name in A's view, in the slot that
	// takes it, and a removed name leave no trace (tg5; docs/spec/Configuration.md); needs
	// AllOriginRetirement or AllOriginTransactions. It is fixed when the volume begins. Absent, both stay.
	AllOriginNamelessEnd bool `json:"all_origin_nameless_end,omitempty"`
	// AllOriginReplicationInterface names the interface that the replication has to go by, that of
	// WireGuard: no connection by another way, and an open one ends when its way changes (pr3,
	// internal/transport/pinned.go; docs/Security.md). Absent, the host's routes and filter decide.
	AllOriginReplicationInterface string `json:"all_origin_replication_interface,omitempty"`
	// AllOriginSecurityLog says in the log which connections, handshakes and messages of others
	// this node refused, in bounded lines (o15, securitylog.go; docs/Security.md). It decides
	// nothing. AllOriginTakeover brings the same log. Absent, both, a refusal is silent.
	AllOriginSecurityLog bool `json:"all_origin_security_log,omitempty"`
	// AllOriginReplicaInspect lets the admin socket answer replica-inspect: this node rebuilds
	// the volume from its own disk and tells its digest (cw3, hb5; replicainspect.go); needs
	// AllOriginClientIO, and goes with nothing that trims journals. Absent, the request is
	// refused.
	AllOriginReplicaInspect bool `json:"all_origin_replica_inspect,omitempty"`
	// AllOriginReplicaResync lets an operator have a replica that is far behind fetch A's
	// newest checkpoint (hb5; replicaresync.go), and lets this node fetch one; needs
	// AllOriginRetirement. Every node of the cluster sets it, or none. Absent, the request is
	// refused and no node fetches one.
	AllOriginReplicaResync bool `json:"all_origin_replica_resync,omitempty"`
	// AllOriginTransactions lets A decide transactions beside the writes of all nodes (r15;
	// transactions.go); needs AllOriginClientIO. Every node of the cluster sets it, or none: one
	// with it and one without it hold no session. Once on it stays on for that volume. Absent,
	// nothing of it is built.
	AllOriginTransactions bool `json:"all_origin_transactions,omitempty"`
	// AllOriginTakeover lets this node answer the asks of a takeover (ad5, T6;
	// docs/spec/Takeover/12-participant-messages.md); needs AllOriginRetirement,
	// AllOriginReadiness and the etcd keys. What a step stops only a successor ends, and
	// nothing makes one yet: not for a volume that matters. A node whose promise floor
	// closed its authority, or is not complete, runs on under none and says why
	// (takeoverstart.go). Absent, no takeover session is taken, and such a start fails.
	AllOriginTakeover         bool   `json:"all_origin_takeover,omitempty"`
	AllOriginTakeoverEtcdCert string `json:"all_origin_takeover_etcd_cert,omitempty"` // of the controller (takeoverrights.go)
	AllOriginTakeoverEtcdKey  string `json:"all_origin_takeover_etcd_key,omitempty"`
	AllOriginEtcdGate         bool   `json:"all_origin_etcd_gate,omitempty"` // P7's gate (etcdgate.go, ad5 T13); on every node or on none
	// AllOriginRestored lets this node install an authority that begins with a snapshot set (or3; docs/design/Rollback-in-the-daemon.md), and names its
	// journal after its launch. On every node or on none.
	AllOriginRestored bool `json:"all_origin_restored,omitempty"`
	// With both a takeover goes on behind D5 (takeoverfence.go, ad5 T12); on every node from its first start on, or on none.
	AllOriginTakeoverFenceDir    string `json:"all_origin_takeover_fence_dir,omitempty"`
	AllOriginTakeoverGuestLaunch string `json:"all_origin_takeover_guest_launch,omitempty"`
	// PassPeriodMS is the period of the store's background checksum pass
	// in milliseconds (g55, storage step S4a A6). The pass is always on;
	// zero takes the default of 24 h. At least 10 ms.
	PassPeriodMS int64 `json:"pass_period_ms,omitempty"`
	// The NFS front-end keys (task 855, NFS5; nfskeys.go), each off by
	// default and read only by nfs-serve: one private listen address and
	// port, the one allowed client address, the explicit reviewed volume
	// budget (internal/nfsbudget) and an optional connection limit.
	NFSListen         string `json:"nfs_listen,omitempty"`
	NFSClient         string `json:"nfs_client,omitempty"`
	NFSLogicalBytes   int64  `json:"nfs_logical_bytes,omitempty"`
	NFSMaxConnections int    `json:"nfs_max_connections,omitempty"`
	// NFSUnpinnedReads lets LOOKUP and READ take their references without a
	// durable pin (task 3d5), off by default; it needs the NFS keys.
	NFSUnpinnedReads bool `json:"nfs_unpinned_reads,omitempty"`
	// NFSCSI names the CSI publication file (task sa5, nfscsi.go), off by
	// default; it needs the NFS keys. Set, nfs-serve serves the volume only
	// while the host's stage records and claim allow it.
	NFSCSI string `json:"nfs_csi,omitempty"`
	// Extra whole-volume views live beside nfs_listen. Even when the CSI
	// file is unreadable, refuse-all must know every mounted port.
	NFSViews []csiView `json:"nfs_views,omitempty"`
	// NFSReadyTimeoutMS bounds the time that nfs-supervise gives nfs-serve to
	// become ready (task ta5); zero takes the default of 2 min.
	NFSReadyTimeoutMS int64 `json:"nfs_ready_timeout_ms,omitempty"`
	// NFSRestartAfterKill lets nfs-supervise start a daemon again by itself, once, that was
	// killed from outside, and nfs-serve tell it what speaks against that (task mc5,
	// supervise_restart.go); off by default, needs NFSCSI.
	NFSRestartAfterKill bool `json:"nfs_restart_after_kill,omitempty"`
	// Metrics serves the read-only metrics operation on the admin socket
	// (p15, metrics.go), off by default; with AllOrigin it needs AllOriginAdmin.
	Metrics bool `json:"metrics,omitempty"`
	// Trim lets the journal drop what a checkpoint covers (task rc5, trim.go), off
	// by default; serve, mount and nfs-serve read it. It excludes AllOrigin and the
	// data an earlier replication left in ControlDir.
	Trim bool `json:"trim,omitempty"`
	// RemoveOldWorkspaces lets nfs-serve remove what earlier starts without Trim left behind
	// (task fl5, oldworkspaces.go), off by default: it deletes, and nothing undoes that. It
	// needs the NFS keys and excludes Trim, whose starts leave nothing.
	RemoveOldWorkspaces bool `json:"remove_old_workspaces,omitempty"`
}

type nodeIdentity struct {
	FormatVersion int    `json:"format_version"`
	NodeID        string `json:"node_id"`
}

type volumeIdentity struct {
	FormatVersion      int    `json:"format_version"`
	Profile            string `json:"profile"`
	NodeID             string `json:"node_id"`
	VolumeID           string `json:"volume_id"`
	Generation         string `json:"generation"`
	Configuration      string `json:"configuration"`
	RootAllocation     string `json:"root_allocation"`
	FixturePartner     string `json:"fixture_partner"`
	FixtureAsync       string `json:"fixture_async"`
	OwnerIncarnation   string `json:"owner_incarnation"`
	PartnerIncarnation string `json:"partner_incarnation"`
}

func loadConfig(ctx context.Context, name string) (Config, error) {
	return loadConfigMode(ctx, name, 3)
}

// Status admission must never traverse the active self-client FUSE mount.
func loadStatusConfig(ctx context.Context, name string) (Config, error) {
	return loadConfigMode(ctx, name, 1)
}

// loadExportConfig looks at no administrative path: the export supervisor must know
// its address also if a parent directory is missing or its disk hangs.
func loadExportConfig(ctx context.Context, name string) (Config, error) {
	return loadConfigMode(ctx, name, 0)
}

// loadConfigMode looks up the first onDisk of control_dir, volume_dir and mountpoint.
func loadConfigMode(ctx context.Context, name string, onDisk int) (Config, error) {
	var c Config
	if err := ctx.Err(); err != nil {
		return c, err
	}
	if err := readJSON(name, &c); err != nil {
		return c, fmt.Errorf("configuration: %w", err)
	}
	if c.FormatVersion != formatVersion {
		return c, fmt.Errorf("unsupported configuration format %d", c.FormatVersion)
	}
	for _, id := range []string{c.NodeID, c.VolumeID} {
		if _, err := fsapi.ParseUUID(id); err != nil {
			return c, err
		}
	}
	if err := checkAdminPaths(c, onDisk); err != nil {
		return c, err
	}
	if c.PassPeriodMS != 0 && (c.PassPeriodMS < 10 || c.PassPeriodMS > 365*24*3600*1000) {
		return c, fmt.Errorf("pass_period_ms out of range: %d", c.PassPeriodMS)
	}
	if err := checkAllOrigin(c, onDisk < 3); err != nil {
		return c, err
	}
	if err := checkMetricsKey(c); err != nil {
		return c, err
	}
	if err := checkTrimKey(ctx, c, onDisk); err != nil {
		return c, err
	}
	_, err := nfsSettingsOf(c)
	return c, err
}

// checkAdminPaths checks control_dir, volume_dir and mountpoint, and looks up the
// first onDisk of them.
func checkAdminPaths(c Config, onDisk int) error {
	paths := []string{c.ControlDir, c.VolumeDir, c.Mountpoint}
	for i, p := range paths {
		if !filepath.IsAbs(p) || filepath.Clean(p) != p || p == "/" {
			return fmt.Errorf("path must be clean, absolute and below root: %q", p)
		}
		if i < onDisk {
			if err := checkPath(p, true); err != nil {
				return err
			}
		}
		for _, other := range paths[:i] {
			if containsPath(p, other) || containsPath(other, p) {
				return fmt.Errorf("administrative paths overlap: %s and %s", p, other)
			}
		}
	}
	return nil
}

// configSockets are the unix sockets that the daemon of c binds in control_dir
// and that its client commands dial. An all-origin configuration is served by
// replication-serve alone, which binds one only with all_origin_admin; every
// other configuration has the admin socket of its volume. A new socket of the
// daemon belongs here (internal/sockpath, sites_test.go).
func configSockets(c Config) []string {
	switch {
	case !c.AllOrigin:
		return []string{socketPath(c)}
	case c.AllOriginAdmin:
		return []string{filepath.Join(c.ControlDir, serveAdminSocket)}
	}
	return nil
}

// withSockets is for the commands that bind or dial a socket of the daemon
// (commandAsks): it takes a loader's result and adds checkSocketPaths. Every
// other command reads the same configuration without it, so that a volume in
// a directory that is too long to serve can still be looked at and repaired.
func withSockets(c Config, err error) (Config, error) {
	if err != nil {
		return c, err
	}
	return c, checkSocketPaths(c)
}

// socketWarning is the line of volume-init, which goes on in a control_dir that
// is too long: the volume can be made, looked at and repaired there, not served.
func socketWarning(c Config) string {
	err := checkSocketPaths(c)
	if err == nil {
		return ""
	}
	return fmt.Sprintf("warning: no daemon can serve this volume here: %v\n", err)
}

// nodeSocketWarning is the line of node-init, which knows no configuration: it
// counts the longest socket of a daemon, the admin socket of a volume.
func nodeSocketWarning(dir string) string {
	return socketWarning(Config{ControlDir: dir, VolumeID: strings.Repeat("0", 36)})
}

// checkSocketPaths refuses a control_dir whose longest socket bind would refuse
// (task il5). It looks at no disk: bind counts the bytes of the path as it is
// written here, and control_dir is absolute and clean.
func checkSocketPaths(c Config) error {
	for _, name := range configSockets(c) {
		if err := sockpath.Check("control_dir", name); err != nil {
			return fmt.Errorf("%w (at most %d bytes for this configuration)", err, sockpath.Max-len(name)+len(c.ControlDir))
		}
	}
	return nil
}

func checkPath(name string, missingFinal bool) error {
	if !filepath.IsAbs(name) || filepath.Clean(name) != name || name == "/" {
		return fmt.Errorf("path must be clean, absolute and below root: %q", name)
	}
	parts := strings.Split(strings.TrimPrefix(name, "/"), "/")
	p := "/"
	for i, part := range parts {
		p = filepath.Join(p, part)
		st, err := os.Lstat(p)
		if missingFinal && i == len(parts)-1 && errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if !st.IsDir() {
			return fmt.Errorf("path component is not a real directory: %s", p)
		}
	}
	return nil
}

func containsPath(parent, child string) bool {
	return parent == child || strings.HasPrefix(child, parent+string(os.PathSeparator))
}

func privateDir(name string) error {
	if err := checkPath(name, false); err != nil {
		return err
	}
	var st unix.Stat_t
	if err := unix.Lstat(name, &st); err != nil {
		return err
	}
	if st.Mode != unix.S_IFDIR|0o700 || st.Uid != uint32(os.Geteuid()) {
		return fmt.Errorf("directory must be private mode 0700 and owned by daemon uid: %s", name)
	}
	return nil
}

// maxJSONFile bounds a private JSON file of this package.
const maxJSONFile = 64 << 10

// readPrivateFile reads a whole regular file of at most maxJSONFile bytes that
// only the daemon's own user can read or change.
func readPrivateFile(name string) ([]byte, error) {
	fd, err := unix.Open(name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(fd), name)
	defer func() { _ = f.Close() }()
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		return nil, err
	}
	if st.Mode != unix.S_IFREG|0o600 || st.Uid != uint32(os.Geteuid()) || st.Nlink != 1 || st.Size > maxJSONFile {
		return nil, fmt.Errorf("JSON file must be a private, singly linked, bounded regular file: %s", name)
	}
	raw, err := io.ReadAll(io.LimitReader(f, maxJSONFile+1))
	if err == nil && len(raw) > maxJSONFile { // it grew since
		err = fmt.Errorf("JSON must be at most 64 KiB: %s", name)
	}
	return raw, err
}

func readJSON(name string, dest any) error {
	fields, err := jsonFields(dest)
	if err != nil {
		return err
	}
	raw, err := readPrivateFile(name)
	if err != nil {
		return err
	}
	if !utf8.Valid(raw) {
		return fmt.Errorf("JSON must be valid UTF-8")
	}
	if err := checkJSONFields(raw, fields); err != nil {
		return err
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(dest); err != nil {
		return err
	}
	if err := d.Decode(new(any)); err != io.EOF {
		return fmt.Errorf("trailing JSON data")
	}
	return nil
}

// Check exact names before decoding. encoding/json matches tags without
// regard to case, permitting a later differently cased identity/path override.
func checkJSONFields(raw []byte, fields []string) error {
	d := json.NewDecoder(bytes.NewReader(raw))
	t, err := d.Token()
	if err != nil || t != json.Delim('{') {
		return fmt.Errorf("expected JSON object")
	}
	seen := make(map[string]bool)
	for d.More() {
		t, err := d.Token()
		if err != nil {
			return err
		}
		key, ok := t.(string)
		if !ok || seen[key] {
			return fmt.Errorf("duplicate or invalid JSON key %v", t)
		}
		if !slices.Contains(fields, key) {
			return fmt.Errorf("unknown JSON key %q; field names are case-sensitive", key)
		}
		seen[key] = true
		var v json.RawMessage
		if err := d.Decode(&v); err != nil {
			return err
		}
		if bytes.Equal(bytes.TrimSpace(v), []byte("null")) {
			return fmt.Errorf("null JSON field %q", key)
		}
		if key == "nfs_views" {
			if err := checkCSIViewsJSON(v); err != nil {
				return err
			}
		}
	}
	return nil
}

func jsonFields(dest any) ([]string, error) {
	switch dest.(type) {
	case *behaviorLayout:
		return []string{"format_version", "data_root", "journal_root", "control_root", "node_id", "volume_id"}, nil
	case *Config:
		return []string{"format_version", "node_id", "volume_id", "control_dir", "volume_dir", "mountpoint", "enable_test_hooks", "all_origin", "all_origin_authority", "all_origin_cluster", "all_origin_port",
			"all_origin_readiness", "all_origin_promises", "all_origin_promise_generation", "all_origin_etcd_endpoints", "all_origin_etcd_ca", "all_origin_etcd_cert", "all_origin_etcd_key", "all_origin_admin", "all_origin_transition", "all_origin_accept_loss", "all_origin_admin_policy", "all_origin_admin_recovery_dir", "all_origin_emergency", "all_origin_emergency_control", "all_origin_emergency_boot_gate", "all_origin_emergency_launch_id", "all_origin_emergency_apply", "all_origin_placement", "all_origin_snapshot_holder", "all_origin_snapshot_signer", "all_origin_snapshot_checkpoints", "all_origin_retention", "all_origin_client_io", "all_origin_nfs_lab", "all_origin_nfs_lab_mount", "all_origin_nfs_lab_restart", "all_origin_nfs_lab_takeover", "all_origin_nfs_lab_partner", "all_origin_nfs_lab_large", "all_origin_nfs_lab_listen", "all_origin_nfs_lab_client", "all_origin_nfs_lab_second_client", "all_origin_checkpoints", "all_origin_retirement", "all_origin_nameless_end", "all_origin_etcd_watch", "all_origin_replica_inspect", "all_origin_replica_resync", "all_origin_replication_interface", "all_origin_security_log", "all_origin_takeover", "all_origin_takeover_etcd_cert", "all_origin_takeover_etcd_key", "all_origin_etcd_gate", "all_origin_restored", "all_origin_transactions", "all_origin_takeover_fence_dir", "all_origin_takeover_guest_launch", "pass_period_ms",
			"nfs_listen", "nfs_client", "nfs_logical_bytes", "nfs_max_connections", "nfs_csi", "nfs_views", "nfs_ready_timeout_ms", "nfs_restart_after_kill", "nfs_unpinned_reads",
			"metrics", "trim", "remove_old_workspaces"}, nil
	case *csiFile:
		return append(csiFileFields, "shared_readers"), nil
	case *killedRecord:
		return killedRecordFields, nil
	case *nodeIdentity:
		return []string{"format_version", "node_id"}, nil
	case *volumeIdentity:
		return []string{"format_version", "profile", "node_id", "volume_id", "generation", "configuration", "root_allocation", "fixture_partner", "fixture_async", "owner_incarnation", "partner_incarnation"}, nil
	default:
		return nil, fmt.Errorf("unsupported local JSON schema %T", dest)
	}
}

// writeNewJSON writes value as the new private file name, durably. The file never
// shows unfinished: it is written under name.tmp and renamed. An existing one is
// refused and kept; name's directory has one writer.
func writeNewJSON(ctx context.Context, name string, value any) error {
	raw, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	return writeNew(ctx, name, append(raw, '\n'))
}

// syncDir makes the entries of a directory durable (a variable so a test can see
// the calls and fail one).
var syncDir = func(name string) error {
	f, err := os.Open(name)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	return f.Sync()
}

func freshID() (fsapi.UUID, error) {
	var id fsapi.UUID
	if _, err := io.ReadFull(rand.Reader, id[:]); err != nil {
		return id, err
	}
	id[6] = id[6]&15 | 64
	id[8] = id[8]&63 | 128
	return id, nil
}
