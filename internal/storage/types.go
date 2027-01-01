package storage

import (
	"context"
	"io"
	"sync"
	"sync/atomic"

	"git.buetow.org/homelabfs/internal/failpoint"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/index"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Filesystem combines persistence and no-follow discovery on the same root.
type Filesystem interface {
	vfs.FS
	vfs.Discovery
}

// Limits bounds the admitted in-memory catalog and immutable file encoding/decoding.
// Zero fields select conservative defaults, not unlimited resources.
type Limits struct {
	Objects, Entries, Operations, Pins int
	FileBytes                          int64
}

// Closure gates every named home until the external coordinator completes all
// installations and the shared visibility barrier. Enter must authorize this
// exact protected operation, not merely lock a subset of participants. The
// returned function releases this call's gate reference; the coordinator retains
// its closure-wide gate on failure. No closure means foreign effects are refused.
type Closure interface {
	Enter(context.Context, Operation, []fsapi.UUID) (func(), error)
}

// Config specifies expected identity, bounded resources and external coordination.
// OwnerUID is the required administrative owner of both private roots and files.
type Config struct {
	Volume   fsapi.UUID
	Root     fsapi.ObjectID
	OwnerUID uint32
	Limits   Limits
	Random   io.Reader
	Closure  Closure
	// IntervalBytes is the interval size I that scales the layer's cut
	// triggers (design D7, S4b): zero is DefaultIntervalBytes.
	IntervalBytes int64
	// Reuse is storage step S5's switch (docs/design/Storage-core-S5-plan.md
	// 3 item 3, K2), off by default. Off: the index is a derived cache,
	// opened NoSync and rebuilt at every start, as at S4. On: the index
	// syncs every commit (K12), the committer fsyncs the interval's
	// payload files before its commit (C1, I2) and checks its journal mark
	// (C2), and Reopen may reuse the store across a restart (R1-R9).
	// Gated: not switched on outside tests before o55 (plan 8).
	Reuse bool
	// Trim is storage step S6's switch (plan 4 item 7, K2), off by
	// default; it requires Reuse. On: C3 raises the journal floor of each
	// commit to the previous record's next_floor when every holder lets
	// it go, and after the commit's reread (C5) the Trimmer unlinks the
	// closed segments at or below it (T2). Off: the floor of the last
	// record is carried unchanged (a trimmed volume stays anchored) and
	// nothing is unlinked. Gated like Reuse (plan 8).
	//
	// S6b (task m65): with a floor set the redo syncs the suffix first
	// (J0), writes a durable per-epoch L0, and merges a block that fails
	// its sums only when every kept byte is below L0, the pass's start
	// length and its earlier cuts, or is discarded later; each such block
	// is an acceptance record counted in RedoUnverified. Anything else
	// refuses, and with a floor set the start fails closed (no genesis).
	// Do not turn Trim on outside tests before o55 (S7) has passed
	// (Durability.md "Journal trim"); downgrade only after a clean stop.
	Trim bool
	// Holders are the floor holders C3 asks (S6, plan 2); nil: none.
	Holders []FloorHolder
	// Trimmer is T2 (S6): nil, or Trim off, unlinks nothing.
	Trimmer TrimmedJournal
	// Failpoints is the crash harness's registry (storagecrash, task a65):
	// the store hits its named points (failpoint.StorageNames) on it.
	// Production leaves it nil; only failpoint.NewForTesting can enable a
	// point, and a nil or disabled registry costs one load per point.
	Failpoints *failpoint.Registry
	// Logf, when set, logs a floored redo's acceptances before its redo
	// commit (S6b commit 7, recover.unverified-reported).
	Logf func(format string, args ...any)
}

// Descriptor permanently binds an allocation to its type and creation operation.
type Descriptor struct {
	Object   fsapi.ObjectID
	Kind     fsapi.Kind
	Creation fsapi.UUID
}

// Reference is one exact logical alias, including the name's incarnation.
type Reference struct {
	Parent   fsapi.ObjectID
	Name     string
	Revision uint64
}

// Parent is a directory's single logical parent relation (root points to itself).
type Parent struct {
	Revision      uint64
	Object        fsapi.ObjectID
	EntryRevision uint64
}

// Object contains authoritative metadata, home references and directory parent.
// References are sorted by parent then raw name. LedgerRevision is independent
// of metadata revision. A symlink is catalog text, never a native host symlink.
type Object struct {
	Descriptor     Descriptor
	Attr           fsapi.Attr
	Text           []byte
	LedgerRevision uint64
	References     []Reference
	Parent         *Parent
}

// Entry includes tombstones: Target is nil after removal but Revision is retained.
type Entry struct {
	Parent   fsapi.ObjectID
	Name     string
	Revision uint64
	Target   *fsapi.ObjectID
}

// ObjectChange replaces an exact object revision. Before zero means creation.
type ObjectChange struct {
	Before uint64
	After  Object
}

// EntryChange compares and replaces a complete name state; zero Before denotes
// an untouched name, not a removed name with a retained revision.
type EntryChange struct {
	Before Entry
	After  Entry
}

// Pin is a conservative protected home lifetime obligation. Released pins remain
// tombstones so an old pin cannot be resurrected with different identity.
type Pin struct {
	ID                      fsapi.UUID
	Object                  fsapi.ObjectID
	Generation, Incarnation fsapi.UUID
	Active                  bool
}

// PinChange compares a pin's complete previous state. Before nil creates it.
type PinChange struct {
	Before *Pin
	After  Pin
}

// Kind identifies the supported primitive, independently of native syscalls.
type Kind uint8

const (
	Create Kind = iota + 1
	Write
	Truncate
	Link
	Unlink
	Rename
	Mkdir
	Rmdir
	Symlink
	Setattr
	HandlePin
	HandleRelease
	Reclaim
)

// Operation is semantic local redo selected by a trusted apply layer. Changes
// are complete revisioned afterimages, not arithmetic deltas. Sequence is the
// next contiguous backing-apply slot in Position's immutable history; journal
// adapters map their complete ordered committed suffix to these slots. Payload
// effect is allowed only for Write/Truncate and names an exact home allocation.
// Reclaim additionally requires the caller's protected retention authorization;
// this backend never decides that a checkpoint, peer or snapshot can be dropped.
type Operation struct {
	ID           fsapi.UUID
	Position     fsapi.Position
	Kind         Kind
	Objects      []ObjectChange
	Entries      []EntryChange
	Pins         []PinChange
	Object       fsapi.ObjectID
	Offset       int64
	Data         []byte
	Size         int64
	Participants []fsapi.UUID
	// ExpectedRevision and ExpectedLedgerRevision guard protected reclamation.
	ExpectedRevision, ExpectedLedgerRevision uint64
}

// Receipt binds one applied slot to exact semantic bytes.
type Receipt struct {
	Sequence uint64
	ID       fsapi.UUID
	SHA256   [32]byte
}

// Payload identifies an exact clean baseline payload image.
type Payload struct {
	Object fsapi.ObjectID
	Size   int64
	SHA256 [32]byte
}

// Image is a bounded, deterministic clean local baseline. It retains allocations,
// entry tombstones, reference ledgers, pins and duplicate-operation receipts.
// It is not a distributed checkpoint or a substitute for journal acceptance.
type Image struct {
	Version  uint16
	Volume   fsapi.UUID
	Root     fsapi.ObjectID
	Position fsapi.Position
	Objects  []Object
	Entries  []Entry
	Pins     []Pin
	Retired  []Descriptor
	Receipts []Receipt
	Payloads []Payload
	// ReceiptFloor is the sequence at and below which Receipts has none any more. Only an
	// image of a logical view may have one (floored.go).
	ReceiptFloor uint64
	// NamelessEnd says that an object ends with its last name and that a removed name leaves
	// no trace (nameless.go). Only an image of a logical view may say so. Only a catalog of
	// EncodeMarked has it: whoever writes such an image in another way must say it beside the catalog.
	NamelessEnd bool
}

// Store serializes catalog publication and payload I/O. After an I/O error its
// read gate closes until clean recovery; no partial bytes can become visible.
// It must not be copied. Filesystems remain owned by the caller.
type Store struct {
	mu            sync.Mutex
	data, journal Filesystem
	config        Config
	position      fsapi.Position
	ready         bool
	// idx is the HFSIDX 2.0 index: the block checksums (bucket sum, written
	// by the worker) and the committed catalog (written by the committer);
	// a derived cache at S4, rebuilt at every start. digests caches one
	// digest per checksum group per regular file, so the payload digest
	// needs no payload read. guard is the sequence lock and open-group
	// table the background pass reads.
	idx     index.Index
	digests map[fsapi.ObjectID][][32]byte
	// cat is the catalog: the interval layers over idx (S4b). Before an
	// index is opened (and for pure validation and projection) it is over
	// an in-memory model index.
	cat   *layered
	guard *guard
	// lastApply is the time of the last applied operation (UnixNano), read
	// by the background pass to pause under load.
	lastApply atomic.Int64
	// committed is the last checkpoint record the committer wrote and
	// reread (nil before the first commit of this index): status reads it
	// without the store mutex.
	committed atomic.Pointer[index.Checkpoint]
	// payloadsSynced is the journal frame of the last cut whose payload files
	// C1 synced (PayloadsSynced). It decides nothing here.
	payloadsSynced atomic.Uint64
	// redo is set while a reused store redoes its journal suffix (S5,
	// R7): no cut, so the suffix is committed once, at its end (R8).
	redo bool
	// unsynced is set while a replay from the journal makes objects that
	// nothing relies on yet (ReplayObjects): ensureObject syncs none.
	unsynced bool
	// redoCommit marks the next cut as the recovery's one commit (R8):
	// C3 raises no floor for it and T2 skips it (S6, I7).
	redoCommit bool
	// anchorFloor is the floor that this commit takes (AnchorFloor), else zero.
	anchorFloor index.Mark
	// cutWanted makes the next applied operation cut (RequestCut, ub5).
	cutWanted bool
	// closeEnd is the journal end a clean stop names (CloseClean, S6b):
	// the final commit deletes the guard when its record names it.
	closeEnd uint64
	// rd is the durable L0 of a floored redo (S6b, redo_l0_store.go).
	rd redoL0
	// receiptFloor is the slot at and below which C4 deleted the receipts
	// and operation IDs (S6, B5, D3): the index holds receipts only in
	// (receiptFloor, slots]. Zero while nothing was deleted.
	receiptFloor uint64
	// namelessEnd is that of the image a projection works on; a real store never has it.
	namelessEnd bool
	// trims counts running T2 calls; trimMu runs them one at a time;
	// trimStopped refuses new ones (S6).
	trims       sync.WaitGroup
	trimMu      sync.Mutex
	trimStopped bool
	pass        passState
	hooks       struct {
		// afterWrite runs between a write's pwrite and the index update of
		// its checksums (tests of the sequence lock).
		afterWrite func(fsapi.ObjectID)
		// commit runs at the committer's named points (cut, commit-pages,
		// commit-meta, commit-reread, layer-dropped, hard-limit-wait).
		commit func(string)
	}
}
type entryKey struct {
	parent fsapi.ObjectID
	name   string
}
