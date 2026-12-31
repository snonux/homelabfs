package daemoncli

// The inspection of a replica (key all_origin_replica_inspect, off by default; tasks cw3 and
// hb5; docs/Live-smoke-tests.md, "The inspected side"): the admin socket of replication-serve
// answers for this node's own replica, and "homelabfs replica-inspect" asks it.

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"path/filepath"

	"git.buetow.org/homelabfs/internal/admin"
)

// checkReplicaInspect validates the key. The rebuild begins at this node's checkpoint or with the
// empty volume, and reads every journal from there on. So it goes with nothing that gives other
// frames up, or puts emergency data beside them. Behind a takeover it begins at what the successor
// began with (normalnode/replica_base.go). Nobody has shown yet that it goes with checkpoints of
// the format of all_origin_nameless_end.
func checkReplicaInspect(c Config) error {
	switch {
	case !c.AllOriginReplicaInspect:
		return nil
	case !c.AllOriginClientIO: // it brings the catch-up, the admin socket and a baseline that every node knows
		return errors.New("all_origin_replica_inspect requires all_origin_client_io")
	case c.AllOriginNamelessEnd || c.AllOriginSnapshotHolder != "" || c.AllOriginEmergency || c.AllOriginTransition || c.AllOriginAcceptLoss || c.Trim:
		return errors.New("all_origin_replica_inspect excludes all_origin_nameless_end, _snapshot_holder, _emergency, _transition, _accept_loss and trim: it rebuilds the volume from this node's checkpoint and all frames behind it, and nobody has shown yet that it goes with these")
	}
	return nil
}

// runReplicaInspect asks the running daemon of the configured node and prints its answer. Any
// failure is an error and prints nothing.
func runReplicaInspect(ctx context.Context, args []string, output, stderr io.Writer) error {
	f := flag.NewFlagSet("replica-inspect", flag.ContinueOnError)
	f.SetOutput(stderr)
	config := f.String("config", "", "private version 1 JSON configuration file of the node whose replica is inspected")
	volume := f.String("volume", "", "UUID of the volume")
	slot := f.Uint64("slot", 0, "the checkpoint: serial of the selected slot")
	if err := f.Parse(args); err != nil {
		return err
	}
	if *config == "" || *volume == "" || *slot == 0 || f.NArg() != 0 {
		return errors.New("replica-inspect requires --config FILE, --volume UUID and --slot N above 0, and no positional arguments")
	}
	c, err := withSockets(loadStatusConfig(ctx, *config))
	if err != nil {
		return err
	}
	got, err := admin.CallReplicaInspect(ctx, filepath.Join(c.ControlDir, serveAdminSocket), admin.ReplicaInspectRequest{Volume: *volume, Slot: *slot})
	if err != nil {
		return err
	}
	if got.Node != c.NodeID {
		return fmt.Errorf("node %s answered, not %s", got.Node, c.NodeID)
	}
	return json.NewEncoder(output).Encode(got)
}
