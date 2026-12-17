package daemoncli

import (
	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/nfsbudget"
)

// nfsServiceConfig is serviceConfig for an NFS-served volume with an explicit,
// reviewed budget (task e55): the logical, journal, replay and storage limits
// come from nfsbudget and are checked together. It is not wired to any
// command yet (daemon configuration is task 855). serviceConfig, and with it
// the 4 MiB controlled profile and OpenControlled, are unchanged.
func nfsServiceConfig(v volumeIdentity, b nfsbudget.Budget) (fsservice.Config, error) {
	c, err := serviceConfig(v)
	if err != nil {
		return c, err
	}
	c.Limits = fsservice.Limits{}
	if err := b.Apply(&c); err != nil {
		return fsservice.Config{}, err
	}
	return c, nil
}
