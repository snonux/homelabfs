package daemoncli

// The lab export for a kernel NFS client (key all_origin_nfs_lab_mount beside
// all_origin_nfs_lab, off by default; docs/design/Lab-mount.md). C runs the
// ordinary NFS front end over normalnode.LabMount. A listens too and passes
// every call to C (nfsfront.Relayer), so a client can mount at either.

import (
	"context"
	"errors"

	"git.buetow.org/homelabfs/internal/fsapi"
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
