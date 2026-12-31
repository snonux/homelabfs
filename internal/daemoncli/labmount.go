package daemoncli

// The lab export for a kernel NFS client (key all_origin_nfs_lab_mount beside
// all_origin_nfs_lab, off by default; docs/design/Lab-mount.md). C runs the
// ordinary NFS front end over normalnode.LabMount. A listens too and passes
// every call to C (nfsfront.Relayer), so a client can mount at either.

import (
	"context"
	"errors"
	"log/slog"

	"git.buetow.org/homelabfs/internal/admission"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/nfsfront"
	"git.buetow.org/homelabfs/internal/normalnode"
)

// mountFront is labNFS.front for a kernel client.
func mountFront(ctx context.Context, client *normalnode.Client) (nfsfront.Config, labEnd, error) {
	relay, err := client.LabRelay()
	if err == nil {
		return nfsfront.Config{Relay: relay, FinalRefusal: labRefusal{relay}}, relay, nil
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
	return nfsfront.Config{Service: mount, FinalRefusal: labRefusal{mount}, OpenHandles: -1, Shared: true}, mount, nil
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

// labWaitsFor is what the export of a node waits for that ran before, with all_origin_nfs_lab_takeover.
func labWaitsFor(c Config) (labState, error) {
	behind, err := normalnode.HasSuccessorFiles(c.AllOriginAuthority)
	if behind {
		return labBehind, err
	}
	return labAgain, err
}

// saysWhy tells the operator of a node that ran before what to do. Nobody else will: the clients of a hard mount only hang.
func (l *labNFS) saysWhy(log *slog.Logger) {
	switch l.waits {
	case labAgain:
		log.Warn("lab NFS: this node started again, so it serves nothing and its export stays closed. Clients with a hard mount here hang until a person acts. " +
			"First have the broker record the stop of each guest that was down; if only this daemon ended, stop its guest too. Then give takeover-start at node C: with --stops-recorded " +
			"if only C was down, with --cold if B was. If another node took over meanwhile, bring the files of takeover-base from it instead")
	case labBehind:
		log.Warn("lab NFS: this node started again behind a takeover. It keeps copies, and its export stays closed until the next takeover names this start. " +
			"If no node serves the volume now, give takeover-start (docs/spec/Takeover part 21). Clients with a hard mount here hang until then")
	default:
		return
	}
	l.facts.saw(l.waits)
}
