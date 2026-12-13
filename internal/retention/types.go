package retention

import (
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/delivery"
)

// Category names one retention dependency.
type Category uint8

// Retention categories. Origin and Replica come from durable evidence,
// Recovery from RecoveryHolds; the pin categories CatchUp through PITR must
// each be surveyed (Input.Surveyed) even when they hold no pin. Inventory and
// Window qualify the stream itself. Checkpoint and Membership exist only to
// carry the E4 wire tags 10 and 11 (category_map.go); they are not pin
// categories of the calculator yet.
const (
	CategoryOrigin Category = iota + 1
	CategoryReplica
	CategoryCatchUp
	CategoryTransfer
	CategoryRecovery
	CategoryHome
	CategoryTransaction
	CategoryResult
	CategorySnapshot
	CategoryBackup
	CategoryPITR
	CategoryInventory
	CategoryWindow
	CategoryCheckpoint
	CategoryMembership
)

// PinCategories are the categories that Input.Surveyed must list.
var PinCategories = []Category{
	CategoryCatchUp, CategoryTransfer, CategoryHome, CategoryTransaction,
	CategoryResult, CategorySnapshot, CategoryBackup, CategoryPITR,
}

var categoryNames = map[Category]string{
	CategoryOrigin: "origin", CategoryReplica: "replica", CategoryCatchUp: "catch-up",
	CategoryTransfer: "transfer", CategoryRecovery: "recovery", CategoryHome: "home",
	CategoryTransaction: "transaction", CategoryResult: "result", CategorySnapshot: "snapshot",
	CategoryBackup: "backup", CategoryPITR: "pitr", CategoryInventory: "inventory",
	CategoryWindow: "window", CategoryCheckpoint: "checkpoint", CategoryMembership: "membership",
}

func (c Category) String() string {
	if n, ok := categoryNames[c]; ok {
		return n
	}
	return "unknown-category"
}

// Segment is one durable source segment of a stream: frames First..Last
// (inclusive), Bytes on disk, written from FirstAt. Only a Closed segment
// may be reclaimed; ClosedAt feeds the safety window.
type Segment struct {
	Stream            record.OriginStream
	First, Last       uint64
	Bytes             int64
	Closed            bool
	FirstAt, ClosedAt time.Time
}

// Release is an origin's protected source release: verified durable
// replacements cover every obligation of the stream through Through.
type Release struct {
	Stream  record.OriginStream
	Through uint64
}

// Pin keeps Stream from sequence From on. From == 0 is an unknown position
// and blocks the stream. ID names the holder for reporting.
type Pin struct {
	Category Category
	Stream   record.OriginStream
	From     uint64
	ID       string
}

// RecoveryHolds supplies the active recovery holds of a volume (for example
// the internal/recovery machine's per-closure holds). An error is unknown and
// blocks every stream; every returned pin counts as CategoryRecovery.
type RecoveryHolds interface {
	RecoveryHolds(volume record.UUID) ([]Pin, error)
}

// Window is the safety window kept beyond Keep: Frames more sequences, and
// any segment closed less than Age before Now. Zero keeps nothing extra.
type Window struct {
	Frames uint64
	Age    time.Duration
}

// Capacity describes the journal dataset. Free is Total-Used; Reserve is held
// for checkpoint and recovery metadata; MaxRecord is the largest single
// admission; ThrottleMargin is the free space above the reserve and one
// MaxRecord below which admission is throttled.
type Capacity struct {
	Total, Used, Reserve, MaxRecord, ThrottleMargin int64
}

// Queue is one replica's async sender RAM queue: Bytes queued and its hard
// Limit and HighWater (0 means Limit).
type Queue struct {
	Replica                 record.Launch
	Bytes, Limit, HighWater int64
}

// Input is the complete evidence for one volume.
type Input struct {
	Now      time.Time
	Delivery delivery.Input
	Segments []Segment
	Releases []Release
	Pins     []Pin
	Surveyed []Category
	Holds    RecoveryHolds
	Window   Window
	Capacity Capacity
	Queues   []Queue
}

// Reason explains why a stream keeps a prefix or why reclamation is blocked.
// Unknown marks blocking evidence; otherwise Keep is the first sequence the
// dependency retains. Stream is zero for a volume-wide reason.
type Reason struct {
	Category Category
	Stream   record.OriginStream
	Replica  record.Launch
	ID       string
	Keep     uint64
	Unknown  bool
	Detail   string
}

// StreamReport is the retention result of one stream. Keep is the first
// sequence any dependency still needs (1 when Blocked). ReclaimThrough is the
// last sequence of the reclaimable segment prefix (0 for none). Oldest is the
// first retained sequence and OldestAge its age at Now.
type StreamReport struct {
	Stream           record.OriginStream
	Keep             uint64
	Blocked          bool
	Reclaimable      []Segment
	ReclaimThrough   uint64
	ReclaimableBytes int64
	RetainedBytes    int64
	Oldest           uint64
	OldestAge        time.Duration
}

// ReplicaBacklog totals the bytes awaiting one replica (sum of BytesBehind).
type ReplicaBacklog struct {
	Replica     record.Launch
	BytesBehind int64
}

// Position is the overall oldest retained frame.
type Position struct {
	Stream   record.OriginStream
	Sequence uint64
	Age      time.Duration
}

// Level is the admission backpressure signal.
type Level uint8

// Admission levels.
const (
	LevelAdmit Level = iota + 1
	LevelThrottle
	LevelPause
)

func (l Level) String() string {
	switch l {
	case LevelAdmit:
		return "admit"
	case LevelThrottle:
		return "throttle"
	case LevelPause:
		return "pause"
	}
	return "unknown-level"
}

// Backpressure is the admission signal and its causes.
type Backpressure struct {
	Level   Level
	Reasons []string
}

// Report is the deterministic result; every slice is sorted.
type Report struct {
	Streams          []StreamReport
	Lag              []delivery.Lag
	Backlog          []ReplicaBacklog
	Oldest           *Position
	ReclaimableBytes int64
	RetainedBytes    int64
	Reasons          []Reason
	Backpressure     Backpressure
}
