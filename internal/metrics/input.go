package metrics

import (
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/placement/count"
	"git.buetow.org/homelabfs/internal/recovery"
	"git.buetow.org/homelabfs/internal/retention"
)

// Bounds of one volume reply (Observability.md, "Host bound", "Series
// budget", and the 1 MiB bound of the metrics operation's JSON reply).
const (
	DefaultOriginCap    = 16
	DefaultSeriesBudget = 2048
	MaxReplyBytes       = 1 << 20
	overflowOrigin      = "_overflow"
)

// Config overrides the bounds; zero selects the default. Tests use smaller
// values; the daemon uses the defaults.
type Config struct {
	OriginCap, SeriesBudget, ReplyBytes int
}

func (c Config) withDefaults() Config {
	if c.OriginCap <= 0 {
		c.OriginCap = DefaultOriginCap
	}
	if c.SeriesBudget <= 0 {
		c.SeriesBudget = DefaultSeriesBudget
	}
	if c.ReplyBytes <= 0 || c.ReplyBytes > MaxReplyBytes {
		c.ReplyBytes = MaxReplyBytes
	}
	return c
}

// Drops is the cumulative homelabfs_metrics_dropped_series_total state of
// one volume. The caller keeps one per volume for the daemon lifetime and
// passes it to every Exposition call, which adds the series it dropped.
type Drops struct {
	OriginCap, SeriesBudget, ReplyBound uint64
}

// BuildInfo is the daemon's build identity.
type BuildInfo struct {
	Version, GoVersion string
}

// VolumeInput is one immutable published snapshot of one volume. A nil source
// emits none of its families: absent, never zero. Origins is the closure's
// installed admitted set S in registry order; it ranks origins for the
// origin cap. Admin supplies normal_publication for build_info. OperationAge
// is how long the volume's worker has been in its present operation, 0 when
// idle; FrontendServing whether the daemon's NFS front end admits calls; nil
// for a daemon that has none. GuestRefused is whether the last CSI Stage was refused
// because its guest was not proved; nil without guest_vm. ServingAdmitted belongs to
// Recovery: whether the node admits serving now.
type VolumeInput struct {
	Volume          record.UUID
	Origins         []record.UUID
	Build           BuildInfo
	Admin           *admin.Status
	SnapshotAge     *time.Duration
	OperationAge    *time.Duration
	FrontendServing *bool
	GuestRefused    *bool
	Recovery        *recovery.Status
	ServingAdmitted bool
	PhaseAge        *time.Duration // absent until the snapshot carries the phase entry time
	Frontier        *FrontierSource
	Retention       *RetentionSource
	JournalsLeft    *JournalsLeft // nil without delivery between the nodes
	Placement       *PlacementSource
	Usage           admin.Usage // a nil member is not known
}

// FrontierSource is the node's NormalFrontier records of the volume, the
// open stream of each origin, and the node's current verified authority and
// sequencer. AuthorityChanges is the caller's cumulative change count.
type FrontierSource struct {
	Authority        record.Hash
	Sequencer        record.Launch
	AuthorityChanges uint64
	Open             []record.OriginStream
	Records          []record.NormalFrontier
}

// JournalsLeft is how many more journals fit within each bound of the node
// (normalnode.JournalsLeft). CheckpointRoom is nil without retention.
type JournalsLeft struct {
	Streams        int
	CheckpointRoom *int
}

// RetentionSource is one retention calculation: its input (for pins,
// surveyed categories, capacity, queues and the holder survey) and report.
type RetentionSource struct {
	Input  retention.Input
	Report retention.Report
}

// RequestKind is the request kind of Preferred-owner.md:29-30.
type RequestKind uint8

// Request kinds.
const (
	KindRead RequestKind = iota + 1
	KindLookup
	KindGetattr
	KindReaddir
	KindAccess
	KindMutation
	KindTransaction
	KindSync
)

var kindNames = []string{"", "read", "lookup", "getattr", "readdir", "access", "mutation", "transaction", "sync"}

func (k RequestKind) String() string {
	if k >= KindRead && k <= KindSync {
		return kindNames[k]
	}
	return ""
}

// RequestTotal is a cumulative original-request count of one (origin, kind)
// at this daemon's frontend. The SN15 counter counts per closure and bucket
// only; the per-kind totals come from the frontend admission wiring (W-tasks)
// at the same counting point.
type RequestTotal struct {
	Origin record.UUID
	Kind   RequestKind
	Total  uint64
}

// IncompleteReason labels homelabfs_placement_incomplete_total.
type IncompleteReason uint8

// Incomplete-window reasons (Observability.md).
const (
	IncompleteCounterSaturated IncompleteReason = iota + 1
	IncompleteMissingIdentity
	IncompleteDedupBudget
	IncompleteLateReport
	IncompleteStaleReport
	IncompleteRestart
	IncompleteClockTolerance
)

var incompleteNames = []string{"", "counter_saturated", "missing_identity", "dedup_budget", "late_report", "stale_report", "restart", "clock_tolerance"}

// RejectReason labels homelabfs_placement_summaries_rejected_total.
type RejectReason uint8

// Summary rejection reasons (Observability.md).
const (
	RejectOldIncarnation RejectReason = iota + 1
	RejectChangedManifest
	RejectReplayed
	RejectFuture
	RejectMalformed
)

var rejectNames = []string{"", "old_incarnation", "changed_manifest", "replayed", "future", "malformed"}

// Dedup is the counter's live identity count and credit.
type Dedup struct{ Entries, Limit int }

// PlacementSource is the SN15 placement state of the volume's closure.
// Round is the last closed collection round. Window must hold exactly the
// accepted summaries whose frame hashes are in Round.Summaries (the caller
// keeps the decoded summaries it offered to the collector); the sender launch
// names the host, and a host with more than one summary is incomplete.
// count.Summary carries no frame hash, so Exposition cannot re-check this.
// Incomplete and Rejected are cumulative counts.
type PlacementSource struct {
	Requests      []RequestTotal
	Round         *count.Round
	Window        []count.Summary
	Incomplete    map[IncompleteReason]uint64
	Rejected      map[RejectReason]uint64
	Dedup         *Dedup
	Confirmations *int
	Preferred     *record.UUID
}
