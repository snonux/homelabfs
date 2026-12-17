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
