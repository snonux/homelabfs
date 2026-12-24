package apply

import (
	"context"
	"errors"
	"fmt"
	"sort"

	"git.buetow.org/homelabfs/internal/failpoint"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/index"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/storage"
)

// Recover reuses the store a previous start kept in data and journal
// instead of rebuilding it from genesis (storage step S5, design 5.4 R1-R9,
// plan 3 item 8 and 6.2). config.Storage.Reuse must be set.
//
//   - R1, D11: storage.Reopen checks the index and its checkpoint record
//     and recounts the catalog against it.
//   - R2: the complete journal is read and verified from genesis (the
//     floor is always none at S5), with readHistory's checks.
//   - R3: the record's mark is a selected frame of this journal with the
//     same reference, the same chain digest at it, and a slot count that
//     equals the record's receipts.
//   - R4: the selection is authorized as for Replay.
//   - R5: the suffix after the mark is measured and bounded.
//   - R7: every selected effect after the mark is redone through the
//     normal apply path into one layer, without a cut.
//   - R8: one commit at the journal's end.
//
// Any refusal returns an error wrapping storage.ErrReuseRefused, closes
// the store without a commit and leaves the index at the record it opened
// at. The caller then rebuilds from genesis in a fresh workspace and
// preserves this one (K3): a missing, stale or corrupt checkpoint never
// yields a shorter history, only the old full replay. Not built at S5
// part 1: pre-image logs (R6, R7 c/d). Redo verifies every block it reads
// against the checksum the index holds, so a block a lost interval
// changed in part refuses the reuse instead of merging wrong bytes.
func Recover(ctx context.Context, data, journal, progress storage.Filesystem, source *segment.Reader, selection Selection, config Config) (Result, error) {
	maxFrames, _ := historyLimits(config)
	if !config.Storage.Reuse || maxFrames < 1 || len(selection.Effects) == 0 || len(selection.Effects) > maxFrames || config.MaxBytes < 0 || config.MaxProgressBytes < 0 {
		return Result{}, fsapi.Invalid
	}
	if source == nil || config.Authorizer == nil || !config.Workspace.Valid() || len(selection.Proof) == 0 || len(selection.Proof) > 1<<20 {
		return Result{}, fmt.Errorf("%w: explicit trusted selection required", fsapi.Invalid)
	}
	if err := distinctRoots(ctx, data, journal, progress); err != nil {
		return Result{}, err
	}
	selection = cloneSelection(selection)
	fp := config.Storage.Failpoints
	point := func(n failpoint.Name) {
		if fp != nil {
			_ = fp.Hit(ctx, n)
		}
	}
	genesis := selection.Effects[0].Position
	genesis.Sequence = 0
	s, rec, err := storage.Reopen(ctx, data, journal, config.Storage, genesis)
	if err != nil {
		return Result{}, err
	}
	result, err := recoverInto(ctx, s, rec, source, progress, selection, config, point)
	if err != nil {
		_ = s.Abandon()
		if !errors.Is(err, storage.ErrReuseRefused) {
			err = fmt.Errorf("%w: %w", storage.ErrReuseRefused, err)
		}
		return Result{}, err
	}
	return result, nil
}

func recoverInto(ctx context.Context, s *storage.Store, rec index.Checkpoint, source *segment.Reader, progress storage.Filesystem, selection Selection, config Config, point func(failpoint.Name)) (Result, error) {
	h, err := readHistory(ctx, source, selection, config)
	if err != nil {
		return Result{}, err
	}
	if h.base == 0 {
		if init, ok := h.entries[h.selected[0]].Record.Payload.(record.VolumeInit); !ok || init.Root != config.Storage.Root {
			return Result{}, fmt.Errorf("%w: selected genesis", fsapi.Invalid)
		}
	} else if !sameMark(h.anchor, rec.Floor) && !sameMark(h.anchor, rec.NextFloor) {
		// R2 (S6): a trimmed journal starts after the record's floor, or
		// after its next_floor when the commit that raised the floor to
		// it was lost (D4). Anything else is a stale index.
		return Result{}, fmt.Errorf("%w: the journal starts after frame %d, neither the floor %d nor the next_floor %d of checkpoint %d: stale index", storage.ErrReuseRefused, h.base, storage.MarkSequence(rec.Floor), storage.MarkSequence(rec.NextFloor), rec.Epoch)
	}
	point(failpoint.RecoverAnchored)
	trust := config.Storage.Failpoints != nil && config.Storage.Failpoints.Hit(ctx, failpoint.RecoverTrustIndex) != nil
	if storage.MarkSequence(rec.Through) <= h.base {
		return Result{}, fmt.Errorf("%w: checkpoint %d names frame %d, at or below the journal anchor %d", storage.ErrReuseRefused, rec.Epoch, storage.MarkSequence(rec.Through), h.base)
	}
	through := sort.SearchInts(h.selected, int(storage.MarkSequence(rec.Through)-h.base)-1)
	if !trust {
		if err = checkThrough(h, rec, through); err != nil {
			return Result{}, err
		}
	} else if through >= len(h.selected) {
		through = len(h.selected) - 1
	}
	point(failpoint.RecoverThroughChecked)
	if err = config.Authorizer.Authorize(ctx, Authorization{cloneSelection(selection), h.sum}); err != nil {
		return Result{}, fmt.Errorf("authorize selected history: %w", err)
	}
	if _, err = checkProgress(ctx, progress, config, h); err != nil {
		return Result{}, err
	}
	point(failpoint.RecoverAuthorized)
	if err = boundSuffix(h, through, config); err != nil {
		return Result{}, err
	}
	point(failpoint.RecoverSuffixMeasured)
	// S6b: U1, the guard checks and the guard put, before anything of the
	// redo is written and before the service's writer appends a frame.
	seen, err := keptIdentities(h, through)
	if err != nil {
		return Result{}, err
	}
	plan, err := suffixPlan(h, through, seen, config.Storage.Volume)
	if err != nil {
		return Result{}, err
	}
	if err = s.BeginRedo(ctx, plan); err != nil {
		return Result{}, err
	}
	result := Result{Store: s, Slots: rec.Through.Slots, Applied: h.entries[h.selected[through]].Reference}
	if err = redoSuffix(ctx, s, h, through, seen, &result, config, point); err != nil {
		return Result{}, err
	}
	if h.base != 0 && storage.MarkSequence(rec.Floor) == 0 {
		// The commit of the first trim was lost, and this journal is proven to go on
		// from next_floor: the checks above, and the redo of all of it.
		s.AnchorFloor(h.anchor)
	}
	if err = s.RecoverDone(ctx); err != nil {
		return Result{}, err
	}
	// An error here fails the start after the redo commit (S6b: the
	// in-process power cut after P+1; the harness only blocks here).
	if fp := config.Storage.Failpoints; fp != nil {
		if err = fp.Hit(ctx, failpoint.RecoverServing); err != nil {
			return Result{}, err
		}
	}
	result.selection, result.history, result.config, result.progress, result.seen = selection, h, config, progress, seen
	return result, nil
}

// keptIdentities are the effect identities of the kept prefix (through the
// mark), for the duplicate rule of the redo.
func keptIdentities(h history, through int) (map[fsapi.UUID][32]byte, error) {
	seen := make(map[fsapi.UUID][32]byte, len(h.selected))
	for _, i := range h.selected[:through+1] {
		e := h.entries[i]
		id, err := effectIdentity(e.Record)
		if err != nil {
			return nil, err
		}
		if old, ok := seen[e.Record.Header.Operation]; ok && old != id {
			return nil, fmt.Errorf("%w: operation identity reused with different effect", fsapi.Stale)
		}
		seen[e.Record.Header.Operation] = id
	}
	return seen, nil
}

// RedoRefused is an effect that the redo cannot repeat; docs/Trim-runbook.md quotes it.
const RedoRefused = "redo source sequence %d: %w"

// redoSuffix is R7: every selected effect after the mark is redone through
// the normal apply path, in order, each with its own journal mark.
func redoSuffix(ctx context.Context, s *storage.Store, h history, through int, seen map[fsapi.UUID][32]byte, result *Result, config Config, point func(failpoint.Name)) error {
	for n := through + 1; n < len(h.selected); n++ {
		entry := h.entries[h.selected[n]]
		if err := hit(ctx, config, BeforeApply); err != nil {
			return err
		}
		identity, err := effectIdentity(entry.Record)
		if err != nil {
			return err
		}
		old, duplicate := seen[entry.Record.Header.Operation]
		if duplicate && old != identity {
			return fmt.Errorf("%w: operation identity reused with different effect", fsapi.Stale)
		}
		h.noteSeal(s, n, result.Slots)
		var op *storage.Operation
		if !duplicate {
			op, err = operation(ctx, s, h, entry, result.Slots+1)
			if err == nil && op != nil {
				err = s.ApplyAt(ctx, *op, h.mark(n, result.Slots+1))
				if err == nil {
					result.Slots++
				}
			}
			if err != nil {
				return fmt.Errorf(RedoRefused, entry.Reference.Position.Sequence, err)
			}
		}
		if duplicate || op == nil {
			s.Note(h.mark(n, result.Slots))
		}
		seen[entry.Record.Header.Operation] = identity
		point(failpoint.RecoverRedoWrite)
		if err := hit(ctx, config, AfterApply); err != nil {
			return err
		}
		result.Applied = entry.Reference
	}
	return nil
}

// checkThrough is R3: the record's mark is the through-th selected frame
// of this journal, with the same reference and chain digest, and its slot
// count is the record's receipt count (one receipt per applied slot).
func checkThrough(h history, rec index.Checkpoint, through int) error {
	m := rec.Through
	seq := m.Frame.Position.Sequence
	e, ok := h.at(seq)
	if !ok || through >= len(h.selected) || uint64(h.selected[through]) != seq-h.base-1 {
		return fmt.Errorf("%w: checkpoint %d names frame %d, not a selected frame of this journal (%d frames after %d)", storage.ErrReuseRefused, rec.Epoch, seq, len(h.entries), h.base)
	}
	if indexFrame(e.Reference) != m.Frame {
		return fmt.Errorf("%w: checkpoint %d names a different frame at sequence %d", storage.ErrReuseRefused, rec.Epoch, seq)
	}
	if h.prefixes[through] != m.History || m.Prefix != m.History {
		return fmt.Errorf("%w: checkpoint %d chain digest differs from the journal at sequence %d: the store is ahead of or foreign to the journal", storage.ErrReuseRefused, rec.Epoch, seq)
	}
	// Slots: genesis (selected index 0) takes none; a window's every
	// selected frame takes at most one after the anchor's.
	most := uint64(through)
	if h.base != 0 {
		most = h.anchor.Slots + uint64(through) + 1
	}
	// Receipts are kept for the slots above the receipt floor, which is at
	// most the record's floor slot (D3, S6; zero while nothing is trimmed).
	if m.Slots > most || rec.Totals.Receipts > m.Slots || m.Slots-rec.Totals.Receipts > rec.Floor.Slots {
		return fmt.Errorf("%w: checkpoint %d slot count %d does not fit %d selected effects, %d receipts and floor slot %d", storage.ErrReuseRefused, rec.Epoch, m.Slots, through, rec.Totals.Receipts, rec.Floor.Slots)
	}
	return nil
}

// redoFrames bounds the suffix (R5): five hard-limit intervals of 4096
// frames each at most twice (design 5.4: 40,960 frames).
const redoFrames = 40960

// RedoBound is R5's bound of the suffix, in frames and journal bytes: at
// most five hard-limit intervals (10 I of journal, I the interval size).
func RedoBound(c storage.Config) (frames, bytes int64) {
	interval := c.IntervalBytes
	if interval <= 0 {
		interval = storage.DefaultIntervalBytes
	}
	return redoFrames, 10 * interval
}

// boundSuffix is R5: it refuses a suffix after the mark over RedoBound.
func boundSuffix(h history, through int, c Config) error {
	_, most := RedoBound(c.Storage)
	first := h.selected[through] + 1
	var bytes int64
	for _, e := range h.entries[first:] {
		bytes += int64(len(e.Bytes))
	}
	frames := len(h.entries) - first
	if frames > redoFrames || bytes > most {
		return fmt.Errorf("%w: journal suffix of %d frames and %d bytes after the checkpoint exceeds the redo bound (%d frames, %d bytes): more than one index commit must have been lost%s", storage.ErrReuseRefused, frames, bytes, redoFrames, most, overBound(h.base != 0, int64(frames), bytes))
	}
	return nil
}

// overBound is what the operator of a trimmed volume reads after the refusal
// (task rc5). A volume with its genesis is rebuilt instead, so it needs no
// advice. The bytes are bounded by the interval, the frames by a constant.
func overBound(trimmed bool, frames, bytes int64) string {
	if !trimmed {
		return ""
	}
	way := fmt.Sprintf("it starts with a Storage.IntervalBytes of %d or more, which no configuration key sets", (bytes+9)/10)
	if frames > redoFrames {
		way = "only a build with a larger bound of frames starts it"
	}
	return "; " + OverBoundAdvice + ": " + way
}

// OverBoundAdvice is the fixed part of overBound; the runbook quotes it.
const OverBoundAdvice = "the journal was trimmed, so there is no rebuild from genesis. No file was changed and nothing is lost: keep the whole volume directory, do not remove the workspace or the pointer, and do not try other settings (docs/Trim-runbook.md)"

// sameMark compares two journal marks field by field.
func sameMark(a, b index.Mark) bool {
	return storage.MarkSequence(a) != 0 && indexFrameEqual(a.Frame, b.Frame) && a.History == b.History && a.Prefix == b.Prefix && a.Slots == b.Slots
}

func indexFrameEqual(a, b index.FrameRef) bool {
	same := func(x, y *fsapi.UUID) bool { return x == nil && y == nil || x != nil && y != nil && *x == *y }
	return a.StreamKind == b.StreamKind && a.Position == b.Position && a.SHA256 == b.SHA256 && same(a.Reporter, b.Reporter) && same(a.ReporterIncarnation, b.ReporterIncarnation)
}
