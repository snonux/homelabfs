package normalnode

import (
	"context"
	"errors"
	"fmt"
	"io"

	"git.buetow.org/homelabfs/internal/checkpoint/baseline"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
)

// errAnswersIncomplete refuses to serve: an origin in doubt could never end its call.
var errAnswersIncomplete = errors.New("normalnode: the answers table cannot be built again")

// restoreAnswers builds the answers table of the slots up to b's cut again (task 9d5, slice
// 6c4): the cut, grant and result of each slot from its claim, and the bytes of A's
// acceptance from own, A's own journal. One slot without its exact acceptance refuses the
// whole table. b needs its reader (ClaimsFrom). Only tests call it until slice 6e.
func restoreAnswers(ctx context.Context, b baseline.Baseline, own CheckpointSource) (*answers, error) {
	t := &answers{}
	waiting := map[record.NormalRef]uint64{} // the slot of each result without its acceptance
	err := b.EachClaim(ctx, func(c logicalview.Claim) error {
		if c.Stage.Slot.Authority != b.Cut.Slot.Authority {
			return nil // nobody answers for an earlier authority
		}
		result, err := record.NormalReference(c.Evidence.Result)
		if err != nil {
			return err
		}
		waiting[result] = c.Stage.Slot.Serial
		_, err = t.record(c.Evidence.Selected)
		return err
	})
	if err != nil {
		return nil, err
	}
	if err := t.acceptancesFrom(ctx, own, waiting); err != nil {
		return nil, fmt.Errorf("%w: %w", errAnswersIncomplete, err)
	}
	for _, serial := range waiting {
		return nil, fmt.Errorf("%w: %d slots have no acceptance in A's journal, slot %d among them", errAnswersIncomplete, len(waiting), serial)
	}
	return t, nil
}

// acceptancesFrom reads own and finishes the slot of each acceptance whose result waits.
func (t *answers) acceptancesFrom(ctx context.Context, own CheckpointSource, waiting map[record.NormalRef]uint64) error {
	cursor, err := own.Cursor(ctx, nil)
	if err != nil {
		return err
	}
	for len(waiting) > 0 {
		if err := ctx.Err(); err != nil {
			return err
		}
		raw, _, err := cursor.Next(ctx)
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		r, err := record.DecodeNormal(raw)
		if err != nil {
			return err
		}
		p, ok := r.Payload.(record.MemoryAcceptance)
		if !ok || p.Phase != resultPhase {
			continue
		}
		if serial, ok := waiting[p.Target]; ok {
			if err := t.finishAt(serial, p.Target, raw); err != nil {
				return err
			}
			delete(waiting, p.Target)
		}
	}
	return nil
}
