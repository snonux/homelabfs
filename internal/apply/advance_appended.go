package apply

import (
	"context"
	"crypto/sha256"
	"encoding"
	"encoding/binary"
	"fmt"
	"hash"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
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
	seen := r.seen
	if seen == nil {
		seen = make(map[fsapi.UUID][32]byte)
		for _, index := range r.history.selected {
			e := r.history.entries[index]
			sum, eerr := effectIdentity(e.Record)
			if eerr != nil {
				return eerr
			}
			seen[e.Record.Header.Operation] = sum
		}
	}
	return r.applyNew(ctx, h, selection, seen)
}

// ErrNeedsComplete: AdvanceAppended cannot decide this selection from the
// appended frames alone; use Advance. The result is not poisoned.
var ErrNeedsComplete = fmt.Errorf("%w: selection reaches before the appended frames", fsapi.Unavailable)

// appendHistory extends h (built by readHistory or appendHistory, with
// selected effects matched through index matched) by appended frames, with
// readHistory's per-frame checks, continuing its digest from a copy of the
// carried state. h's own view (its lengths, sum and digest) is not changed.
func appendHistory(h history, matched int, appended []segment.Entry, selection Selection, c Config) (history, error) {
	maxFrames, maxBytes := c.MaxFrames, c.MaxBytes
	if maxFrames == 0 {
		maxFrames = 4096
	}
	if maxBytes == 0 {
		maxBytes = 64 << 20
	}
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
	first := h.entries[0].Reference.Position
	for _, e := range appended {
		if len(next.entries) >= maxFrames || int64(len(e.Bytes)) > maxBytes-next.bytes {
			return h, fsapi.NoSpace
		}
		next.bytes += int64(len(e.Bytes))
		if e.Reference.StreamKind != 1 || e.Reference.Reporter != nil || e.Reference.ReporterIncarnation != nil || e.Reference.Position.Volume != c.Storage.Volume || e.Reference.Position.Sequence != uint64(len(next.entries))+1 || !sameHistory(e.Reference.Position, first) {
			return h, fmt.Errorf("%w: complete genesis owner history required", fsapi.Stale)
		}
		_, _ = digest.Write(binary.BigEndian.AppendUint64(nil, uint64(len(e.Bytes))))
		_, _ = digest.Write(e.Bytes)
		flag := byte(0)
		if selected < len(selection.Effects) && selection.Effects[selected] == e.Reference {
			next.selected = append(next.selected, len(next.entries))
			selected++
			flag = 1
		} else if selected < len(selection.Effects) && selection.Effects[selected].Position.Sequence <= e.Reference.Position.Sequence {
			return h, fmt.Errorf("%w: missing/conflicting selected effect", fsapi.Stale)
		}
		_, _ = digest.Write([]byte{flag})
		if flag == 1 {
			var sum [32]byte
			copy(sum[:], digest.Sum(nil))
			next.prefixes = append(next.prefixes, sum)
		}
		next.entries = append(next.entries, e)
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
