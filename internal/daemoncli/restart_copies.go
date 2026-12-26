package daemoncli

import (
	"context"
	"errors"
	"fmt"
	"io/fs"

	"git.buetow.org/homelabfs/internal/checkpoint/closurestore"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/recovery"
	"git.buetow.org/homelabfs/internal/replication/receiver"
)

// An earlier receiver checkpoint names a frame the node had durably.
// Check every such claim, including a lower one hidden by a later word.
type restartCopies struct {
	a      record.NormalAuthority
	self   record.UUID
	claims map[record.OriginStream][]record.NormalRef
}

func (c *restartCopies) remember(scan recovery.Scan) error {
	for _, frame := range scan.Frames {
		if frame.Ref.Kind != record.NormalFrontierKind {
			continue
		}
		f, err := receiver.ValidateCheckpoint(frame.Record)
		if err != nil {
			return err
		}
		if f.Durable > 0 {
			c.claims[f.Stream] = append(c.claims[f.Stream], f.Sources[0].Last)
		}
	}
	return nil
}

// Run only at the end of the last origin scan. Keep the remaining
// byte and entry budgets. No received frame enters the origin reports.
func (c *restartCopies) verify(ctx context.Context, b *restartBudget, limits segment.OriginLimits) error {
	if _, err := b.Backend.Stat(ctx, closurestore.Root); !errors.Is(err, fs.ErrNotExist) {
		if err != nil {
			return err
		}
		return errors.New("restart: copy verification needs the closure checkpoint inventory")
	}
	streams, disk, err := receiver.RestartCopies(ctx, b.Backend, c.a, c.self)
	if err != nil {
		return err
	}
	b.Backend = disk
	for _, s := range streams {
		scan, err := recovery.ScanStream(ctx, b, s, limits)
		if err != nil {
			return err
		}
		if scan.Inspection.Torn != nil {
			return fmt.Errorf("restart: partial replica copy %s: %w", s.Journal, segment.ErrCorrupt)
		}
		for _, ref := range c.claims[s] {
			if ref.Sequence == 0 || ref.Sequence > uint64(len(scan.Frames)) || scan.Frames[ref.Sequence-1].Ref != ref {
				return fmt.Errorf("restart: copy %s disagrees at %d: %w", s.Journal, ref.Sequence, segment.ErrCorrupt)
			}
		}
		delete(c.claims, s)
	}
	if len(c.claims) > 0 {
		return fmt.Errorf("restart: %d confirmed copies missing: %w", len(c.claims), segment.ErrCorrupt)
	}
	return ctx.Err()
}
