// Package admin implements the private, local administrative control plane.
// Unix socket reachability is never sufficient authorization by itself.
package admin

import (
	"context"
	"encoding/json"
	"time"
)

const (
	protocolVersion = 1
	maxFrame        = 16 << 10
	maxConnections  = 16
	ioTimeout       = 2 * time.Second
)

// Level separates observation, test control and unimplemented recovery authority.
type Level uint8

const (
	Read Level = iota + 1
	Control
	Recovery
)

// Peer is a kernel-observed local process identity. Supported Linux and native
// FreeBSD amd64 credential ABIs include the kernel PID; unknown ABIs fail closed.
type Peer struct {
	UID uint32 `json:"uid"`
	GID uint32 `json:"gid"`
	PID *int32 `json:"pid,omitempty"`

	entrance bool // came in by the recovery entrance, where the daemon's user has no rights of its own
}

// Position preserves the entire journal identity; sequence is not a backing slot.
type Position struct {
	Volume        string `json:"volume"`
	Generation    string `json:"generation"`
	Configuration string `json:"configuration"`
	Epoch         uint64 `json:"epoch"`
	Sequence      uint64 `json:"sequence"`
}

// VolumeStatus describes observed local state. Nil replica progress means unknown.
type VolumeStatus struct {
	VolumeID          string    `json:"volume_id"`
	Generation        string    `json:"generation"`
	State             string    `json:"state"`
	WaitReason        string    `json:"wait_reason"`
	Profile           string    `json:"profile"`
	NormalPublication bool      `json:"normal_publication"`
	SourcePosition    *Position `json:"source_position"`
	AppliedPosition   *Position `json:"applied_position"`
	BackingSlots      uint64    `json:"backing_slots"`
	// PassOverdue is the overdue alert of the last background pass (too
	// long, or the catalog check skipped too many passes in a row);
	// CatalogChecksSkipped counts those consecutive skips (S4b).
	PassOverdue          bool `json:"pass_overdue"`
	CatalogChecksSkipped int  `json:"catalog_checks_skipped"`
	// KeptReservations counts the reservation files whose removal failed or
	// was not synced since this start; they count against the reservation
	// limit until a later start removes them (task vb5).
	KeptReservations int       `json:"kept_reservations"`
	SyncPosition     *Position `json:"sync_position"`
	AsyncPosition    *Position `json:"async_position"`
	// WritesRefused is why every write gets NO_SPACE since the start:
	// dataset-full, size-mismatch or truncate-failed; absent otherwise.
	WritesRefused string `json:"writes_refused,omitempty"`
	// History is absent unless the daemon's metrics key is set, and for a
	// daemon without a volume worker.
	History *HistoryUse `json:"history,omitempty"`
}

// Status contains local daemon observations, not distributed readiness evidence.
type Status struct {
	NodeID           string         `json:"node_id"`
	Volumes          []VolumeStatus `json:"volumes"`
	EnabledFaults    []string       `json:"enabled_faults"`
	TestHooksEnabled bool           `json:"test_hooks_enabled"`
	// Formation is there only in the launch that began an ordered first formation.
	Formation *OrderedFormation `json:"ordered_formation,omitempty"`
}

// OrderedFormation is how far this node sees its first formation. Waits is what it lacks, or why it ended, and empty once
// this node has told that it serves.
type OrderedFormation struct {
	ID     string `json:"formation_id"`
	Formed bool   `json:"formed"`
	Waits  string `json:"waits,omitempty"`
}

// Request is one bounded versioned JSON line. No caller-supplied identity is used.
type Request struct {
	Version            int    `json:"version"`
	Operation          string `json:"operation"`
	Fault              string `json:"fault,omitempty"`
	Enabled            bool   `json:"enabled,omitempty"`
	ExpectedNode       string `json:"expected_node,omitempty"`
	ExpectedVolume     string `json:"expected_volume,omitempty"`
	ExpectedGeneration string `json:"expected_generation,omitempty"`
}

// Response is a single bounded reply; status is present only on successful
// status reads, replication lag only on successful lag reads (R21),
// readiness only on successful readiness reads (R22) and transitions only on
// successful transition reads (W1) and nfs only on successful nfs reads
// (task 855) and placement only on successful placement reads (W6); loss
// carries a served loss operation's reply (W2) and
// snapshot a served snapshot barrier operation's (W10).
type Response struct {
	Version        int             `json:"version"`
	Error          string          `json:"error,omitempty"`
	Status         *Status         `json:"status,omitempty"`
	ReplicationLag *ReplicationLag `json:"replication_lag,omitempty"`
	Readiness      *Readiness      `json:"readiness,omitempty"`
	Transitions    *Transitions    `json:"transitions,omitempty"`
	NFS            *NFS            `json:"nfs,omitempty"`
	Placement      *Placement      `json:"placement,omitempty"`
	Loss           *LossReply      `json:"loss,omitempty"`
	// Emergency is the reply of a served emergency operation (EW1).
	Emergency json.RawMessage `json:"emergency,omitempty"`
	Snapshot  *SnapshotReply  `json:"snapshot,omitempty"`
	// BackupRelease is the reply of a served backup-release (ab5).
	BackupRelease *BackupReleaseReply `json:"backup_release,omitempty"`
	// CSIClaim is the reply of a served csi-claim-provision (yb5).
	CSIClaim *CSIClaim `json:"csi_claim,omitempty"`
	// CSIRefused is the reply of a served csi-refused-end (fc5).
	CSIRefused *CSIRefusedEnded `json:"csi_refused,omitempty"`
	// ReplicaInspection is there only for a served replica-inspect without an error.
	ReplicaInspection *ReplicaInspection `json:"replica_inspection,omitempty"`
	// ReplicaResync is there only for a served replica-resync without an error.
	ReplicaResync *ReplicaResync `json:"replica_resync,omitempty"`
	// Transaction is there only for a served transaction without an error (r15).
	Transaction *Transaction `json:"transaction,omitempty"`
	// TakeoverPlan is the reply of a served takeover-plan (ad5, T3).
	TakeoverPlan *TakeoverPlan `json:"takeover_plan,omitempty"`
	// TakeoverCommand is the reply of a served takeover-start, takeover-end, etcd-accept or takeover-floors (ad5).
	TakeoverCommand *TakeoverReply `json:"takeover_command,omitempty"`
	metrics         []byte         // a served metrics read (metrics.go), sent as it is
}

// Event records the peer and exact target before and after control requests.
type Event struct {
	Time               time.Time `json:"time"`
	Peer               Peer      `json:"peer"`
	NodeID             string    `json:"node_id"`
	VolumeID           string    `json:"volume_id"`
	Generation         string    `json:"generation"`
	Operation          string    `json:"operation"`
	Fault              string    `json:"fault,omitempty"`
	Enabled            bool      `json:"enabled"`
	Outcome            string    `json:"outcome"`
	ExpectedNode       string    `json:"expected_node,omitempty"`
	ExpectedVolume     string    `json:"expected_volume,omitempty"`
	ExpectedGeneration string    `json:"expected_generation,omitempty"`
	// Snapshot is present only for a served snapshot operation (W10).
	Snapshot *SnapshotAudit `json:"snapshot,omitempty"`
	// CSIRefused is present only for a served csi-refused-end (fc5).
	CSIRefused *CSIRefusedAudit `json:"csi_refused,omitempty"`
	// Takeover is present only for a served takeover-start, takeover-end, etcd-accept or takeover-floors (ad5).
	Takeover *TakeoverAudit `json:"takeover,omitempty"`
	// ReplicaResync is present only for a served replica-resync (hb5).
	ReplicaResync *ReplicaResyncAudit `json:"replica_resync,omitempty"`
	// Transaction is present only for a served transaction (r15).
	Transaction *TransactionAudit `json:"transaction,omitempty"`
}

// Config supplies observations and narrowly scoped hooks. Recovery is
// denied but for the operations of Emergency and BackupRelease.
// Authorize is an additional restriction, never an expansion.
// Audit must durably record control requests or return an error before side effects.
// Callbacks must honor context; kernel file synchronization may remain uninterruptible.
// ReplicationLag, nil by default, admits the Read-level "replication-lag"
// observation (R21); nil leaves that name unrecognized, denied and audited.
// Readiness, nil by default, admits the Read-level "readiness" observation
// (R22) on the same terms, and Transition, nil by default, the Read-level
// "transition" observation (RC09 Status, W1), and NFS, nil by default, the
// Read-level "nfs" observation (task 855, NFS5), and Placement, nil by
// default, the Read-level "placement" observation (W6). Loss, nil by default,
// serves the accept-loss operations (W2, loss_serve.go); nil leaves them
// unrecognized, denied and audited, and keeps the admin1.0 frame bound.
type Config struct {
	SocketPath                   string
	NodeID, VolumeID, Generation string
	Status                       func(context.Context) (Status, error)
	Authorize                    func(Peer, Level) bool
	Audit                        func(context.Context, Event) error
	EnableTestHooks              bool
	ToggleFault                  func(context.Context, string, bool) error
	ReplicationLag               func(context.Context) (ReplicationLag, error)
	Readiness                    func(context.Context) (Readiness, error)
	Transition                   func(context.Context) (Transitions, error)
	NFS                          func(context.Context) (NFS, error)
	Placement                    func(context.Context) (Placement, error)
	Loss                         LossHandler
	// Emergency, nil by default, serves the operations it names (EW1,
	// emergency_serve.go); nil keeps the admin1.0 denial.
	Emergency EmergencyService
	// Snapshot, nil by default, serves the snapshot barrier operations (W10,
	// snapshot_serve.go); nil keeps the admin1.0 denial and frame bound.
	Snapshot SnapshotService
	// BackupRelease, nil by default, serves backup-release (ab5,
	// backup_release_serve.go); nil keeps the admin1.0 denial.
	BackupRelease *BackupReleaseHook
	// ProvisionClaim, nil by default, serves csi-claim-provision (yb5,
	// claim_serve.go) on a server without Loss, Emergency or Snapshot; nil keeps
	// the admin1.0 denial.
	ProvisionClaim func(context.Context) (CSIClaim, error)
	// EndRefused, nil by default, serves csi-refused-end (fc5, refused_serve.go) on the
	// same terms. It gets the stage, and whether its claim may be given up.
	EndRefused func(ctx context.Context, stage uint64, alone bool) error
	// Metrics, nil by default, admits the Read-level "metrics" operation
	// (p15, metrics.go) and returns its complete reply object; nil keeps the
	// admin1.0 denial.
	Metrics func(context.Context) ([]byte, error)
	// InspectReplica, nil by default, serves replica-inspect (replica_inspect.go), one at
	// a time and with a time limit of its own; nil keeps the admin1.0 denial.
	InspectReplica func(ctx context.Context, volume string, slot uint64) (ReplicaInspection, error)
	// RequestResync, nil by default, serves the Control-level replica-resync
	// (replica_resync.go), one at a time and with a time limit of its own; nil keeps the
	// admin1.0 denial. It gets the volume and the replica's node.
	RequestResync func(ctx context.Context, volume, replica string) (ReplicaResync, error)
	// Transact, nil by default, serves the Control-level transaction (transaction.go), one at a time and with a time limit of its own; nil keeps
	// the admin1.0 denial. An error is one from before anything was asked, or it is ErrUncertain.
	Transact func(ctx context.Context, peer Peer, r TransactionRequest) (Transaction, error)
	// TakeoverPlan, nil by default, serves the Read-level takeover-plan (ad5, T3,
	// takeover_plan.go). It only reads.
	TakeoverPlan func(context.Context, TakeoverPlanRequest) (TakeoverPlan, error)
	// Recovery, nil by default, opens the entrance of the recovery administrator (o15,
	// entrance.go).
	Recovery *RecoveryEntrance
	// TakeoverCommand, nil by default, serves takeover-start, takeover-end, etcd-accept and takeover-floors (ad5,
	// takeover_command.go); nil keeps the admin1.0 denial.
	TakeoverCommand TakeoverHook
}
