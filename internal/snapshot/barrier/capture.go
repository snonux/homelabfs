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
// Publish stores the encoded manifest under its digest; it returns only once
// the manifest is durable, because CUT then names it. Without Publish the
// caller keeps the manifest itself.
type ClosureCapturer struct {
	View    func(ctx context.Context, closure record.UUID) (closure.View, closure.Meta, error)
	Publish func(ctx context.Context, digest record.Hash, manifest []byte) error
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
	out, err := FromCheckpoint(m)
	if err != nil || c.Publish == nil {
		return out, err
	}
	raw, err := record.EncodeClosureCheckpoint(m)
	if err == nil {
		err = c.Publish(ctx, out.Checkpoint, raw)
	}
	if err != nil {
		return Capture{}, fmt.Errorf("barrier: publish the checkpoint: %w", err)
	}
	return out, nil
}

// FromStart is FromCheckpoint for a start inside an authority with transactions. What a set is restored from is in its own snapshots, and
// the nodes trim below a later start of the running volume as without a set. So the floor of each stream is the frame at the cut, which
// stays until then, and not the first one that the start covers.
func FromStart(c record.MixedClosureCheckpoint) (Capture, error) {
	d, err := record.MixedClosureCheckpointDigest(c)
	if err != nil {
		return Capture{}, err
	}
	m := c.Manifest
	if c.Mixed.Inside == nil || c.Mixed.Start == nil || len(m.Volumes) == 0 || len(m.Sources) == 0 || len(m.Unresolved) > 0 {
		return Capture{}, errors.New("barrier: no whole start inside an authority")
	}
	out := Capture{Authority: m.Authority, Checkpoint: d}
	for _, v := range m.Volumes {
		out.Cuts = append(out.Cuts, record.NormalCut{Volume: v.Volume, Selected: v.Cut})
	}
	for _, s := range m.Sources {
		out.Floors = append(out.Floors, snapshot.Floor{Stream: s.Stream, Floor: max(s.Through, 1)})
	}
	snapshot.SortCuts(out.Cuts)
	snapshot.SortFloors(out.Floors)
	return out, nil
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
