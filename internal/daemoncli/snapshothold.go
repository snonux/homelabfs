package daemoncli

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/checkpoint/closurestore"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/origintxn/keepstore"
	"git.buetow.org/homelabfs/internal/snapshot/barrier"
	"git.buetow.org/homelabfs/internal/snapshot/zfshold"
	"git.buetow.org/homelabfs/internal/vfs"
)

// "homelabfs snapshot hold" (task 9b5) is the storage side of a held barrier,
// run once on each storage host. It is the one command that changes datasets:
// it snapshots and holds the allowlisted ones of this node (zfshold) and leaves
// their acks in --out. The sequencer takes them by "snapshot hold-ack". Without
// all_origin_snapshot_holder it does nothing.

// holdHost is this machine's ZFS; tests put a model in its place.
var holdHost = zfshold.Host{ZFS: zfshold.Command, MountOf: zfshold.MountOf}

// heldComponent is one line of the command's output.
type heldComponent struct {
	Role    string `json:"role"`
	Dataset string `json:"dataset"`
	Ack     string `json:"ack"`
	Entry   string `json:"entry"`
}

func (v snapshotFlags) hold(ctx context.Context, c Config, output io.Writer) error {
	one, err := oneHoldTool(v.config)
	if err != nil {
		return err
	}
	defer func() { _ = one.Close() }()
	r, err := v.holdRequest(ctx, c)
	if err != nil {
		return err
	}
	if err := v.checkOut(r); err != nil {
		return err
	}
	out := zfshold.Dir(v.out)
	held, err := holdHost.Hold(ctx, r, out)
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

// oneHoldTool locks the node's configuration file, which nothing else locks,
// for the whole run: a second tool would take this one's look at the journal's
// lock for the daemon's.
func oneHoldTool(config string) (*os.File, error) {
	f, err := os.Open(config)
	if err != nil {
		return nil, err
	}
	if err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		return nil, errors.Join(fmt.Errorf("another snapshot hold runs on this node: %w", err), f.Close())
	}
	return f, nil
}

func (v snapshotFlags) holdRequest(ctx context.Context, c Config) (zfshold.Request, error) {
	var r zfshold.Request
	if c.AllOriginSnapshotHolder == "" {
		return r, errors.New("snapshot hold needs all_origin_snapshot_holder; it is off by default")
	}
	raw, err := readDocument(v.allowlist)
	if err != nil {
		return r, err
	}
	allow, err := admin.DecodeSnapshotAllowlist(raw)
	if err != nil {
		return r, err
	}
	d := &holdDaemon{c: c, set: v.set, allow: allow}
	status, err := v.heldStatus(ctx, d)
	if err != nil {
		return r, err
	}
	digest := sha256.Sum256(raw)
	return zfshold.Request{Allowlist: allow, AllowlistSHA256: hex.EncodeToString(digest[:]), Status: status, Set: v.set, Node: c.NodeID, Volume: c.VolumeID,
		Holder: c.AllOriginSnapshotHolder, Daemon: d,
		Dirs: map[string]string{"control": c.ControlDir, "journal": d.journal(), "data": c.VolumeDir}}, nil
}

// checkOut refuses an --out inside a dataset of the set: its files would come
// between the snapshot and the data, and into a directory of the daemon's.
func (v snapshotFlags) checkOut(r zfshold.Request) error {
	at, err := holdHost.MountOf(v.out)
	if err != nil {
		return err
	}
	for _, e := range r.Allowlist.Entries {
		if e.Node == r.Node && e.Dataset == at.Dataset {
			return fmt.Errorf("--out %s is on %s, which is to be snapshotted", v.out, e.Dataset)
		}
	}
	return nil
}

// heldStatus is the sequencer's answer about the set: this node's own, or, if
// it is not the sequencer, what "snapshot status" printed there. An old answer
// does no harm: once the barrier ended, the sequencer refuses the acks.
func (v snapshotFlags) heldStatus(ctx context.Context, d *holdDaemon) (admin.SnapshotBarrierStatus, error) {
	own, err := d.ask(ctx)
	if err != nil {
		return admin.SnapshotBarrierStatus{}, err
	}
	if own != nil {
		if err := v.check(own); err != nil {
			return *own, err
		}
		d.checkpoint = own.CheckpointSHA256
		return *own, nil
	}
	if v.status == "" {
		return admin.SnapshotBarrierStatus{}, errors.New("this node is not the sequencer: give its status with --status")
	}
	raw, err := readDocument(v.status)
	if err != nil {
		return admin.SnapshotBarrierStatus{}, err
	}
	return admin.DecodeSnapshotBarrierStatus(raw)
}

// holdDaemon is this node's running daemon (zfshold.Daemon).
type holdDaemon struct {
	c          Config
	set        string
	allow      admin.SnapshotAllowlist
	checkpoint *string // of the set, on the sequencer only
}

func (d *holdDaemon) journal() string { return filepath.Join(d.c.ControlDir, "normal-journal") }

// ask asks the daemon about the set. It returns nil if the daemon says that it
// is not the sequencer.
func (d *holdDaemon) ask(ctx context.Context) (*admin.SnapshotBarrierStatus, error) {
	reply, err := admin.CallSnapshot(ctx, filepath.Join(d.c.ControlDir, serveAdminSocket), admin.SnapshotRequest{Operation: admin.OpSnapshotBarrierStatus, Set: d.set})
	switch {
	case reply.Refusal == barrier.RefuseNotSequencer:
		return nil, nil
	case err != nil:
		return nil, fmt.Errorf("this node's daemon: %w", err)
	case reply.Status == nil:
		return nil, errors.New("this node's daemon answered without a status")
	}
	return reply.Status, nil
}

// Uses finds a directory that is no longer the one the daemon opened: a dataset
// that was mounted over it later has neither the daemon's socket nor its lock.
// replication-serve never opens volume_dir, so there is nothing to find there.
func (d *holdDaemon) Uses(ctx context.Context, role string) error {
	switch role {
	case "control":
		_, err := d.ask(ctx)
		return err
	case "journal":
		return d.locksJournal()
	}
	return nil
}

// locksJournal looks for the shared lock that the daemon keeps on its journal
// (openServedJournal). An exclusive one is another program's, a repair for
// example, which gets it only where the daemon is not.
func (d *holdDaemon) locksJournal() error {
	f, err := lockJournalDir(d.journal(), unix.LOCK_SH)
	if err != nil {
		return fmt.Errorf("another program has it locked: %w", err)
	}
	if err := f.Close(); err != nil {
		return err
	}
	f, err = lockJournalDir(d.journal(), unix.LOCK_EX)
	if errors.Is(err, unix.EWOULDBLOCK) {
		return nil
	}
	if err != nil {
		return err
	}
	return errors.Join(errors.New("the running daemon has another directory open: a snapshot would miss its data"), f.Close())
}

// Inside checks that the snapshot of the control directory is this node's, and
// on the sequencer that its journal has the checkpoint of the set. A restore
// starts from that one. With transactions it is a start, in the control directory.
func (d *holdDaemon) Inside(ctx context.Context, role, dir string) error {
	switch {
	case role == "control":
		live, err := os.ReadFile(filepath.Join(d.c.ControlDir, "node.json"))
		if err != nil {
			return err
		}
		held, err := os.ReadFile(filepath.Join(dir, "node.json"))
		if err == nil && !bytes.Equal(live, held) {
			err = errors.New("its node.json is not this node's")
		}
		if err == nil && d.checkpoint != nil && d.c.AllOriginTransactions {
			err = d.hasStart(ctx, dir)
		}
		return err
	case role == "journal" && d.checkpoint != nil && !d.c.AllOriginTransactions:
		return d.hasCheckpoint(ctx, dir)
	}
	_, err := os.ReadDir(dir) // it is there and can be read
	return err
}

func (d *holdDaemon) hasStart(ctx context.Context, dir string) error {
	raw, err := hex.DecodeString(*d.checkpoint)
	if err != nil || len(raw) != len(record.Hash{}) {
		return fmt.Errorf("the checkpoint of the set is no digest: %q", *d.checkpoint)
	}
	disk, err := vfs.NewOS(ctx, dir)
	if err != nil {
		return err
	}
	_, _, ok, err := keepstore.ReadStart(ctx, disk, normalnode.TransactionsDirectory+"/starts", record.Hash(raw), keepstore.StartLimits{Images: serveViewLimits.WithDefaults().Storage})
	if err = errors.Join(err, disk.Close()); err == nil && !ok {
		err = fmt.Errorf("it does not have the start %s of the set", *d.checkpoint)
	}
	return err
}

func (d *holdDaemon) hasCheckpoint(ctx context.Context, dir string) error {
	cluster, err := fsapi.ParseUUID(d.allow.Cluster)
	if err != nil {
		return err
	}
	closure, err := fsapi.ParseUUID(d.allow.Closure)
	if err != nil {
		return err
	}
	disk, err := vfs.NewOS(ctx, dir)
	if err != nil {
		return err
	}
	m, _, err := closurestore.ReadCurrent(ctx, disk, cluster, closure)
	if err = errors.Join(err, disk.Close()); err != nil {
		return err
	}
	digest, err := record.ClosureCheckpointDigest(m)
	if err != nil {
		return fmt.Errorf("it has no checkpoint: %w", err)
	}
	if got := hex.EncodeToString(digest[:]); got != *d.checkpoint {
		return fmt.Errorf("its checkpoint is %s, the set's is %s", got, *d.checkpoint)
	}
	return nil
}
