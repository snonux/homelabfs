package daemoncli

// The lab export for a kernel NFS client (key all_origin_nfs_lab_mount beside
// all_origin_nfs_lab, off by default; docs/design/Lab-mount.md). C runs the
// ordinary NFS front end over normalnode.LabMount. A listens too and passes
// every call to C (nfsfront.Relayer), so a client can mount at either.

import (
	"context"
	"errors"

	"git.buetow.org/homelabfs/internal/admission"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/nfsfront"
	"git.buetow.org/homelabfs/internal/normalnode"
)

// mountFront is labNFS.front for a kernel client.
func mountFront(ctx context.Context, client *normalnode.Client) (nfsfront.Config, labEnd, error) {
	generation, err := client.RecoveryGeneration()
	if err != nil {
		return nfsfront.Config{}, nil, err
	}
	relay, err := client.LabRelay()
	if err == nil {
		return nfsfront.Config{Generation: generation, Relay: relay, FinalRefusal: labRefusal{relay}}, relay, nil
	}
	if !errors.Is(err, fsapi.Unsupported) {
		return nfsfront.Config{}, nil, err
	}
	mount, err := client.LabMount(ctx)
	if err != nil {
		return nfsfront.Config{}, nil, err
	}
	// A's planner checks the permission of every READ and WRITE, so a cached
	// open handle would save nothing.
	return nfsfront.Config{Generation: generation, Service: mount, FinalRefusal: labRefusal{mount}, OpenHandles: -1, Shared: true}, mount, nil
}

// labRefusal is final once the end has ended: a client that is told to wait
// (JUKEBOX) would wait for ever.
type labRefusal struct{ end labEnd }

func (r labRefusal) FinalRefusal() (fsapi.Errno, bool) { return fsapi.IO, r.end.Failed() }

// largeViewLimits are serveViewLimits for all_origin_nfs_lab_large: 512 KiB instead of 64,
// and 255 changes instead of 63. Without all_origin_retirement A keeps a version and a claim
// of every change until the run ends, so this is then the end of the volume. Dependencies has
// room for a source of each launch of C, of which there are transport.MaxReturns+1.
var largeViewLimits = func() logicalview.Limits {
	l := serveViewLimits
	l.MaxSnapshotBytes, l.Versions, l.Claims, l.Identities, l.Dependencies = 512<<10, 256, 256, 1024, 128
	return l
}()

// largeRoles gives A's view these limits and the budget to be held and recovered: 172
// MiB and 649 MiB of accounting, of which a run uses a part.
//
// It comes after retirementRoles, whose ledger it keeps and counts.
func largeRoles(r *normalnode.RoleConfig) error {
	ledger := r.Limits.Ledger
	r.Limits = largeViewLimits
	r.Limits.Ledger = ledger
	view, recovery, err := r.Limits.Room()
	if err != nil {
		return err
	}
	if ledger != 0 {
		view += normalnode.RetirementRoom(r.Limits)
	}
	config := serveBudgetConfig(64 << 20)
	for class, more := range map[admission.Class]uint64{admission.Memory: view, admission.Recovery: recovery} {
		pool := &config.Pools[class]
		for _, l := range []*admission.Resources{&pool.Global, &pool.PerPeer, &pool.PerVolume} {
			l.Bytes, l.OwnerRAM = l.Bytes+more, l.OwnerRAM+more // beside what else is in the class
		}
	}
	r.Budget, err = admission.New(config)
	return err
}

// labLogicalBytes is how much a volume of the lab export takes.
func labLogicalBytes(c Config) int64 {
	if c.AllOriginNFSLabLarge {
		return largeViewLimits.MaxSnapshotBytes
	}
	return serveViewLimits.MaxSnapshotBytes
}

// frontEndStays says whether the daemon of c has a front end that a takeover could not close. The export of a mount over a takeover is
// a part of the daemon and keeps nothing for its clients, so it ends with the launch that the join record names.
func frontEndStays(c Config) bool { return hasLabNFSKey(c) && !c.AllOriginNFSLabTakeover }
