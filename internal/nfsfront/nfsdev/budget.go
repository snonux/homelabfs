package nfsdev

import (
	"context"

	"git.buetow.org/homelabfs/internal/failpoint"
	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/nfsbudget"
)

// OpenWithBudget opens the volume with an explicit NFS volume budget (task
// e55): the logical, journal, replay and storage limits are set together and
// checked by nfsbudget. Open and OpenWithLimits are unchanged.
func OpenWithBudget(ctx context.Context, dir string, b nfsbudget.Budget) (*Volume, error) {
	return open(ctx, dir, func(c *fsservice.Config) error {
		c.Limits = fsservice.Limits{}
		return b.Apply(c)
	})
}

// OpenWithOperations is OpenWithBudget with another limit of operation
// receipts, for tests that fill the journal history (task 2c5).
func OpenWithOperations(ctx context.Context, dir string, b nfsbudget.Budget, operations int) (*Volume, error) {
	return open(ctx, dir, func(c *fsservice.Config) error {
		c.Limits = fsservice.Limits{}
		if err := b.Apply(c); err != nil {
			return err
		}
		c.Storage.Limits.Operations = operations
		return nfsbudget.Check(*c)
	})
}

// OpenReusing is OpenWithBudget with storage step S5's Reuse switch on
// (tests and the o55 gate only; plan 8): the workspace of the previous
// start is reused when its checkpoint verifies, else rebuilt from
// genesis in a new one.
func OpenReusing(ctx context.Context, dir string, b nfsbudget.Budget) (*Volume, error) {
	return open(ctx, dir, func(c *fsservice.Config) error {
		c.Limits = fsservice.Limits{}
		err := b.Apply(c)
		c.Storage.Reuse = true
		return err
	})
}

// TrimSizes are test sizes for OpenTrimming: zero keeps the default.
type TrimSizes struct {
	// SegmentBytes is the journal segment size (the volume's default is 1 MiB).
	SegmentBytes uint64
	// IntervalBytes is the checkpoint interval (storage default).
	IntervalBytes int64
	// Failpoints are the test points of the store and of the open; nil, as
	// everywhere outside tests, has none.
	Failpoints *failpoint.Registry
}

// OpenTrimming is OpenReusing with storage step S6's Trim switch on as
// well (tests and the o55 gate only; the daemon key is deferred like K17):
// closed journal segments behind a verified checkpoint's floor are
// unlinked. S6b: a kill in the middle of a rewrite reopens under the S6b
// merge rule, with every accepted block counted (RedoUnverified). It is
// for tests and the o55 gate only, until o55 (S7) has passed.
func OpenTrimming(ctx context.Context, dir string, b nfsbudget.Budget, sizes TrimSizes) (*Volume, error) {
	return open(ctx, dir, func(c *fsservice.Config) error {
		c.Limits = fsservice.Limits{}
		err := b.Apply(c)
		c.Storage.Reuse, c.Storage.Trim = true, true
		c.Storage.Failpoints = sizes.Failpoints
		if sizes.SegmentBytes != 0 {
			c.Segment.MaximumBytes = sizes.SegmentBytes
		}
		if sizes.IntervalBytes != 0 {
			c.Storage.IntervalBytes = sizes.IntervalBytes
		}
		return err
	})
}
