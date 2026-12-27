// Package zfshold is the hold tool of the snapshot barrier (task 9b5;
// docs/spec/Backup-policy/05-hold-tool.md). While the sequencer holds the barrier (B4), it snapshots each
// allowlisted dataset of one node, places the set's hold, reads both back from
// ZFS and only then forms the hold-ack. The daemon never calls it: an operator
// runs "homelabfs snapshot hold" on each storage host.
//
// The sequencer cannot see ZFS and believes the ack, so everything it cannot
// check is checked here:
//
//   - the snapshot was taken after the cut. It carries the checkpoint digest,
//     which nobody knows before the gate is closed and drained, as a property
//     that ZFS stores in the same transaction as the snapshot. The sequencer
//     takes an ack only while it still holds, so the snapshot lies in between;
//   - the dataset is the approved one (GUID, encryption root), and the node's
//     daemon really writes there: its directory is on that dataset, and the
//     running daemon has that directory open. A dataset that is unmounted, or
//     mounted over the directory after the daemon started, would give a
//     snapshot without the data and with a valid GUID;
//   - the snapshot can be read, and has what the node must have in it;
//   - the snapshot and the hold are in the pool, as ZFS reports them afterwards.
//
// The tool destroys, releases and renames nothing. A snapshot that it did not
// take for this checkpoint is refused and left alone.
package zfshold

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/snapshot"
)

// ZFS runs the zfs program with args and returns what it printed. A result
// other than success is an error.
type ZFS func(ctx context.Context, args ...string) ([]byte, error)

// Mount is the mount that a directory is on.
type Mount struct {
	Dataset string // "" if it is not ZFS
	Root    string // where it is mounted
	// Snapshots is the directory in which ZFS shows the dataset's snapshots.
	Snapshots string
	Below     []string // the mount points below the directory
}

// Host is the storage of one node.
type Host struct {
	ZFS     ZFS
	MountOf func(dir string) (Mount, error)
}

// Daemon is the node's running daemon, as far as the tool must know it.
type Daemon interface {
	// Uses fails unless the running daemon has the role's directory open under
	// its present path. For a role that it never opens there is nothing to
	// find, and the answer is nil.
	Uses(ctx context.Context, role string) error
	// Inside fails unless dir, a snapshot of the role's directory, has what the
	// node's data must have at the cut.
	Inside(ctx context.Context, role, dir string) error
}

// Request is one node's part of a held set.
type Request struct {
	Allowlist admin.SnapshotAllowlist
	// AllowlistSHA256 is the digest of the allowlist's bytes.
	AllowlistSHA256 string
	// Status is the sequencer's answer about the set, asked after it held.
	Status admin.SnapshotBarrierStatus
	Set    string // the set the operator means
	Node   string // this node
	Volume string // the volume this node serves
	Holder string // the hold tool's name (all_origin_snapshot_holder)
	// Dirs are the directories the node's daemon writes, by role.
	Dirs   map[string]string
	Daemon Daemon
}

// Component is one dataset that is held: what the manifest will say about it
// and the ack for the sequencer, canonical bytes both.
type Component struct {
	Key
	Dataset    string
	Entry, Ack []byte
}

// Key names one component of a set. The node is part of it: the acks of all
// hosts end up on the sequencer's.
type Key struct{ Set, Node, Role string }

// Store keeps the entries of a set between runs. An ack is bound to its
// entry's bytes, and a second, different ack ends the barrier; "written" may
// change later when somebody destroys an older snapshot. So the first entry
// that was saved counts for good.
type Store interface {
	// Load returns the entry saved for the component, nil if there is none.
	Load(k Key) ([]byte, error)
	// Save makes the component durable. Until it returns nil no ack may leave.
	Save(c Component) error
}

// Hold holds every allowlisted dataset of the node and returns their acks. It
// checks all of them before it takes the first snapshot. After an error it can
// be called again with the same request: what is there already is verified and
// kept.
func (h Host) Hold(ctx context.Context, r Request, store Store) ([]Component, error) {
	entries, err := r.entries()
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		if _, err := h.checkDataset(ctx, r, e); err != nil {
			return nil, err
		}
	}
	out := make([]Component, 0, len(entries))
	for _, e := range entries {
		c, err := h.component(ctx, r, e, store)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", e.Dataset, err)
		}
		out = append(out, c)
	}
	return out, nil
}

// entries checks the request without looking at the storage and returns the
// node's allowlist entries.
func (r Request) entries() ([]admin.SnapshotAllowlistEntry, error) {
	if err := r.checkHeld(); err != nil {
		return nil, err
	}
	if r.Holder == "" || r.Daemon == nil {
		return nil, errors.New("the hold tool has no name, or no daemon to ask")
	}
	var out []admin.SnapshotAllowlistEntry
	roles := map[string]bool{}
	for _, e := range r.Allowlist.Entries {
		if e.Node != r.Node {
			continue
		}
		switch {
		case e.Role == "volume-parent":
			return nil, fmt.Errorf("%s: a volume-parent is not supported; list its datasets one by one", e.Dataset)
		case e.Volume != nil && *e.Volume != r.Volume:
			return nil, fmt.Errorf("%s belongs to volume %s, this node serves %s", e.Dataset, *e.Volume, r.Volume)
		case roles[e.Role]:
			return nil, fmt.Errorf("the allowlist has two %s datasets for this node", e.Role)
		case r.Dirs[e.Role] == "":
			return nil, fmt.Errorf("%s: this node has no %s directory", e.Dataset, e.Role)
		}
		roles[e.Role] = true
		out = append(out, e)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("the allowlist has no dataset of node %s", r.Node)
	}
	return out, nil
}

// checkHeld refuses unless the sequencer said that it holds this set. Before
// that writes may still be on their way, after that they may be again.
func (r Request) checkHeld() error {
	s := r.Status
	switch {
	case s.Set != r.Set:
		return fmt.Errorf("the status is about set %s, not %s", s.Set, r.Set)
	case s.Phase != "HELD" || s.Outcome != nil:
		return fmt.Errorf("the barrier is %s, not HELD; nothing was snapshotted", s.Phase)
	case r.AllowlistSHA256 == "" || s.AllowlistSHA256 != r.AllowlistSHA256:
		return fmt.Errorf("the barrier was requested with the allowlist %s, this one is %s", s.AllowlistSHA256, r.AllowlistSHA256)
	case s.CheckpointSHA256 == nil || !s.Pinned:
		return errors.New("the status names no pinned checkpoint")
	}
	return nil
}

// component takes, holds and reads back one dataset's snapshot.
func (h Host) component(ctx context.Context, r Request, e admin.SnapshotAllowlistEntry, store Store) (Component, error) {
	tag := r.Allowlist.HoldPrefix + r.Set
	name, marks := e.Dataset+"@"+tag, r.marks()
	if err := h.take(ctx, e.Dataset, name, marks); err != nil {
		return Component{}, err
	}
	if err := h.checkMarks(ctx, name, marks); err != nil {
		return Component{}, err // before the hold: a foreign snapshot gets none
	}
	if err := h.hold(ctx, name, tag); err != nil {
		return Component{}, err
	}
	// Again: until the hold was there, the snapshot could be replaced.
	if err := h.checkMarks(ctx, name, marks); err != nil {
		return Component{}, err
	}
	got, err := h.readBack(ctx, e, name, tag)
	if err != nil {
		return Component{}, err
	}
	// Again: the dataset may have been unmounted or replaced since the first look.
	inside, err := h.checkDataset(ctx, r, e)
	if err != nil {
		return Component{}, err
	}
	if err := h.look(ctx, r, e.Role, name, inside(tag)); err != nil {
		return Component{}, fmt.Errorf("the held snapshot: %w", err)
	}
	if got, err = settled(got, store, Key{r.Set, e.Node, e.Role}); err != nil {
		return Component{}, err
	}
	c, err := r.acknowledge(got)
	if err != nil {
		return Component{}, err
	}
	return c, store.Save(c)
}

// look opens the held snapshot. ZFS mounts it on the first use, so afterwards
// the mount must be that snapshot, not an empty directory in its place.
func (h Host) look(ctx context.Context, r Request, role, name, dir string) error {
	if err := r.Daemon.Inside(ctx, role, dir); err != nil {
		return err
	}
	at, err := h.MountOf(dir)
	if err == nil && at.Dataset != name {
		err = fmt.Errorf("%s shows %q, not %s", dir, at.Dataset, name)
	}
	return err
}

// settled returns the entry of an earlier run if there is one. It must be the
// same snapshot in everything but the bytes written since the one before it.
func settled(got snapshot.StorageEntry, store Store, k Key) (snapshot.StorageEntry, error) {
	raw, err := store.Load(k)
	if err != nil || raw == nil {
		return got, err
	}
	saved, err := snapshot.DecodeStorageEntry(raw)
	if err != nil {
		return got, fmt.Errorf("the saved entry: %w", err)
	}
	got.WrittenBytes = saved.WrittenBytes
	now, err := snapshot.EncodeStorageEntry(got)
	if err != nil {
		return got, err
	}
	if string(now) != string(raw) {
		return got, errors.New("the saved entry is about another snapshot")
	}
	return saved, nil
}

// acknowledge forms the ack of a component that ZFS holds.
func (r Request) acknowledge(e snapshot.StorageEntry) (Component, error) {
	entry, err := snapshot.EncodeStorageEntry(e)
	if err != nil {
		return Component{}, err
	}
	digest, err := snapshot.StorageEntryDigest(e)
	if err != nil {
		return Component{}, err
	}
	ack, err := admin.EncodeSnapshotHoldAck(admin.SnapshotHoldAckDoc{Schema: admin.SnapshotHoldAckSchema, Set: r.Set, Node: e.Node,
		Dataset: e.Dataset, DatasetGUID: e.DatasetGUID, Snapshot: e.Snapshot, SnapshotGUID: e.SnapshotGUID, CreateTXG: e.CreateTXG,
		HoldTag: e.HoldTag, Holder: r.Holder, Children: []admin.SnapshotAckChild{}, EntrySHA256: hex.EncodeToString(digest[:])})
	return Component{Key: Key{r.Set, e.Node, e.Role}, Dataset: e.Dataset, Entry: entry, Ack: ack}, err
}
