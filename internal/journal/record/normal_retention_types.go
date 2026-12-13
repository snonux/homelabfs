package record

// Normal 3.2 record kinds (minor 2) of the RC05 release/anchor addendum
// (docs/spec/Normal-format.md, "Release, anchor, policy and staging"). The
// numbers 32 and 33 are provisional and clear of the kinds parallel recovery
// tasks assign from 16 up; kinds 16 and 20..31 stay undefined holes (19 is
// RC04's loss kind, which shares minor 2). A 3.0 or 3.1 envelope never
// carries them.
const (
	NormalSourceReleaseKind uint16 = 32
	NormalReplicaPolicyKind uint16 = 33
)

// normalRetentionMinor is the HFSNREC minor version of the RC05 kinds.
const normalRetentionMinor uint16 = 2

// CategoryFloor states (CategoryFloor.State).
const (
	FloorNone    uint8 = 1
	FloorAt      uint8 = 2
	FloorUnknown uint8 = 3
)

// RetentionCategories is the number of E4 retention categories (tags 1..11).
const RetentionCategories = 11

// ReplicaPolicy policies and reasons.
const (
	PolicyIncremental      uint8 = 1
	PolicyBaselineRequired uint8 = 2

	PolicyReasonOperator       uint8 = 1
	PolicyReasonCapacity       uint8 = 2
	PolicyReasonAddedReplica   uint8 = 3
	PolicyReasonResyncComplete uint8 = 4
	PolicyReasonReassert       uint8 = 5
)

// CategoryFloor is one E4 category's floor for one stream: the lowest sequence
// that category still needs (FLOOR), nothing (NONE) or UNKNOWN. Floor is
// nonzero exactly for FLOOR.
type CategoryFloor struct {
	Category uint16 `wire:"enum=1:11"`
	State    uint8  `wire:"enum=1:3"`
	Floor    uint64
}

// StreamStart is the frozen suffix start of one stream under a
// BASELINE_REQUIRED policy.
type StreamStart struct {
	Stream OriginStream
	Start  uint64 `wire:"min=1"`
}

// SourceRelease is a holder's durable decision, in its own origin stream, to
// release frames 1..Through of Stream (its own stream or a copy it holds).
// It names the exact ref and the seal of the instance ending at Through, the
// closure checkpoint and lease that justify it, and all eleven floors. It
// grants nothing by itself; the trim order (RC20) and the anchor bind it.
type SourceRelease struct {
	Authority  Hash
	Stream     OriginStream
	Through    uint64 `wire:"min=1"`
	Last       NormalRef
	Index      uint64
	Seal       Hash
	Checkpoint Hash
	Lease      UUID
	Floors     []CategoryFloor `wire:"min=11,max=11,sort"`
}

// ReplicaPolicy is one frame of the per-(volume, replica) policy chain in the
// sequencer's stream (E3). REASSERT carries a predecessor forward after a
// promotion without changing its serial or policy fields.
type ReplicaPolicy struct {
	Authority  Hash
	Volume     UUID
	Replica    UUID
	Serial     uint64 `wire:"min=1"`
	Previous   *NormalRef
	Policy     uint8 `wire:"enum=1:2"`
	Reason     uint8 `wire:"enum=1:5"`
	Approval   Hash
	Checkpoint *Hash
	Suffix     []StreamStart `wire:"max=4096,sort"`
}
