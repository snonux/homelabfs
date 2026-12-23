package apply

import (
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/index"
	"git.buetow.org/homelabfs/internal/storage"
)

// The history window (storage step S6, plan 4 item 4; design 5.5): once a
// trim (T2) has unlinked the journal at and below a floor, the applied
// history forgets those frames too, so memory follows the retained journal
// instead of everything since genesis. The window starts after the anchor
// with the chain digest the floor mark carries; Advance, AdvanceAppended
// and the selection see only the window.

// Selection returns a copy of the selection this result has applied, as a
// caller must pass it back extended (its Anchor and window effects).
func (r *Result) Selection() Selection { return cloneSelection(r.selection) }

// DropTo forgets the applied history at and below anchor, a journal floor
// a trim has made the start of the retained journal. anchor must be a SEAL
// of the window with exactly the chain digest, prefix digest and slots
// this history computed for it; anything else poisons the result (Stale).
// It returns the operation IDs that only forgotten frames carry: a floor
// between a MUTATION and its COMMIT, which share one ID, keeps that ID. A
// floor at or below the current anchor is a no-op.
func (r *Result) DropTo(anchor index.Mark) (dropped []fsapi.UUID, err error) {
	h := &r.history
	seq := storage.MarkSequence(anchor)
	if seq <= h.base {
		return nil, nil
	}
	if r.blocked || r.Store == nil || len(r.archive) != 0 || !h.carried {
		return nil, fsapi.Unavailable
	}
	defer func() {
		if err != nil {
			r.blocked = true
		}
	}()
	last := h.base + uint64(len(h.entries))
	if seq >= last || anchor.Slots > r.Slots {
		return nil, fmt.Errorf("%w: floor %d is not below the applied history's end %d", fsapi.Stale, seq, last)
	}
	s := -1
	for i, a := range h.seals {
		if a.ref.Position.Sequence == seq {
			s = i
			break
		}
	}
	if s < 0 || !indexFrameEqual(indexFrame(h.seals[s].ref), anchor.Frame) || h.seals[s].chain != anchor.History || h.seals[s].prefix != anchor.Prefix {
		return nil, fmt.Errorf("%w: floor %d is not a SEAL of the applied history with its chain digest", fsapi.Stale, seq)
	}
	k := int(seq - h.base)
	j := 0
	for j < len(h.selected) && h.selected[j] < k {
		j++
	}
	// The floor trails the last applied selected frame (D4: it is at or
	// below T(K-1), a selected frame above any SEAL), so one stays in the
	// window and marks keep a prefix to start from.
	if j == len(h.selected) {
		return nil, fmt.Errorf("%w: floor %d leaves no applied selected frame", fsapi.Stale, seq)
	}
	if j > len(r.selection.Effects) {
		return nil, fmt.Errorf("%w: selection shorter than the applied window", fsapi.Stale)
	}
	for i := range j {
		if r.selection.Effects[i] != h.entries[h.selected[i]].Reference {
			return nil, fmt.Errorf("%w: selection differs from the applied window", fsapi.Stale)
		}
	}
	retained := make(map[fsapi.UUID]bool, len(h.entries)-k)
	for _, e := range h.entries[k:] {
		retained[e.Record.Header.Operation] = true
	}
	for _, e := range h.entries[:k] {
		h.bytes -= int64(len(e.Bytes))
		if id := e.Record.Header.Operation; !retained[id] {
			dropped = append(dropped, id)
		}
	}
	for _, i := range h.selected[:j] {
		if r.seen != nil {
			delete(r.seen, h.entries[i].Record.Header.Operation)
		}
	}
	h.entries = slices.Clone(h.entries[k:])
	selected := make([]int, 0, len(h.selected)-j)
	for _, i := range h.selected[j:] {
		selected = append(selected, i-k)
	}
	h.selected = selected
	h.prefixes = slices.Clone(h.prefixes[j:])
	h.seals = slices.Clone(h.seals[s+1:])
	h.base, h.anchor = seq, anchor
	r.selection.Effects = slices.Clone(r.selection.Effects[j:])
	r.selection.Anchor = anchor
	return dropped, nil
}
