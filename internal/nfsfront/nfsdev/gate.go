package nfsdev

import (
	"context"

	"git.buetow.org/homelabfs/internal/apply"
	"git.buetow.org/homelabfs/internal/failpoint"
	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/nfsbudget"
	"git.buetow.org/homelabfs/internal/storage"
)

// GateOptions are the storage switches and probes of one open of the o55
// power-cut gate. The zero value opens the volume as OpenWithBudget does.
type GateOptions struct {
	// Reuse and Trim are the storage switches of steps S5 and S6; Trim
	// needs Reuse, so it sets it.
	Reuse, Trim bool
	// Sizes shortens segments and intervals so that a short run rotates,
	// commits and trims many times.
	Sizes TrimSizes
	// Failpoints is hit at the store's named points; nil hits none.
	Failpoints *failpoint.Registry
	// SegmentStage is called at each stage of the journal writer and of its
	// recovery ("before-rename", "after-create", ...); nil calls nothing.
	SegmentStage func(stage string) error
	// Source wraps the root that holds the journal, so that the gate sees the
	// errors of its files, which no answer to a client names; nil changes nothing.
	Source func(storage.Filesystem) storage.Filesystem
}

// OpenGate opens a disposable volume for the power-cut gate (task o55). Only
// internal/powercut calls it; every other open is unchanged.
func OpenGate(ctx context.Context, dir string, b nfsbudget.Budget, o GateOptions) (*Volume, error) {
	var probes []func(storage.Filesystem) storage.Filesystem
	if o.Source != nil {
		probes = append(probes, o.Source)
	}
	return open(ctx, dir, func(c *fsservice.Config) error {
		c.Limits = fsservice.Limits{}
		err := b.Apply(c)
		c.Storage.Reuse, c.Storage.Trim = o.Reuse || o.Trim, o.Trim
		if o.Sizes.SegmentBytes != 0 {
			c.Segment.MaximumBytes = o.Sizes.SegmentBytes
		}
		if o.Sizes.IntervalBytes != 0 {
			c.Storage.IntervalBytes = o.Sizes.IntervalBytes
		}
		if fp := o.Failpoints; fp != nil {
			c.Storage.Failpoints = fp
			c.Apply.Hook = func(ctx context.Context, at apply.Boundary) error {
				return fp.Hit(ctx, failpoint.Name("apply."+string(at)))
			}
		}
		if o.SegmentStage != nil {
			c.Segment.Failpoint, c.Segment.Recovery.Failpoint = o.SegmentStage, o.SegmentStage
		}
		return err
	}, probes...)
}
