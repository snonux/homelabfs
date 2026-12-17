// Package nfsbudget is the reviewed volume budget for NFS-served disposable
// volumes (task e55, NFS11). It is off by default: nothing uses it unless a
// caller asks for it explicitly. The 4 MiB controlled profile
// (internal/daemoncli serviceConfig, OpenControlled, internal/controlledruntime)
// does not use this package and is unchanged.
//
// A logical budget alone is not enough. Unlinked, unpinned orphans keep
// counting until an authorized reclaim (docs/lab/D45-1-enospc.md), the owner
// journal is never retired, and a restart replays the whole journal into
// memory, bounded by the service's Apply limits (64 MiB and 4096 frames by
// default). The service refuses writes once the journal reaches that replay
// bound, so with only Limits.LogicalBytes raised every byte ever written
// (overwrites included) counts against 64 MiB of journal and a larger budget
// cannot be reached. Measured on 2026-12-17 (task e55): 128 MiB logical, 512
// KiB writes, NOSPC at write 127 (about 63.5 MiB). Apply sets the journal,
// replay-memory and storage limits from the logical budget, and Check refuses
// any configuration where they do not match.
package nfsbudget

import (
	"errors"
	"fmt"

	"git.buetow.org/homelabfs/internal/fsservice"
)

// Reviewed bounds. Changing any of them is a reviewed change to this file and
// its tests (budget_test.go pins every value).
const (
	// DefaultLogicalBytes is the default budget of an NFS-served volume.
	DefaultLogicalBytes int64 = 64 << 20
	// MinLogicalBytes keeps the G5 4 MiB mmap file possible on a fresh volume.
	MinLogicalBytes int64 = 4 << 20
	// MaxLogicalBytes is the refusal bound. The service itself allows 1 GiB;
	// this profile stops at 128 MiB so the replay memory below stays within
	// MemoryCeiling on a 2 GiB lab guest.
	MaxLogicalBytes int64 = 128 << 20
	// StepBytes: budgets are whole MiB.
	StepBytes int64 = 1 << 20
	// IOBytes is the per-request I/O size, as the existing profiles.
	IOBytes = 64 << 10
	// JournalFactor: the owner journal holds this many times the logical
	// budget. Overwrites, deletes and metadata all stay in the journal.
	JournalFactor = 4
	// SegmentBytes is the segment size the volume was created with
	// (daemoncli and nfsdev genesis both use 1 MiB).
	SegmentBytes int64 = 1 << 20
	// StorageOperations is the catalog's operation-receipt limit (the
	// storage default, set explicitly).
	StorageOperations = 16384
	// FramesPerOperation: a mutation journals a mutation and a commit frame,
	// an open handle a pin and a release.
	FramesPerOperation = 4
	// ReplayFrames bounds frames replayed at restart.
	ReplayFrames = StorageOperations * FramesPerOperation * 2
	// FrameOverheadBytes is the assumed in-memory cost per replayed frame on
	// top of its encoded bytes (decoded record, reference, slice headers).
	// ReplayMemoryBytes is an estimate built on it, not a measurement; it
	// must be measured before any gate uses a budget above 64 MiB.
	FrameOverheadBytes int64 = 512
	// CatalogBytes is the storage file bound (catalog, identities).
	CatalogBytes int64 = 16 << 20
	// MemoryCeiling bounds the budget's replay memory estimate.
	MemoryCeiling int64 = 768 << 20
	// ProgressBytes bounds the progress images one serving lifetime writes
	// to its workspace (the apply default, set explicitly). Since S4a (m55,
	// commit A2) an applied operation writes no image: only a controlled
	// suspend for the frozen 9p restart path publishes one, so this bound
	// no longer limits how many writes a serving lifetime takes (2,000
	// writes leave 0 images, TestNFS11F1Evidence).
	ProgressBytes int64 = 256 << 20
)

// ErrBudget marks every refusal from this package.
var ErrBudget = errors.New("nfsbudget: refused")

// Budget is an explicit logical budget for one NFS-served volume.
type Budget struct{ LogicalBytes int64 }

// Default returns the 64 MiB default budget.
func Default() Budget { return Budget{LogicalBytes: DefaultLogicalBytes} }

// New validates an explicit budget. Zero is refused: there is no implicit
// budget.
func New(logicalBytes int64) (Budget, error) {
	b := Budget{LogicalBytes: logicalBytes}
	return b, b.validate()
}

func (b Budget) validate() error {
	if b.LogicalBytes < MinLogicalBytes || b.LogicalBytes > MaxLogicalBytes || b.LogicalBytes%StepBytes != 0 {
		return fmt.Errorf("%w: logical budget %d bytes is outside %d..%d or not whole MiB", ErrBudget, b.LogicalBytes, MinLogicalBytes, MaxLogicalBytes)
	}
	return nil
}

// JournalBytes is the owner journal capacity that matches the budget.
func (b Budget) JournalBytes() int64 { return JournalFactor * b.LogicalBytes }

// ReplayMemoryBytes estimates the peak memory of a restart replay.
func (b Budget) ReplayMemoryBytes() int64 {
	return b.JournalBytes() + ReplayFrames*FrameOverheadBytes + CatalogBytes
}

// Apply sets the service, journal, replay and storage limits of c from the
// budget, then runs Check. c must be a disposable validation configuration
// whose segment size is unset or SegmentBytes; every other limit Apply sets
// must be unset or already equal, so no caller value is silently replaced.
func (b Budget) Apply(c *fsservice.Config) error {
	if err := b.validate(); err != nil {
		return err
	}
	set := func(name string, field *int64, want int64) error {
		if *field != 0 && *field != want {
			return fmt.Errorf("%w: %s is %d, the budget needs %d", ErrBudget, name, *field, want)
		}
		*field = want
		return nil
	}
	seti := func(name string, field *int, want int) error {
		v := int64(*field)
		if err := set(name, &v, int64(want)); err != nil {
			return err
		}
		*field = want
		return nil
	}
	segment := int64(c.Segment.MaximumBytes)
	segments := int(b.JournalBytes() / SegmentBytes)
	err := errors.Join(
		set("service logical bytes", &c.Limits.LogicalBytes, b.LogicalBytes),
		seti("service I/O bytes", &c.Limits.IOBytes, IOBytes),
		set("segment maximum bytes", &segment, SegmentBytes),
		set("journal bytes", &c.Segment.Recovery.Limits.Bytes, b.JournalBytes()),
		seti("journal segments", &c.Segment.Recovery.Limits.Segments, segments),
		set("replay bytes", &c.Apply.MaxBytes, b.JournalBytes()),
		seti("replay frames", &c.Apply.MaxFrames, ReplayFrames),
		set("progress bytes", &c.Apply.MaxProgressBytes, ProgressBytes),
		seti("storage operations", &c.Storage.Limits.Operations, StorageOperations),
		set("storage file bytes", &c.Storage.Limits.FileBytes, CatalogBytes),
	)
	if err != nil {
		return err
	}
	c.Segment.MaximumBytes = uint64(segment)
	return Check(*c)
}

// Check refuses a configuration whose limits do not match a valid budget.
// It reads only c and never fills defaults.
func Check(c fsservice.Config) error {
	b := Budget{LogicalBytes: c.Limits.LogicalBytes}
	if err := b.validate(); err != nil {
		return err
	}
	var problems []error
	bad := func(format string, args ...any) {
		problems = append(problems, fmt.Errorf("%w: "+format, append([]any{ErrBudget}, args...)...))
	}
	if c.Validation == nil || !c.Validation.Disposable {
		bad("only disposable validation volumes take an NFS budget")
	}
	if c.RequireControlledViews {
		// Controlled source capture holds every payload in memory; that
		// profile keeps its own 4 MiB canary.
		bad("controlled views keep the 4 MiB controlled profile")
	}
	if c.Limits.IOBytes != IOBytes {
		bad("service I/O bytes %d, want %d", c.Limits.IOBytes, IOBytes)
	}
	if int64(c.Segment.MaximumBytes) != SegmentBytes {
		bad("segment maximum bytes %d, want %d", c.Segment.MaximumBytes, SegmentBytes)
	}
	journal := c.Segment.Recovery.Limits.Bytes
	if journal < b.JournalBytes() || journal > int64(c.Segment.Recovery.Limits.Segments)*SegmentBytes {
		bad("journal %d bytes in %d segments does not hold %d x the budget", journal, c.Segment.Recovery.Limits.Segments, JournalFactor)
	}
	if c.Apply.MaxBytes < journal {
		bad("replay bound %d bytes is below the journal capacity %d: writes would stop before the journal is full", c.Apply.MaxBytes, journal)
	}
	if c.Apply.MaxFrames < c.Storage.Limits.Operations*FramesPerOperation || c.Storage.Limits.Operations < 1 {
		bad("replay frames %d do not cover %d storage operations", c.Apply.MaxFrames, c.Storage.Limits.Operations)
	}
	if c.Apply.MaxProgressBytes != ProgressBytes {
		bad("progress bytes %d, want %d", c.Apply.MaxProgressBytes, ProgressBytes)
	}
	if c.Storage.Limits.FileBytes != CatalogBytes {
		bad("storage file bytes %d, want %d", c.Storage.Limits.FileBytes, CatalogBytes)
	}
	if memory := c.Apply.MaxBytes + int64(c.Apply.MaxFrames)*FrameOverheadBytes + c.Storage.Limits.FileBytes; memory > MemoryCeiling {
		bad("replay memory estimate %d bytes is above the ceiling %d", memory, MemoryCeiling)
	}
	return errors.Join(problems...)
}
