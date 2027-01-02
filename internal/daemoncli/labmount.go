package daemoncli

// The lab export for a kernel NFS client (key all_origin_nfs_lab_mount beside
// all_origin_nfs_lab, off by default; docs/design/Lab-mount.md). C runs the
// ordinary NFS front end over normalnode.LabMount. A listens too and passes
// every call to C (nfsfront.Relayer), so a client can mount at either.

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"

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

// labNoAuthority refuses a node that ran before and has no authority. Its export would stay closed for good: only a takeover opens it, and
// that needs a volume in which something was written.
const labNoAuthority = "all_origin_nfs_lab: this node ran before and has no authority (%s), so it stays out: before the volume is made the lab export takes only the first start of empty nodes, " +
	"and no takeover can help. Its data is kept. If this node had an authority before, put that file back. If the volume was never made, a new run needs a new control_dir on every node"

// labWaitsFor is what the export of a node waits for that ran before, with all_origin_nfs_lab_takeover.
func labWaitsFor(c Config) (labState, error) {
	behind, err := normalnode.HasSuccessorFiles(c.AllOriginAuthority)
	if err != nil {
		return labBehind, err
	}
	a, ok, err := normalnode.LoadAuthorityFile(c.AllOriginAuthority)
	isD := err == nil && ok && len(a.Volumes) == 1 && !slices.ContainsFunc(a.Volumes[0].Replicas, func(n fsapi.UUID) bool { return n.String() == c.NodeID })
	switch {
	case behind && isD:
		return labDBehind, nil
	case behind: // what the file of before says does not matter any more
		return labBehind, nil
	case err != nil:
		return labAgain, err
	case !ok:
		return labAgain, fmt.Errorf(labNoAuthority, c.AllOriginAuthority)
	case isD:
		return labDAgain, nil
	case a.Sequencer.Node.String() == c.NodeID:
		return labAAgain, nil
	case a.OwnerPartner.Node.String() == c.NodeID:
		return labBAgain, nil
	}
	return labAgain, nil
}

// seesCopies corrects what labWaitsFor said at the start, for a node beside the pair of a takeover. That one read the file of the first authority, and
// since then the copy of one node can have moved to the fourth one (docs/design/Fourth-node.md, slice 6). Or the daemon ran before the files of
// takeover-base came.
func (l *labNFS) seesCopies(client *normalnode.Client, log *slog.Logger) {
	if l.waits == labStarts {
		return // it is no start behind another one
	}
	beside, none := client.BesideThePair()
	now := labBehind
	if none {
		now = labDBehind
	}
	if !beside || now == l.waits || !l.facts.state.CompareAndSwap(int32(l.waits), int32(now)) {
		return
	}
	l.waits = now
	l.saysWhy(log)
}

const (
	labStopFirst = "First have the broker record the stop of each guest that was down. If only this daemon ended, end it cleanly once more, and then stop its guest too. "
	// labNoWrite is for a stop between the authority and the first time that the export of C opened, which makes the root. This node
	// cannot know whether another one has more.
	labNoWrite = ". If the refusal of takeover-start names no-selected-slot, the volume was never opened as far as that node knows, and no takeover will be possible: if no client ever wrote, " +
		"begin a new run with a new control_dir on every node, and keep the old ones. If this node alone got a new disk, keep the other two as they are: this one needs disk-fill --new-disk"
)

// saysWhy tells the operator of a node that ran before what to do. Nobody else will: the clients of a hard mount only hang.
func (l *labNFS) saysWhy(log *slog.Logger) {
	switch l.waits {
	case labAgain:
		log.Warn("lab NFS: this node started again, so it serves nothing and its export stays closed. Clients with a hard mount here hang until a person acts. " + labStopFirst +
			"Then give takeover-start at node C: with --stops-recorded, or with --cold if B was started again too. " +
			"If another node took over meanwhile, bring the files of takeover-base from it instead" + labNoWrite)
	case labAAgain:
		log.Warn("lab NFS: this node, A, started again, so it serves nothing and its export stays closed. Clients with a hard mount here or at C hang until a person acts. " +
			"First have the broker record the stop of each guest that was down. Then give takeover-start at node C: with --stops-recorded, also if only A was down, or with --cold if B was started again too. " +
			"Clients of A mount at C then. If another node took over meanwhile, bring the files of takeover-base from it instead" + labNoWrite)
	case labBAgain:
		log.Warn("lab NFS: this node, B, started again. A and C go on without it, and while they serve there is nothing to do now. Only if they do not, clients with a hard mount hang until a person acts. " + labStopFirst +
			"Then give takeover-start at node C with --cold: without B's earlier start each takeover from A needs that. If C is the lost node, give takeover-start at A with --owner-stays. " +
			"If another node took over meanwhile, bring the files of takeover-base from it instead" + labNoWrite)
	case labBehind:
		log.Warn("lab NFS: this node started again behind a takeover. It keeps copies, and its export stays closed until the next takeover names this start. " +
			"If no node serves the volume now, give takeover-start (docs/spec/Takeover part 21). Clients with a hard mount here hang until then")
	case labDAgain:
		log.Warn("lab NFS: this node, D, which keeps no copy, started again. The others go on without it, unless it went down within a write of its own. Clients with a hard mount here hang until then. " +
			"If another node took over meanwhile, which stops this guest too, bring the files of takeover-base from it, and the export opens by itself. If none did, only a takeover opens it. " + labStopFirst +
			"Then give takeover-start at node C, or at A with --owner-stays. Each of them gives up one of the other nodes too, and stops its guest (docs/design/Fourth-node.md)")
	case labDBehind:
		log.Info("lab NFS: this node, D, which keeps no copy, started behind a takeover. Its export opens by itself if this is its first start there, once it has the files of takeover-base and its sessions")
	default:
		return
	}
	l.facts.saw(l.waits)
}
