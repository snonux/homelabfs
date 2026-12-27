package daemoncli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/snapshot/zfshold"
)

// "homelabfs snapshot hold" (task 9b5) is the storage side of a held barrier,
// run once on each storage host. It is the one command that changes datasets:
// it snapshots and holds the allowlisted ones of this node (zfshold) and leaves
// their acks in --out. The sequencer takes them by "snapshot hold-ack". Without
// all_origin_snapshot_holder it does nothing.

// holdHost is this machine's ZFS; tests put a model in its place.
var holdHost = zfshold.Host{ZFS: zfshold.Command, DatasetOf: zfshold.MountedDataset}

// heldComponent is one line of the command's output.
type heldComponent struct {
	Role    string `json:"role"`
	Dataset string `json:"dataset"`
	Ack     string `json:"ack"`
	Entry   string `json:"entry"`
}

func (v snapshotFlags) hold(ctx context.Context, c Config, output io.Writer) error {
	if c.AllOriginSnapshotHolder == "" {
		return errors.New("snapshot hold needs all_origin_snapshot_holder; it is off by default")
	}
	raw, err := readDocument(v.allowlist)
	if err != nil {
		return err
	}
	allow, err := admin.DecodeSnapshotAllowlist(raw)
	if err != nil {
		return err
	}
	status, err := v.heldStatus(ctx, c)
	if err != nil {
		return err
	}
	out := zfshold.Dir(v.out)
	held, err := holdHost.Hold(ctx, zfshold.Request{Allowlist: allow, Status: status, Set: v.set, Node: c.NodeID, Volume: c.VolumeID, Holder: c.AllOriginSnapshotHolder,
		Dirs: map[string]string{"control": c.ControlDir, "journal": filepath.Join(c.ControlDir, "normal-journal"), "data": c.VolumeDir}}, out)
	if err != nil {
		return err
	}
	for _, h := range held {
		line := heldComponent{Role: h.Role, Dataset: h.Dataset, Ack: out.AckFile(h.Key), Entry: out.EntryFile(h.Key)}
		if err := json.NewEncoder(output).Encode(line); err != nil {
			return err
		}
	}
	return nil
}

// heldStatus is the sequencer's answer about the set: asked at this node's own
// socket, or, on another node, what "snapshot status" printed on the
// sequencer. An old answer does no harm: once the barrier ended, the sequencer
// refuses the acks.
func (v snapshotFlags) heldStatus(ctx context.Context, c Config) (admin.SnapshotBarrierStatus, error) {
	var st admin.SnapshotBarrierStatus
	if v.status == "" {
		reply, err := admin.CallSnapshot(ctx, filepath.Join(c.ControlDir, serveAdminSocket), admin.SnapshotRequest{Operation: admin.OpSnapshotBarrierStatus, Set: v.set})
		if err != nil {
			return st, fmt.Errorf("%w (on a node that is not the sequencer give --status)", err)
		}
		if err := v.check(reply.Status); err != nil {
			return st, err
		}
		return *reply.Status, nil
	}
	raw, err := readDocument(v.status)
	if err != nil {
		return st, err
	}
	return admin.DecodeSnapshotBarrierStatus(raw)
}
