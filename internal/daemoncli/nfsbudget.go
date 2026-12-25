package daemoncli

import (
	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/nfsbudget"
)

// nfsServiceConfig is serviceConfig for an NFS-served volume with an explicit,
// reviewed budget (task e55): the logical, journal, replay and storage limits
// come from nfsbudget and are checked together. Only nfs-serve uses it (task
// 855, nfs_logical_bytes). serviceConfig, and with it the 4 MiB controlled
// profile and OpenControlled, are unchanged.
func nfsServiceConfig(v volumeIdentity, b nfsbudget.Budget) (fsservice.Config, error) {
	c, err := serviceConfig(v)
	if err != nil {
		return c, err
	}
	c.Limits = fsservice.Limits{}
	c.DiskReserve = true // task el5: a full dataset refuses growth and stays open
	if err := b.Apply(&c); err != nil {
		return fsservice.Config{}, err
	}
	// Unlinked files free their space (task 265): the local policy of the
	// disposable profile reclaims orphans that nothing holds; nfs-serve
	// installs the front end's reference check.
	if c.Reclamation, err = fsservice.NewLocalReclamation(*c.Validation); err != nil {
		return fsservice.Config{}, err
	}
	return c, nil
}
