package cluster

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/vfs"
)

// The versions of cluster.json. Both have the same fields.
const (
	bindingPlain uint64 = 1
	// bindingPhaseSlots: the journals of this directory may hold phase slots of transactions
	// (Lifetime.MarkPhaseSlots). A build from before it takes no version but 1, so it refuses
	// to start here.
	bindingPhaseSlots uint64 = 2
)

const (
	bindingName     = "cluster.json"
	incarnationsDir = "incarnations"
)

// bindCluster makes cluster.json name this cluster and node, durably. The first
// start of a node writes it; no later start changes what it says. Only
// MarkPhaseSlots replaces it, by the next version of the same.
//
// The file is durable before persistLifetime makes the directory incarnations.
// So with that directory a missing or unfinished cluster.json is damage: the
// node ran before, as a member of a cluster that nothing here names any more,
// and binding it to the configured one could change its identity. That start is
// refused.
func bindCluster(ctx context.Context, disk lifetimeDisk, cluster, node fsapi.UUID) error {
	want, err := bindingBytes(bindingPlain, cluster, node)
	if err != nil {
		return err
	}
	raw, err := readManifest(ctx, disk, bindingName)
	if errors.Is(err, fs.ErrNotExist) {
		if _, err := disk.Stat(ctx, incarnationsDir); err == nil {
			return damagedBinding("is missing", incarnationsDir)
		} else if !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return vfs.PublishFile(ctx, disk, bindingName+".tmp", bindingName, want, nil)
	}
	if err != nil {
		return err
	}
	var m clusterManifest
	if err := decodeStrict(raw, &m); err != nil {
		return finishBinding(ctx, disk, raw, want, err)
	}
	if m.FormatVersion != bindingPlain && m.FormatVersion != bindingPhaseSlots {
		return fmt.Errorf("cluster.json has version %d, which this build does not know: a newer build wrote this directory, and only one that knows the version may start on it; change nothing", m.FormatVersion)
	}
	if m.Cluster != cluster.String() || m.Node != node.String() {
		return fmt.Errorf("control directory belongs to another cluster/node")
	}
	// An earlier failed attempt may have left a valid but unsynced binding.
	// Resync its exact bytes and directory before creating another incarnation.
	f, err := disk.Open(ctx, bindingName, os.O_RDONLY, 0)
	if err != nil {
		return err
	}
	if err := errors.Join(f.Sync(ctx), f.Close()); err != nil {
		return err
	}
	return disk.SyncDir(ctx, ".")
}

func bindingBytes(version uint64, cluster, node fsapi.UUID) ([]byte, error) {
	raw, err := json.Marshal(clusterManifest{FormatVersion: version, Cluster: cluster.String(), Node: node.String()})
	return append(raw, '\n'), err
}

// boundVersion returns the version of the binding that bindCluster has accepted.
func boundVersion(ctx context.Context, disk vfs.FS) (uint64, error) {
	raw, err := readManifest(ctx, disk, bindingName)
	if err != nil {
		return 0, err
	}
	var m clusterManifest
	err = decodeStrict(raw, &m)
	return m.FormatVersion, err
}

// PhaseSlots reports whether the journals of this control directory may hold phase slots
// of transactions: a launch with MarkPhaseSlots was here.
func (l *Lifetime) PhaseSlots() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.phaseSlots
}

// MarkPhaseSlots notes durably that the journals of this control directory may hold phase
// slots of transactions from now on. Call it before the first can be written. Nothing takes
// the mark back: from then on a build that does not know phase slots refuses this
// directory, whatever its keys say, and one that does knows that it must look for them.
// A power cut leaves the binding of before or the marked one, each whole.
func (l *Lifetime) MarkPhaseSlots(ctx context.Context) (retErr error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.lock == nil {
		return errors.New("cluster: a closed lifetime marks nothing")
	}
	if l.phaseSlots {
		return nil
	}
	disk, err := vfs.NewOS(ctx, l.dir)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, disk.Close()) }()
	if err := markBinding(ctx, disk, l.identity.Cluster, l.identity.Node); err != nil {
		return fmt.Errorf("note in cluster.json that the journals may hold phase slots: %w", err)
	}
	l.phaseSlots = true
	return nil
}

func markBinding(ctx context.Context, disk vfs.FS, cluster, node fsapi.UUID) error {
	raw, err := bindingBytes(bindingPhaseSlots, cluster, node)
	if err != nil {
		return err
	}
	return vfs.PublishFile(ctx, disk, bindingName+".tmp", bindingName, raw, nil)
}

// readManifest returns the bytes of a private control manifest.
func readManifest(ctx context.Context, disk vfs.FS, name string) (_ []byte, retErr error) {
	f, err := disk.Open(ctx, name, os.O_RDONLY, 0)
	if err != nil {
		return nil, err
	}
	defer func() { retErr = errors.Join(retErr, f.Close()) }()
	statter, ok := f.(vfs.Statter)
	if !ok {
		return nil, fmt.Errorf("cluster manifest requires descriptor metadata")
	}
	st, err := statter.Stat(ctx)
	if err != nil {
		return nil, err
	}
	if st.Mode != 0o600 || st.UID != uint32(os.Geteuid()) || st.Links != 1 || st.Size > 4096 {
		return nil, fmt.Errorf("invalid private cluster manifest")
	}
	var raw [4097]byte
	n, err := f.ReadAt(ctx, raw[:], 0)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	if n > 4096 {
		return nil, fmt.Errorf("oversized cluster manifest")
	}
	return raw[:n], nil
}

// finishBinding replaces a cluster.json that does not decode (cause), if it is
// provably of a first start that never got further. Versions before task 7d5
// wrote it under its own name, so a power cut left it empty or a beginning. The
// proof has two parts: the bytes are a beginning of exactly what this start
// writes, so they name no other cluster or node; and no directory beside it holds
// anything, so no start got past this file and nothing depends on it. Everything
// else is refused and stays as it is.
func finishBinding(ctx context.Context, disk lifetimeDisk, raw, want []byte, cause error) error {
	used, err := usedDirectory(ctx, disk)
	if err != nil {
		return errors.Join(cause, err)
	}
	if used != "" {
		return fmt.Errorf("%w: %w", damagedBinding("is unreadable", used), cause)
	}
	if !bytes.HasPrefix(want, raw) {
		return fmt.Errorf("cluster.json is damaged and not the beginning of what this start would write; it stays as it is: "+
			"restore it from a snapshot, or, if this node never ran, check the configured cluster and node, then move the file away and start again: %w", cause)
	}
	return vfs.PublishFile(ctx, disk, bindingName+".tmp", bindingName, want, nil)
}

func damagedBinding(state, used string) error {
	return fmt.Errorf("cluster.json %s, but %s shows that this node ran before; the start is refused, because it could join another cluster: "+
		"do not delete anything, restore cluster.json from a snapshot of this directory (the files in %s name its cluster)", state, used, incarnationsDir)
}

// usedDirectory names a directory of the control root that shows that a start
// got past the binding: incarnations, even empty, or any other one with an entry.
// The daemon makes an empty normal-journal before it binds the cluster.
func usedDirectory(ctx context.Context, disk lifetimeDisk) (string, error) {
	entries, err := listDir(ctx, disk, ".")
	if err != nil {
		return "", err
	}
	for _, e := range entries {
		if !e.Info.Mode.IsDir() {
			continue
		}
		if e.Name == incarnationsDir {
			return e.Name, nil
		}
		inside, err := listDir(ctx, disk, e.Name)
		if err != nil {
			return "", err
		}
		if len(inside) != 0 {
			return e.Name, nil
		}
	}
	return "", nil
}

func listDir(ctx context.Context, disk vfs.Discovery, name string) ([]vfs.Entry, error) {
	return listBounded(ctx, disk, name, 0)
}

func listBounded(ctx context.Context, disk vfs.Discovery, name string, limit int) (all []vfs.Entry, retErr error) {
	d, err := disk.OpenDir(ctx, name)
	if err != nil {
		return nil, err
	}
	defer func() { retErr = errors.Join(retErr, d.Close()) }()
	for {
		page, err := d.ReadDir(ctx, vfs.MaxReadDir)
		all = append(all, page...)
		if limit > 0 && len(all) > limit {
			return nil, fmt.Errorf("%s exceeds %d entries", name, limit)
		}
		if errors.Is(err, io.EOF) {
			return all, nil
		}
		if err != nil {
			return nil, err
		}
	}
}
