package snapshot

import "git.buetow.org/homelabfs/internal/journal/record"

// Kinds of the or3 range 24..27 (Normal-format.md kind registry). Kind 27
// stays reserved.
const (
	BarrierKind uint16 = 24
	HoldAckKind uint16 = 25
	ReleaseKind uint16 = 26
)

// Phase is the durable kind 24 phase. GATED and HELD live in RAM only.
type Phase uint8

// Durable barrier phases.
const (
	PhaseRequested Phase = iota + 1
	PhaseCut
	PhaseReleased
	PhaseAborted
)

var phaseNames = []string{"", "REQUESTED", "CUT", "RELEASED", "ABORTED"}

func (p Phase) String() string {
	if int(p) < len(phaseNames) && p > 0 {
		return phaseNames[p]
	}
	return "UNKNOWN"
}

// Terminal reports whether p ends a set.
func (p Phase) Terminal() bool { return p == PhaseReleased || p == PhaseAborted }

// Reason is the kind 24 abort reason; 0 is none.
type Reason uint8

// Abort reasons.
const (
	ReasonNone Reason = iota
	ReasonGateTimeout
	ReasonCutTimeout
	ReasonHoldTimeout
	ReasonOperator
	ReasonTransition
	ReasonAckRefused
	ReasonRestart
)

var reasonNames = []string{"", "gate-timeout", "cut-timeout", "hold-timeout", "operator", "transition", "ack-refused", "restart"}

func (r Reason) String() string {
	if int(r) < len(reasonNames) {
		return reasonNames[r]
	}
	return "unknown"
}

// Deadline caps of Backup-policy.md "Bounded defaults and owner decisions".
const (
	MaxGateMS = 30_000
	MaxCutMS  = 30_000
	MaxHoldMS = 120_000
)

// Bounds of the record arrays.
const (
	MaxCuts     = 64
	MaxFloors   = 4096
	MaxAcks     = 256
	MaxChildren = 64
)

// Floor is SnapshotFloor: the SNAPSHOT (or BACKUP) floor of one stream.
type Floor struct {
	Stream record.OriginStream
	Floor  uint64
}

// Child is SnapshotChild: one descendant of a volume-parent snapshot.
type Child struct {
	Dataset      string
	DatasetGUID  uint64
	SnapshotGUID uint64
}

// InventoryRef names one record of the external transfer inventory.
type InventoryRef struct {
	Sequence uint64
	Digest   record.Hash
}

// Barrier is kind 24 SnapshotBarrier. Every record of a set repeats the
// REQUESTED values Request through HoldMS. Checkpoint, Cuts and Floors are
// present exactly on CUT, Acks exactly on RELEASED and a non-zero Reason
// exactly on ABORTED (decided 2026-12-13 under the owner's delegation).
type Barrier struct {
	Closure, Set             record.UUID
	Phase                    Phase
	Previous                 *record.NormalRef
	Request, Allowlist, Plan record.Hash
	Authority                record.Hash
	GateMS, CutMS, HoldMS    uint32
	Checkpoint               *record.Hash
	Cuts                     []record.NormalCut
	Floors                   []Floor
	Acks                     []record.NormalRef
	Reason                   Reason
}

// HoldAck is kind 25 SnapshotHoldAck, the verified external hold-ack of one
// allowlist entry. Barrier names the set's CUT record.
type HoldAck struct {
	Closure, Set, Node record.UUID
	Barrier            record.NormalRef
	Dataset            string
	DatasetGUID        uint64
	Snapshot           string
	SnapshotGUID       uint64
	CreateTXG          uint64
	HoldTag            string
	Holder             string
	Children           []Child
	Entry              record.Hash
}

// Mode is the kind 26 release mode.
type Mode uint8

// Release modes.
const (
	ModeReplace Mode = iota + 1
	ModeDiscard
	ModeRetire
)

// BackupRelease is kind 26, the only record that drops a set's SNAPSHOT or
// BACKUP pins.
type BackupRelease struct {
	Closure, Set        record.UUID
	Mode                Mode
	Barrier             record.NormalRef
	SetDigest           *record.Hash
	Inventory           *InventoryRef
	Released, Installed []Floor
	Approval            *record.Hash
	Previous            *record.NormalRef
}
