package daemoncli

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strings"

	"git.buetow.org/homelabfs/internal/checkpoint/closurestore"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/recovery"
	"git.buetow.org/homelabfs/internal/replication/receiver"
)

// An earlier receiver checkpoint names a frame the node had durably.
// Check every such claim, including a lower one hidden by a later word.
type restartCopies struct {
	a        record.NormalAuthority
	previous record.Launch
	order    []record.OriginStream
	claims   map[record.OriginStream][]restartClaim
	disputed *restartClaim
	present  bool
}

// Require the same local confirmation, including the identity of the
// frame which carried it, before making a permanent note of doubt.
type restartClaim struct {
	local, expected record.NormalRef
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
			if len(c.claims[f.Stream]) == 0 {
				c.order = append(c.order, f.Stream)
			}
			c.claims[f.Stream] = append(c.claims[f.Stream], restartClaim{frame.Ref, f.Sources[0].Last})
		}
	}
	return nil
}

// Run only at the end of the last origin scan. Keep the remaining
// byte and entry budgets. No received frame enters the origin reports.
func (c *restartCopies) verify(ctx context.Context, b *restartBudget, limits segment.OriginLimits) error {
	if _, err := b.Stat(ctx, closurestore.Root); !errors.Is(err, fs.ErrNotExist) {
		if err != nil {
			return err
		}
		return errors.New("restart: copy verification needs the closure checkpoint inventory")
	}
	streams, disk, err := receiver.RestartCopies(ctx, b.Backend, c.a, c.previous.Node)
	if err != nil {
		return err
	}
	c.present = len(streams) != 0
	b.Backend = disk
	// Directory enumeration can change between looks. Choose the same
	// first dispute even if several copies are short or disagree.
	slices.SortFunc(streams, func(a, b record.OriginStream) int {
		return strings.Compare(segment.OriginDirectory(a), segment.OriginDirectory(b))
	})
	for _, s := range streams {
		scan, err := recovery.ScanStream(ctx, b, s, limits)
		if err != nil {
			return err
		}
		for _, claim := range c.claims[s] {
			ref := claim.expected
			if ref.Sequence == 0 || ref.Sequence > uint64(len(scan.Frames)) || scan.Frames[ref.Sequence-1].Ref != ref {
				c.disputed = &claim
				return fmt.Errorf("restart: copy %s disagrees at %d: %w", s.Journal, ref.Sequence, segment.ErrCorrupt)
			}
		}
		if scan.Inspection.Torn != nil {
			return fmt.Errorf("restart: partial replica copy %s: %w", s.Journal, segment.ErrCorrupt)
		}
		delete(c.claims, s)
	}
	for _, s := range c.order {
		if missing := c.claims[s]; len(missing) > 0 {
			c.disputed = &missing[0]
			return fmt.Errorf("restart: %d confirmed copies missing: %w", len(c.claims), segment.ErrCorrupt)
		}
	}
	return ctx.Err()
}

// traceLoss runs only after quarantine. List and read both sides again
// with fresh budgets. This cannot clear the hold. A partial file alone,
// an unsupported layout or a failed read is no proof of a lost frame.
func (d *restartDisk) traceLoss(ctx context.Context, journal segment.Backend, st recovery.Status) error {
	first := d.copies.disputed
	if first == nil || st.Phase != recovery.LocalVerify || st.Hold != recovery.Quarantined || !st.LocalEvidence ||
		!st.Closure.Valid() || st.Closure != d.copies.a.Closure || st.RecoveryReady {
		return nil
	}
	again := restartDisk{journal: d.journal, limits: d.limits, current: d.current}
	streams, err := again.list(ctx, d.copies.a, d.copies.previous)
	if err != nil {
		return err
	}
	for _, s := range streams {
		if _, err := again.Scan(ctx, s); err != nil {
			second := again.copies.disputed
			if second == nil || *first != *second {
				return err
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			ref := first.expected
			text := fmt.Sprintf("Ordered restart twice found no matching copy of journal %s at confirmed frame %d.\n", ref.Stream.Journal, ref.Sequence)
			return receiver.MarkDoubt(ctx, journal, text)
		}
	}
	return ctx.Err()
}
