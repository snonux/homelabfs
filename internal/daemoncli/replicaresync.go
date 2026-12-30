package daemoncli

// A replica that fell behind fetches a checkpoint (key all_origin_replica_resync, off by
// default; task hb5; docs/spec/Checkpoints.md, "Ask a replica to resync"). The key lets the
// admin socket of replication-serve take the operator's request at A, and
// "homelabfs replica-resync" sends it.

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"path/filepath"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/fsapi"
)

// checkReplicaResync validates the key. An installed checkpoint takes the place of a replica's
// older frames. So the key goes with nothing that reads those from their first frame
// (replica inspection, a restart or takeover, all behind all_origin_readiness), nor with what
// nobody has shown to be harmless beside it. Some of these exclude all_origin_checkpoints
// themselves; they are here too, so that a change there opens nothing here.
//
// It goes with the lab mount, also the larger one, on a volume that goes on (docs/design/Lab-mount.md).
// With all_origin_nfs_lab_restart node C keeps no copies and B none of C's, so there is nothing
// to give up for a checkpoint.
func checkReplicaResync(c Config) error {
	switch {
	case !c.AllOriginReplicaResync:
		return nil
	case !c.AllOriginRetirement || !c.AllOriginAdmin: // it brings the checkpoints and the copies
		return errors.New("all_origin_replica_resync requires all_origin_retirement and all_origin_admin")
	case c.AllOriginReplicaInspect || hasLabNFSKey(c) && (!c.AllOriginNFSLabMount || c.AllOriginNFSLabRestart) || c.Trim || c.AllOriginReadiness || c.AllOriginTransition || c.AllOriginTakeover ||
		c.AllOriginEmergency || c.AllOriginAcceptLoss || c.AllOriginSnapshotHolder != "" || c.AllOriginNamelessEnd:
		return errors.New("all_origin_replica_resync excludes all_origin_replica_inspect, all_origin_nfs_lab without _mount, all_origin_nfs_lab_restart, all_origin_readiness, _transition, _takeover, _emergency, _accept_loss, _snapshot_holder, _nameless_end and trim: nobody has shown yet that they go with a replica that gave up its older frames")
	}
	return nil
}

const replicaResyncHelp = `usage: homelabfs replica-resync --config FILE --volume UUID --replica NODE

Run it at A, the node that orders the writes, with A's configuration. It asks A's daemon to
have the replica NODE fetch A's newest checkpoint. For a replica that is far behind: nothing
starts this by itself. Needs all_origin_replica_resync on every node.

A writes a durable order. The replica then fetches and installs the checkpoint and gives up
its older frames for it. A ends the order once the replica has confirmed it. The command
returns when the order is written, not when the replica is done.

Prints one JSON object. If the outcome is unknown, ask again: an order that is there already
is not written twice.
`

// runReplicaResync sends the request to the running daemon of the configured node, which must
// be A, and prints its answer. Any failure is an error and prints nothing.
func runReplicaResync(ctx context.Context, args []string, output, stderr io.Writer) error {
	f := flag.NewFlagSet("replica-resync", flag.ContinueOnError)
	f.SetOutput(stderr)
	f.Usage = func() {
		_, _ = io.WriteString(stderr, replicaResyncHelp)
		f.PrintDefaults()
	}
	config := f.String("config", "", "private version 1 JSON configuration file of A")
	volume := f.String("volume", "", "UUID of the volume")
	replica := f.String("replica", "", "node UUID of the replica that shall fetch the checkpoint")
	if err := f.Parse(args); err != nil {
		return err
	}
	if *config == "" || *volume == "" || *replica == "" || f.NArg() != 0 {
		return errors.New("replica-resync requires --config FILE, --volume UUID and --replica NODE, and no positional arguments")
	}
	c, err := withSockets(loadStatusConfig(ctx, *config))
	if err != nil {
		return err
	}
	if err := checkResyncTarget(c, *volume, *replica); err != nil {
		return err
	}
	got, err := admin.CallReplicaResync(ctx, filepath.Join(c.ControlDir, serveAdminSocket), admin.ReplicaResyncRequest{Volume: *volume, Replica: *replica})
	if err != nil {
		return err
	}
	return json.NewEncoder(output).Encode(got)
}

// checkResyncTarget says before anything is sent what the daemon would only call denied.
func checkResyncTarget(c Config, volume, replica string) error {
	for _, v := range [][2]string{{"--volume", volume}, {"--replica", replica}} {
		if _, err := fsapi.ParseUUID(v[1]); err != nil {
			return fmt.Errorf("replica-resync: %s %q: %w", v[0], v[1], err)
		}
	}
	switch {
	case !c.AllOriginReplicaResync:
		return errors.New("replica-resync needs all_origin_replica_resync in the configuration, on every node")
	case volume != c.VolumeID:
		return fmt.Errorf("replica-resync: volume %s is not the one of this configuration, %s", volume, c.VolumeID)
	case replica == c.NodeID:
		return fmt.Errorf("replica-resync: %s is the node of this configuration; run the command at A, with A's configuration, and name the replica", replica)
	}
	return nil
}
