package barrier

import (
	"context"
	"errors"
	"fmt"

	"git.buetow.org/homelabfs/internal/checkpoint/closure"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/snapshot"
)

// ClosureCapturer is the production Capturer: View supplies the committed
// durable view of the closure at the gate, and checkpoint/closure.Capture
// builds and verifies the checkpoint (Verify and VerifyFrames) from it.
type ClosureCapturer struct {
	View func(ctx context.Context, closure record.UUID) (closure.View, closure.Meta, error)
}

// Capture captures the closure's checkpoint and derives the CUT values.
func (c ClosureCapturer) Capture(ctx context.Context, id record.UUID) (Capture, error) {
	v, meta, err := c.View(ctx, id)
	if err != nil {
		return Capture{}, fmt.Errorf("barrier: closure view: %w", err)
	}
	if v.Authority.Closure != id {
		return Capture{}, errors.New("barrier: closure view of another closure")
	}
	m, err := closure.Capture(v, meta)
	if err != nil {
		return Capture{}, err
	}
	return FromCheckpoint(m)
}

// FromCheckpoint derives the CUT values of a verified closure checkpoint:
// its digest D, its authority, one NormalCut per volume cut and one SNAPSHOT
// floor per source stream at the stream's archive Anchor (the first sequence
// the checkpoint chain archives), so every frame the checkpoint references
// stays protected (decided 2026-12-13 under the owner's delegation).
func FromCheckpoint(m record.ClosureCheckpoint) (Capture, error) {
	d, err := record.ClosureCheckpointDigest(m)
	if err != nil {
		return Capture{}, err
	}
	if len(m.Volumes) == 0 || len(m.Sources) == 0 {
		return Capture{}, errors.New("barrier: checkpoint without volume or source cuts")
	}
	c := Capture{Authority: m.Authority, Checkpoint: d}
	for _, v := range m.Volumes {
		c.Cuts = append(c.Cuts, record.NormalCut{Volume: v.Volume, Selected: v.Cut})
	}
	for _, s := range m.Sources {
		c.Floors = append(c.Floors, snapshot.Floor{Stream: s.Stream, Floor: s.Anchor})
	}
	snapshot.SortCuts(c.Cuts)
	snapshot.SortFloors(c.Floors)
	return c, nil
}
