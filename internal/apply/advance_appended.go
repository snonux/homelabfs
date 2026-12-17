package apply

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding"
	"encoding/binary"
	"fmt"
	"hash"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/workstats"
)

// AdvanceAppended is Advance for a caller that has itself read back and
// verified, from the source, exactly the frames appended after this result's
// history (task f55; fsservice's verified journal tail, segment.Cursor.Extend).
// The verified prefix is not reread here: its integrity on disk is the
// caller's complete verification and background check. Every appended frame
// passes the same checks readHistory applies (owner stream, volume, history,
// contiguous sequence, bounds, effect selection order), the history digest
// continues from the carried hash state (equal to a full recomputation, see
// TestAppendHistoryEqualsReadHistory), and the Authorizer, effect identity,
// apply, progress and poisoning rules are Advance's.
//
// It refuses, without poisoning, a selection whose new effects are not all
// among the appended frames (an earlier candidate selected later): the
// caller must then use Advance with a complete reader.
func (r *Result) AdvanceAppended(ctx context.Context, appended []segment.Entry, selection Selection) (err error) {
	if err = r.appendable(selection); err != nil {
		return err
	}
	defer func() {
		if err != nil {
			r.blocked = true
		}
	}()
	selection = cloneSelection(selection)
	for i, e := range r.selection.Effects {
		if e != selection.Effects[i] {
			return fmt.Errorf("%w: selected prefix changed", fsapi.Stale)
		}
	}
	h, err := appendHistory(r.history, len(r.selection.Effects), appended, selection, r.config)
	if err != nil {
		return err
	}
	if len(selection.Proof) == 0 || len(selection.Proof) > 1<<20 {
		return fsapi.Invalid
	}
	if err = r.config.Authorizer.Authorize(ctx, Authorization{cloneSelection(selection), h.sum}); err != nil {
		return err
	}
	seen, err := r.seenEffects()
	if err != nil {
		return err
	}
	return r.applyNew(ctx, h, selection, seen)
}

// appendable is AdvanceAppended's precondition. It poisons r where Advance
// would, and returns ErrNeedsComplete (no poisoning) where only a complete
// reader can decide.
func (r *Result) appendable(selection Selection) error {
	if r.blocked || r.Store == nil || len(r.selection.Effects) == 0 {
		r.blocked = true
		return fsapi.Unavailable
	}
	if r.history.digest == nil || len(r.archive) != 0 {
		// A baseline (checkpoint) result carries no digest state.
		return ErrNeedsComplete
	}
	if len(selection.Effects) < len(r.selection.Effects) {
		r.blocked = true
		return fsapi.Stale
	}
	old := uint64(len(r.history.entries))
	for _, e := range selection.Effects[len(r.selection.Effects):] {
		if e.Position.Sequence <= old {
			return ErrNeedsComplete
		}
	}
	return nil
}

// seenEffects returns the kept effect identities, building them once.
func (r *Result) seenEffects() (map[fsapi.UUID][32]byte, error) {
	if r.seen != nil {
		return r.seen, nil
	}
	seen := make(map[fsapi.UUID][32]byte)
	for _, index := range r.history.selected {
		e := r.history.entries[index]
		sum, err := effectIdentity(e.Record)
		if err != nil {
			return nil, err
		}
		seen[e.Record.Header.Operation] = sum
	}
	return seen, nil
}

// HistoryFrameMatches reports whether frame i (0-based, sequence i+1) of
// the applied history has exactly these bytes, and HistoryFrames how many
// frames it holds. A caller that pins a verified journal view (fsservice's
// tail) uses them to pin only bytes equal to the applied history.
func (r *Result) HistoryFrameMatches(i int, raw []byte) bool {
	return i >= 0 && i < len(r.history.entries) && bytes.Equal(r.history.entries[i].Bytes, raw)
}

// HistoryFrames is the number of frames in the applied history.
func (r *Result) HistoryFrames() int { return len(r.history.entries) }

// ErrNeedsComplete: AdvanceAppended cannot decide this selection from the
// appended frames alone; use Advance. The result is not poisoned.
var ErrNeedsComplete = fmt.Errorf("%w: selection reaches before the appended frames", fsapi.Unavailable)

// appendHistory extends h (built by readHistory or appendHistory, with
// selected effects matched through index matched) by appended frames, with
// readHistory's per-frame checks, continuing its digest from a copy of the
// carried state. h's own view (its lengths, sum and digest) is not changed.
func appendHistory(h history, matched int, appended []segment.Entry, selection Selection, c Config) (history, error) {
	maxFrames, maxBytes := historyLimits(c)
	if maxFrames < 1 || maxBytes < 1 || len(selection.Effects) == 0 || len(selection.Effects) > maxFrames || len(h.entries) == 0 || h.digest == nil {
		return h, fsapi.Invalid
	}
	digest, err := cloneDigest(h.digest)
	if err != nil {
		return h, err
	}
	// The slices grow in place (amortized O(1) per frame). h keeps its own
	// lengths, so it still reads its old content; only a later extension of
	// h itself would overwrite next's appended tail, and the Result never
	// extends an old history again (a failure poisons it).
	next := history{entries: h.entries, selected: h.selected, prefixes: h.prefixes, bytes: h.bytes, digest: digest}
	selected := matched
	for _, e := range appended {
		if len(next.entries) >= maxFrames || int64(len(e.Bytes)) > maxBytes-next.bytes {
			return h, fsapi.NoSpace
		}
		if selected, err = next.add(e, selected, selection, c); err != nil {
			return h, err
		}
	}
	if selected != len(selection.Effects) || next.entries[len(next.entries)-1].Reference != selection.Through {
		return h, fmt.Errorf("%w: incomplete selected prefix", fsapi.Stale)
	}
	if _, ok := next.entries[next.selected[0]].Record.Payload.(record.VolumeInit); !ok {
		return h, fsapi.Invalid
	}
	copy(next.sum[:], digest.Sum(nil))
	return next, nil
}

func historyLimits(c Config) (int, int64) {
	maxFrames, maxBytes := c.MaxFrames, c.MaxBytes
	if maxFrames == 0 {
		maxFrames = 4096
	}
	if maxBytes == 0 {
		maxBytes = 64 << 20
	}
	return maxFrames, maxBytes
}

// add is readHistory's per-frame step for one appended frame: the owner
// stream checks, the digest input (len, bytes, selected flag) and the
// selected-prefix digest. It returns the new count of matched effects.
func (h *history) add(e segment.Entry, selected int, selection Selection, c Config) (int, error) {
	first := h.entries[0].Reference.Position
	h.bytes += int64(len(e.Bytes))
	if e.Reference.StreamKind != 1 || e.Reference.Reporter != nil || e.Reference.ReporterIncarnation != nil || e.Reference.Position.Volume != c.Storage.Volume || e.Reference.Position.Sequence != uint64(len(h.entries))+1 || !sameHistory(e.Reference.Position, first) {
		return selected, fmt.Errorf("%w: complete genesis owner history required", fsapi.Stale)
	}
	_, _ = h.digest.Write(binary.BigEndian.AppendUint64(nil, uint64(len(e.Bytes))))
	_, _ = h.digest.Write(e.Bytes)
	workstats.Hashed(len(e.Bytes))
	flag := byte(0)
	if selected < len(selection.Effects) && selection.Effects[selected] == e.Reference {
		h.selected = append(h.selected, len(h.entries))
		selected++
		flag = 1
	} else if selected < len(selection.Effects) && selection.Effects[selected].Position.Sequence <= e.Reference.Position.Sequence {
		return selected, fmt.Errorf("%w: missing/conflicting selected effect", fsapi.Stale)
	}
	_, _ = h.digest.Write([]byte{flag})
	if flag == 1 {
		var sum [32]byte
		copy(sum[:], h.digest.Sum(nil))
		h.prefixes = append(h.prefixes, sum)
	}
	h.entries = append(h.entries, e)
	return selected, nil
}

// cloneDigest copies a SHA-256 state; Sum never changes it, Write does.
func cloneDigest(d hash.Hash) (hash.Hash, error) {
	m, ok := d.(encoding.BinaryMarshaler)
	if !ok {
		return nil, fsapi.Invalid
	}
	state, err := m.MarshalBinary()
	if err != nil {
		return nil, err
	}
	c := sha256.New()
	if err = c.(encoding.BinaryUnmarshaler).UnmarshalBinary(state); err != nil {
		return nil, err
	}
	return c, nil
}
