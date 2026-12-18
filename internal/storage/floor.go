package storage

import (
	"context"
	"fmt"

	"git.buetow.org/homelabfs/internal/index"
)

// The one trim mechanism (storage step S6, docs/design/Storage-core-S5-plan.md
// section 2, K4; design 5.5). The committer's C3 raises the journal floor
// of record K+1 to record K's next_floor only if every holder lets it go;
// T2 then unlinks the closed segments at or below the committed floor. A
// replica condition (tasks 105, 8r3) is one more FloorHolder, never a
// second trim.

// FloorHolder is one reason to keep journal frames.
type FloorHolder interface {
	// Name names the holder in refusals and status.
	Name() string
	// Keep returns the oldest journal frame this holder still needs if the
	// floor became candidate, or Unknown. It reads values published at the
	// cut and must not wait for the worker.
	Keep(ctx context.Context, candidate index.Mark) (Need, error)
}

// Need is a holder's answer. None: it needs no frame at or below the
// candidate. Unknown: it cannot tell, which blocks every raise. Otherwise
// From is the oldest frame it needs.
type Need struct {
	Unknown, None bool
	From          index.FrameRef
}

// Blocked is one holder that kept the floor where it was, and why.
type Blocked struct {
	Holder, Reason string
}

// TrimmedJournal unlinks the closed journal segments at or below a
// committed floor (T2, design 5.5). The service implements it over its
// journal; storage only calls it, off the worker, after C5 of a commit
// that names that floor (Config.Trimmer).
type TrimmedJournal interface {
	Trim(ctx context.Context, floor index.Mark) error
}

// MarkSequence is the journal sequence of a mark (0 for none).
func MarkSequence(m index.Mark) uint64 { return m.Frame.Position.Sequence }

// ChooseFloor is C3: the floor becomes next only if next is above old and
// every holder answers None or a From above next; otherwise it stays old.
// An Unknown answer or an error keeps old and is reported.
func ChooseFloor(ctx context.Context, old, next index.Mark, holders []FloorHolder) (index.Mark, []Blocked) {
	if MarkSequence(next) <= MarkSequence(old) {
		return old, nil
	}
	var blocked []Blocked
	for _, h := range holders {
		need, err := h.Keep(ctx, next)
		switch {
		case err != nil:
			blocked = append(blocked, Blocked{h.Name(), err.Error()})
		case need.Unknown:
			blocked = append(blocked, Blocked{h.Name(), "unknown"})
		case need.None:
		case need.From.Position.Sequence > MarkSequence(next):
		default:
			blocked = append(blocked, Blocked{h.Name(), fmt.Sprintf("needs frame %d", need.From.Position.Sequence)})
		}
	}
	if len(blocked) > 0 {
		return old, blocked
	}
	return next, nil
}
