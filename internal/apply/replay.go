package apply

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"sort"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/index"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/storage"
	"git.buetow.org/homelabfs/internal/workstats"
)

// Selection is an externally chosen complete committed history. Effects starts
// with VOLUME_INIT, followed by every selected COMMIT, committed INSTALL and
// protected HANDLE_PIN/HANDLE_RELEASE/RECLAIM in source order. Proof is opaque to
// this package; Authorizer must verify it, including all dependency closure and
// omitted candidates. A locally durable COMMIT or receipt alone is insufficient.
type Selection struct {
	Through record.FrameRef
	Effects []record.FrameRef
	Proof   []byte
	// Anchor (storage step S6) is the journal floor a trimmed history
	// starts after: a SEAL with the chain digest at it. Zero: the history
	// starts at genesis and Effects starts with VOLUME_INIT. Set: Effects
	// lists only the selected frames after it, and only Recover and the
	// Advance paths of a reused store accept it.
	Anchor index.Mark
}

// Authorization binds exact history bytes and the complete effect selection.
// HistorySHA256 includes every frame, including unselected candidates/structure.
type Authorization struct {
	Selection     Selection
	HistorySHA256 [32]byte
}

// Authorizer is the trusted replication/recovery boundary. Authorize must verify
// complete selection/protection, retained dependencies, authority and closure
// gates for this exact input. It must retain those gates throughout Replay.
// This package supplies no normal-mode commit or client acknowledgement policy.
type Authorizer interface {
	Authorize(context.Context, Authorization) error
}

// Boundary identifies a crash injection boundary. Hooks run synchronously and
// must not reenter Replay or mutate its files.
type Boundary string

const (
	// BeforeApply precedes each selected effect (genesis is already formatted).
	BeforeApply Boundary = "before_apply"
	// AfterApply follows catalog/payload installation. Applying an effect has
	// no durability barrier (storage step S4a). The boundaries below are
	// reached only when one image is published: all of them in
	// SuspendRestart; Resume publishes its baseline without EffectsDurable.
	AfterApply Boundary = "after_apply"
	// EffectsDurable follows SuspendRestart's Export: all payload/name barriers.
	EffectsDurable Boundary = "effects_durable"
	// ImageDurable follows immutable image file and parent barriers.
	ImageDurable Boundary = "image_durable"
	// BeforePublish follows pointer-file sync, before its rename over APPLIED.
	BeforePublish Boundary = "before_publish"
	// AfterRename follows pointer rename, before parent-directory sync.
	AfterRename Boundary = "after_rename"
	// AppliedDurable follows the final APPLIED parent-directory barrier.
	AppliedDurable Boundary = "applied_durable"
)

// Config admits a bounded replay into a new empty pair of private roots.
// Workspace is fresh per attempt, including failed/restarted attempts. Progress
// has its own exclusively owned private root; it is never a storage CURRENT.
type Config struct {
	Storage    storage.Config
	Workspace  fsapi.UUID
	Authorizer Authorizer
	MaxFrames  int
	MaxBytes   int64
	// MaxProgressBytes bounds immutable progress images written by one attempt:
	// since storage step S4a only the images of controlled suspends (one per
	// suspended cut) and of a Resume baseline; applying effects writes none.
	// The caller also admits aggregate space across retained failed attempts.
	MaxProgressBytes int64
	Hook             func(context.Context, Boundary) error
}

// Result is a locally installed view, still behind the caller's external gates.
// Applied is a source journal position; Store uses separate contiguous redo slots.
// Once returned, do not copy Result or call Advance concurrently; its Store is
// borrowed under the caller's read/apply/authority gates.
type Result struct {
	Store   *storage.Store
	Applied record.FrameRef
	Slots   uint64

	selection Selection
	history   history
	config    Config
	progress  storage.Filesystem
	used      int64
	blocked   bool
	archive   []segment.Entry
	// seen is the effect identity of every selected operation, kept by
	// applyNew so AdvanceAppended need not recompute it (nil: rebuild).
	seen map[fsapi.UUID][32]byte
}

type history struct {
	entries  []segment.Entry
	selected []int
	prefixes [][32]byte
	sum      [32]byte
	// chain is the chain digest D(n) after the last entry (design D5,
	// storage step S5 commit A1): D(0) is zero and
	// D(n) = SHA-256(D(n-1), u64 length, frame bytes, selected flag).
	// The history digest (sum) is D of the last frame and the prefix
	// digest of a selected frame is D at that frame. bytes is the summed
	// frame bytes. An append-only extension continues both from the
	// carried values (task f55, appendHistory); carried is false only for
	// a zero history.
	chain   [32]byte
	carried bool
	bytes   int64
	// seals are the SEAL frames of the history, in order (storage step
	// S6): a journal floor is always a SEAL, and the store learns the
	// last one before each applied frame (noteSeal).
	seals []sealAt
	// base is the sequence of the anchor (0 for genesis): entries[i] is
	// the frame at sequence base+i+1 (S6). anchor is its mark.
	base   uint64
	anchor index.Mark
}

// sealAt is one SEAL frame: its reference, the chain digest at it and the
// selected-prefix digest of the last selected frame before it.
type sealAt struct {
	ref           record.FrameRef
	chain, prefix [32]byte
}

// Replay verifies a complete owner stream from genesis, obtains explicit trusted
// authorization and rebuilds into empty data/journal roots. It never reuses dirty
// payloads or skips redo based on progress. It only reads the progress root (an
// APPLIED published by an earlier suspended workspace must belong to this
// history) and writes nothing there. Preserve all old workspaces and source
// history until a separate checkpoint/retention protocol permits reclamation.
// source must be an OpenReader with its fixed files retained for this call, or
// hand on, in order, the frames that one segment.ReadVerified gave and that stayed
// in memory since.
func Replay(ctx context.Context, data, journal, progress storage.Filesystem, source EntrySource, selection Selection, config Config) (Result, error) {
	maxFrames := config.MaxFrames
	if maxFrames == 0 {
		maxFrames = 4096
	}
	if maxFrames < 1 || len(selection.Effects) == 0 || len(selection.Effects) > maxFrames || config.MaxBytes < 0 || config.MaxProgressBytes < 0 {
		return Result{}, fsapi.Invalid
	}
	if source == nil || config.Authorizer == nil || !config.Workspace.Valid() || len(selection.Proof) == 0 || len(selection.Proof) > 1<<20 {
		return Result{}, fmt.Errorf("%w: explicit trusted selection required", fsapi.Invalid)
	}
	if anchored(selection) {
		return Result{}, fmt.Errorf("%w: a replay starts at genesis, not at a journal floor", fsapi.Invalid)
	}
	if err := distinctRoots(ctx, data, journal, progress); err != nil {
		return Result{}, err
	}
	selection = cloneSelection(selection)
	h, err := readHistory(ctx, source, selection, config)
	if err != nil {
		return Result{}, err
	}
	// Decode-owned frames and copied proof prevent a caller from changing the plan
	// while authorization executes. The Authorizer also receives its own copies.
	if err = config.Authorizer.Authorize(ctx, Authorization{cloneSelection(selection), h.sum}); err != nil {
		return Result{}, fmt.Errorf("authorize selected history: %w", err)
	}
	if _, err = checkProgress(ctx, progress, config, h); err != nil {
		return Result{}, err
	}
	initEntry := h.entries[h.selected[0]]
	init, ok := initEntry.Record.Payload.(record.VolumeInit)
	if !ok || init.Root != config.Storage.Root {
		return Result{}, fmt.Errorf("%w: selected genesis", fsapi.Invalid)
	}
	root, err := initialRoot(initEntry.Record.Header.Operation, init)
	if err != nil {
		return Result{}, err
	}
	p := initEntry.Reference.Position
	p.Sequence = 0
	s, err := storage.Format(ctx, data, journal, config.Storage, root, p)
	if err != nil {
		return Result{}, fmt.Errorf("fresh replay destination: %w", err)
	}
	defer s.ReplayObjects()()
	result := Result{Store: s}
	seen := make(map[fsapi.UUID][32]byte)
	for n, index := range h.selected {
		entry := h.entries[index]
		if err = hit(ctx, config, BeforeApply); err != nil {
			return Result{}, err
		}
		identity, identityErr := effectIdentity(entry.Record)
		if identityErr != nil {
			return Result{}, identityErr
		}
		old, duplicate := seen[entry.Record.Header.Operation]
		if duplicate && old != identity {
			return Result{}, fmt.Errorf("%w: operation identity reused with different effect", fsapi.Stale)
		}
		if n > 0 {
			h.noteSeal(s, n, result.Slots)
		}
		var op *storage.Operation
		if n > 0 && !duplicate {
			op, err = operation(ctx, s, h, entry, result.Slots+1)
			if err == nil && op != nil {
				err = s.ApplyAt(ctx, *op, h.mark(n, result.Slots+1))
				if err == nil {
					result.Slots++
				}
			}
			if err != nil {
				return Result{}, fmt.Errorf("apply source sequence %d: %w", entry.Reference.Position.Sequence, err)
			}
		}
		if n == 0 || duplicate || op == nil {
			s.Note(h.mark(n, result.Slots))
		}
		seen[entry.Record.Header.Operation] = identity
		if err = hit(ctx, config, AfterApply); err != nil {
			return Result{}, err
		}
		result.Applied = entry.Reference
	}
	result.selection, result.history, result.config, result.progress = selection, h, config, progress
	return result, nil
}

// EntrySource gives the verified frames of a stream one by one, then io.EOF.
type EntrySource interface {
	Next(context.Context) (segment.Entry, error)
}

func readHistory(ctx context.Context, r EntrySource, selection Selection, c Config) (history, error) {
	var h history
	maxFrames, maxBytes := c.MaxFrames, c.MaxBytes
	if maxFrames == 0 {
		maxFrames = 4096
	}
	if maxBytes == 0 {
		maxBytes = 64 << 20
	}
	if maxFrames < 1 || maxBytes < 1 || len(selection.Effects) == 0 || len(selection.Effects) > maxFrames {
		return h, fsapi.Invalid
	}
	if anchored(selection) {
		a := selection.Anchor
		if a.Frame.StreamKind != 1 || a.Frame.Reporter != nil || a.Frame.ReporterIncarnation != nil || a.Frame.Position.Volume != c.Storage.Volume || a.Frame.Position.Sequence == 0 {
			return h, fmt.Errorf("%w: journal anchor", fsapi.Invalid)
		}
		h.base, h.anchor, h.chain = a.Frame.Position.Sequence, a, a.History
	}
	h.carried = true
	selected := 0
	for {
		e, err := r.Next(ctx)
		if err == io.EOF {
			break
		}
		if err != nil {
			return h, fmt.Errorf("read selected history: %w", err)
		}
		if len(h.entries) >= maxFrames || int64(len(e.Bytes)) > maxBytes-h.bytes {
			return h, fsapi.NoSpace
		}
		if selected, err = h.add(e, selected, selection, c); err != nil {
			return h, err
		}
	}
	if len(h.entries) == 0 || selected != len(selection.Effects) || h.entries[len(h.entries)-1].Reference != selection.Through {
		return h, fmt.Errorf("%w: incomplete selected prefix", fsapi.Stale)
	}
	if _, ok := h.entries[h.selected[0]].Record.Payload.(record.VolumeInit); !ok && h.base == 0 {
		return h, fsapi.Invalid
	}
	h.sum = h.chain
	return h, nil
}

// anchored reports a selection of a trimmed history (S6).
func anchored(s Selection) bool { return storage.MarkSequence(s.Anchor) != 0 }

// FrameOf is the journal frame reference of an index mark.
func FrameOf(m index.Mark) record.FrameRef {
	f := m.Frame
	return record.FrameRef{StreamKind: f.StreamKind, Reporter: f.Reporter, ReporterIncarnation: f.ReporterIncarnation, Position: f.Position, SHA256: record.Hash(f.SHA256)}
}

// at returns the entry of a journal sequence in the window, if held.
func (h history) at(seq uint64) (segment.Entry, bool) {
	if seq <= h.base || seq-h.base > uint64(len(h.entries)) {
		return segment.Entry{}, false
	}
	return h.entries[seq-h.base-1], true
}
func sameHistory(a, b record.Position) bool { a.Sequence = 0; b.Sequence = 0; return a == b }
func cloneSelection(s Selection) Selection {
	s.Effects = append([]record.FrameRef(nil), s.Effects...)
	s.Proof = append([]byte(nil), s.Proof...)
	return s
}
func hit(ctx context.Context, c Config, b Boundary) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if c.Hook != nil {
		return c.Hook(ctx, b)
	}
	return nil
}
func initialRoot(id fsapi.UUID, v record.VolumeInit) (storage.Object, error) {
	if v.RootLedger.Object != v.Root || v.RootLedger.ExpectedRevision != 0 || v.RootLedger.ResultingRevision != 1 || v.RootLedger.ExpectedNlink != 0 || v.RootLedger.ResultingNlink != 0 || len(v.RootLedger.Remove)+len(v.RootLedger.Add) != 0 {
		return storage.Object{}, fsapi.Invalid
	}
	return storage.Object{Descriptor: storage.Descriptor{Object: v.Root, Kind: fsapi.Directory, Creation: id}, Attr: metadata(v.Root, v.Initial), LedgerRevision: 1, Parent: &storage.Parent{Revision: v.RootParent.Revision, Object: v.RootParent.Parent, EntryRevision: v.RootParent.ParentEntryRevision}}, nil
}

func distinctRoots(ctx context.Context, roots ...storage.Filesystem) error {
	for i, root := range roots {
		if root == nil {
			return fsapi.Invalid
		}
		info, err := root.Stat(ctx, ".")
		if err != nil {
			return err
		}
		for _, prior := range roots[:i] {
			old, e := prior.Stat(ctx, ".")
			if e != nil {
				return e
			}
			if info.Identity == old.Identity {
				return fmt.Errorf("%w: aliased replay roots", fsapi.Invalid)
			}
		}
	}
	return nil
}

func effectIdentity(r record.Record) ([32]byte, error) {
	r.Header.Sequence = 1
	raw, err := record.Encode(r)
	if err != nil {
		return [32]byte{}, err
	}
	workstats.Hashed(len(raw))
	return sha256.Sum256(raw), nil
}

// mark is the journal mark of the n-th selected frame with slots applied
// through it (storage step S5, A2): the frame, the chain digest at it
// (history and selected-prefix digest are the same value for a selected
// frame) and the slot count.
func (h history) mark(n int, slots uint64) index.Mark {
	return index.Mark{Frame: indexFrame(h.entries[h.selected[n]].Reference), History: h.prefixes[n], Prefix: h.prefixes[n], Slots: slots}
}

// noteSeal passes the store the last SEAL before the n-th selected frame,
// with the slot count applied before that frame (S6: the store's next_floor
// candidates). The store ignores a SEAL it already has.
//
// The first call after a restart can find a SEAL before the kept record's mark. The
// slots at it were not kept, so it gets those at the mark: as many or too many. Too
// few would be the dangerous side: checkThrough would then refuse a start, for the
// bound of the window or for receipts that are gone already. See
// TestASealBeforeTheMarkAfterAKill, whose last check goes if the count is ever exact.
func (h history) noteSeal(s *storage.Store, n int, slots uint64) {
	seq := h.entries[h.selected[n]].Reference.Position.Sequence
	i := sort.Search(len(h.seals), func(i int) bool { return h.seals[i].ref.Position.Sequence >= seq })
	if i == 0 {
		return
	}
	a := h.seals[i-1]
	s.NoteSeal(index.Mark{Frame: indexFrame(a.ref), History: a.chain, Prefix: a.prefix, Slots: slots})
}

func indexFrame(f record.FrameRef) index.FrameRef {
	return index.FrameRef{StreamKind: f.StreamKind, Reporter: f.Reporter, ReporterIncarnation: f.ReporterIncarnation, Position: f.Position, SHA256: f.SHA256}
}
