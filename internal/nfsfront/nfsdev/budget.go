package nfsdev

import (
	"context"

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
