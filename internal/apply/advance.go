package apply

import (
	"bytes"
	"context"
	"fmt"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/segment"
)

// Advance verifies an append-only extension of this Replay result and installs
// only newly selected effects into the same workspace. The caller must exclude
// reads, journal mutation and all other use of Result/Store throughout this call,
// retaining external authority/closure gates. Any failure poisons this result;
// recovery then requires Replay or Resume with fresh roots. A Replay result
// requires a complete bounded genesis reader; a Resume result requires its
// verified checkpoint suffix reader and retains the archive internally. This
// grants no checkpoint, retention or normal acknowledgement authority.
func (r *Result) Advance(ctx context.Context, source *segment.Reader, selection Selection) error {
	if source == nil {
		r.blocked = true
		return fsapi.Unavailable
	}
	if len(r.archive) != 0 {
		return r.advance(ctx, &baselineReader{entries: r.archive, suffix: source}, selection)
	}
	return r.advance(ctx, source, selection)
}

func (r *Result) advance(ctx context.Context, source entryReader, selection Selection) (err error) {
	if r.blocked || r.Store == nil || len(r.selection.Effects) == 0 || source == nil {
		r.blocked = true
		return fsapi.Unavailable
	}
	defer func() {
		if err != nil {
			r.blocked = true
		}
	}()
	selection = cloneSelection(selection)
	h, err := readHistory(ctx, source, selection, r.config)
	if err != nil {
		return err
	}
	if h.base != r.history.base || len(h.entries) < len(r.history.entries) || len(selection.Effects) < len(r.selection.Effects) {
		return fsapi.Stale
	}
	for i, e := range r.history.entries {
		if !bytes.Equal(e.Bytes, h.entries[i].Bytes) {
			return fmt.Errorf("%w: source prefix changed", fsapi.Stale)
		}
	}
	for i, e := range r.selection.Effects {
		if e != selection.Effects[i] {
			return fmt.Errorf("%w: selected prefix changed", fsapi.Stale)
		}
	}
	if len(selection.Proof) == 0 || len(selection.Proof) > 1<<20 {
		return fsapi.Invalid
	}
	if err = r.config.Authorizer.Authorize(ctx, Authorization{cloneSelection(selection), h.sum}); err != nil {
		return err
	}
	seen := make(map[fsapi.UUID][32]byte)
	for _, index := range r.history.selected {
		e := r.history.entries[index]
		sum, eerr := effectIdentity(e.Record)
		if eerr != nil {
			return eerr
		}
		seen[e.Record.Header.Operation] = sum
	}
	return r.applyNew(ctx, h, selection, seen)
}

// applyNew installs the effects h selects beyond r.selection, in order, and
// then adopts h and selection. seen holds the effect identity of every
// operation already selected; it is updated in place and kept for the next
// AdvanceAppended. Any error poisons r (advance's and AdvanceAppended's
// deferred block).
//
// Storage step S4a: applying an effect writes no catalog image, no APPLIED
// and no durability barrier. The acknowledged state is the journal; the
// store is rebuilt from it at every start. Only SuspendRestart, the frozen
// controlled restart, makes the applied cut durable and publishes it.
func (r *Result) applyNew(ctx context.Context, h history, selection Selection, seen map[fsapi.UUID][32]byte) (err error) {
	for n := len(r.selection.Effects); n < len(h.selected); n++ {
		e := h.entries[h.selected[n]]
		if err = hit(ctx, r.config, BeforeApply); err != nil {
			return err
		}
		sum, eerr := effectIdentity(e.Record)
		if eerr != nil {
			return eerr
		}
		old, duplicate := seen[e.Record.Header.Operation]
		if duplicate && old != sum {
			return fsapi.Stale
		}
		h.noteSeal(r.Store, n, r.Slots)
		if !duplicate {
			op, eerr := operation(ctx, r.Store, h, e, r.Slots+1)
			if eerr != nil {
				return eerr
			}
			if op != nil {
				if err = r.Store.ApplyAt(ctx, *op, h.mark(n, r.Slots+1)); err != nil {
					return err
				}
				r.Slots++
			} else {
				r.Store.Note(h.mark(n, r.Slots))
			}
		} else {
			r.Store.Note(h.mark(n, r.Slots))
		}
		seen[e.Record.Header.Operation] = sum
		if err = hit(ctx, r.config, AfterApply); err != nil {
			return err
		}
		r.Applied = e.Reference
	}
	r.selection, r.history, r.seen = selection, h, seen
	return nil
}
