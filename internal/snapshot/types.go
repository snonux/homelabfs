package snapshot

import "git.buetow.org/homelabfs/internal/journal/record"

// Kinds of the or3 range 24..27 (Normal-format.md kind registry). Kind 27
// stays reserved. The types and their wire rules are the HFSNREC union's
// (internal/journal/record/normal_snapshot_types.go).
const (
	BarrierKind = record.NormalSnapshotBarrierKind
	HoldAckKind = record.NormalSnapshotHoldAckKind
	ReleaseKind = record.NormalBackupReleaseKind
)

type (
	// Phase is the durable kind 24 phase. GATED and HELD live in RAM only.
	Phase = record.SnapshotPhase
	// Reason is the kind 24 abort reason; 0 is none.
	Reason = record.SnapshotReason
	// Mode is the kind 26 release mode.
	Mode = record.SnapshotReleaseMode
	// Floor is the SNAPSHOT (or BACKUP) floor of one stream.
	Floor = record.SnapshotFloor
	// Child is one descendant of a volume-parent snapshot.
	Child = record.SnapshotChild
	// InventoryRef names one record of the external transfer inventory.
	InventoryRef = record.InventoryRef
	// Barrier is kind 24 SnapshotBarrier.
	Barrier = record.SnapshotBarrier
	// HoldAck is kind 25 SnapshotHoldAck.
	HoldAck = record.SnapshotHoldAck
	// BackupRelease is kind 26.
	BackupRelease = record.BackupRelease
)

// Durable barrier phases.
const (
	PhaseRequested = record.SnapshotRequested
	PhaseCut       = record.SnapshotCutTaken
	PhaseReleased  = record.SnapshotReleased
	PhaseAborted   = record.SnapshotAborted
)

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

// Release modes.
const (
	ModeReplace = record.ReleaseReplace
	ModeDiscard = record.ReleaseDiscard
	ModeRetire  = record.ReleaseRetire
)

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
