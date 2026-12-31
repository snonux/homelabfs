package zfshold

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/snapshot"
)

// Command runs the system's zfs program without a shell and without the
// caller's environment. It has no time limit of its own: the sequencer ends the
// barrier at hold_ms, and an ack that comes later is refused there.
func Command(ctx context.Context, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "/sbin/zfs", args...)
	cmd.Env = []string{"LC_ALL=C"}
	out, err := cmd.Output()
	if failed := (*exec.ExitError)(nil); errors.As(err, &failed) {
		return nil, fmt.Errorf("zfs %s: %w: %s", args[0], err, strings.TrimSpace(string(failed.Stderr)))
	}
	return out, err
}

// property is one line of "zfs get".
type property struct{ value, source string }

// The properties that a snapshot of this tool carries. ZFS stores them in the
// transaction that makes the snapshot.
const (
	markRun        = "homelabfs:run"
	markPlan       = "homelabfs:plan"
	markSet        = "homelabfs:set"
	markCheckpoint = "homelabfs:checkpoint"
)

func (r Request) marks() map[string]string {
	return map[string]string{markRun: r.Allowlist.Run, markPlan: r.Allowlist.PlanSHA256, markSet: r.Set, markCheckpoint: *r.Status.CheckpointSHA256}
}

func markNames(marks map[string]string) []string {
	names := make([]string, 0, len(marks))
	for name := range marks {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

// get reads exactly the named properties of a dataset or snapshot.
func (h Host) get(ctx context.Context, name string, properties ...string) (map[string]property, error) {
	out, err := h.ZFS(ctx, "get", "-Hp", "-o", "property,value,source", strings.Join(properties, ","), name)
	if err != nil {
		return nil, err
	}
	got := map[string]property{}
	for _, line := range lines(out) {
		f := strings.Split(line, "\t")
		if len(f) != 3 || !slices.Contains(properties, f[0]) {
			return nil, fmt.Errorf("zfs get %s: unexpected line %q", name, line)
		}
		got[f[0]] = property{f[1], f[2]}
	}
	if len(got) != len(properties) {
		return nil, fmt.Errorf("zfs get %s: %d of %d properties", name, len(got), len(properties))
	}
	return got, nil
}

func lines(out []byte) []string {
	return slices.DeleteFunc(strings.Split(string(out), "\n"), func(s string) bool { return s == "" })
}

// checkDataset checks that the entry's dataset is the approved one and that the
// daemon's data is on it and on nothing else. It returns where a snapshot of the
// dataset shows the role's directory.
func (h Host) checkDataset(ctx context.Context, r Request, e admin.SnapshotAllowlistEntry) (func(tag string) string, error) {
	p, err := h.get(ctx, e.Dataset, "type", "guid", "encryptionroot")
	if err != nil {
		return nil, err
	}
	switch {
	case p["type"].value != "filesystem":
		return nil, fmt.Errorf("%s is a %s", e.Dataset, p["type"].value)
	case p["guid"].value != e.DatasetGUID:
		return nil, fmt.Errorf("%s has guid %s, the plan names %s: it is another dataset", e.Dataset, p["guid"].value, e.DatasetGUID)
	case p["encryptionroot"].value != e.EncryptionRoot:
		return nil, fmt.Errorf("%s has the encryption root %q, the plan names %q", e.Dataset, p["encryptionroot"].value, e.EncryptionRoot)
	}
	below, err := h.ZFS(ctx, "list", "-H", "-o", "name", "-t", "filesystem,volume", "-r", e.Dataset)
	if err != nil {
		return nil, err
	}
	if names := lines(below); len(names) != 1 || names[0] != e.Dataset {
		return nil, fmt.Errorf("%s has datasets below it that its snapshot would not hold: %q", e.Dataset, names)
	}
	return h.checkMount(ctx, r, e)
}

// checkMount checks that the running daemon's directory is on the dataset, and
// that no other mount below it holds a part of the data. Only the journal, a
// component of its own, lies in the control directory.
func (h Host) checkMount(ctx context.Context, r Request, e admin.SnapshotAllowlistEntry) (func(tag string) string, error) {
	dir := r.Dirs[e.Role]
	at, err := h.MountOf(dir)
	if err != nil {
		return nil, err
	}
	if at.Dataset != e.Dataset {
		return nil, fmt.Errorf("the daemon's %s directory %s is on %q, not on %s: a snapshot would miss its data", e.Role, dir, at.Dataset, e.Dataset)
	}
	journal, err := h.MountOf(r.Dirs["journal"])
	if err != nil {
		return nil, err
	}
	for _, m := range at.Below {
		if e.Role != "control" || m != journal.Root {
			return nil, fmt.Errorf("%s is mounted below %s: a snapshot would not hold what is there", m, dir)
		}
	}
	if err := r.Daemon.Uses(ctx, e.Role); err != nil {
		return nil, fmt.Errorf("the daemon's %s directory %s: %w", e.Role, dir, err)
	}
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return nil, err
	}
	rel, err := filepath.Rel(at.Root, real)
	if err != nil || !filepath.IsLocal(rel) {
		return nil, fmt.Errorf("%s is not below its mount %s", dir, at.Root)
	}
	return func(tag string) string { return filepath.Join(at.Snapshots, tag, rel) }, nil
}

// take creates the snapshot unless it is there.
func (h Host) take(ctx context.Context, dataset, name string, marks map[string]string) error {
	out, err := h.ZFS(ctx, "list", "-H", "-o", "name", "-t", "snapshot", "-d", "1", dataset)
	if err != nil {
		return err
	}
	if slices.Contains(lines(out), name) {
		return nil
	}
	args := []string{"snapshot"}
	for _, m := range markNames(marks) {
		args = append(args, "-o", m+"="+marks[m])
	}
	_, err = h.ZFS(ctx, append(args, name)...)
	return err
}

// checkMarks refuses a snapshot that was not taken for this checkpoint. The
// source must be local: a snapshot inherits the properties of its dataset.
func (h Host) checkMarks(ctx context.Context, name string, marks map[string]string) error {
	got, err := h.get(ctx, name, markNames(marks)...)
	if err != nil {
		return err
	}
	for _, m := range markNames(marks) {
		if p := got[m]; p.value != marks[m] || p.source != "local" {
			return fmt.Errorf("the snapshot %s was not taken by this tool for this checkpoint (%s is %q, %s); it is left alone", name, m, p.value, p.source)
		}
	}
	return nil
}

func (h Host) held(ctx context.Context, name, tag string) (bool, error) {
	out, err := h.ZFS(ctx, "holds", "-H", name)
	if err != nil {
		return false, err
	}
	for _, line := range lines(out) {
		if f := strings.Split(line, "\t"); len(f) >= 2 && f[0] == name && f[1] == tag {
			return true, nil
		}
	}
	return false, nil
}

// hold places the set's hold unless it is there: ZFS refuses a second one with
// the same tag.
func (h Host) hold(ctx context.Context, name, tag string) error {
	if ok, err := h.held(ctx, name, tag); ok || err != nil {
		return err
	}
	_, err := h.ZFS(ctx, "hold", tag, name)
	return err
}

// readBack describes the held snapshot by what ZFS reports.
func (h Host) readBack(ctx context.Context, e admin.SnapshotAllowlistEntry, name, tag string) (snapshot.StorageEntry, error) {
	ok, err := h.held(ctx, name, tag)
	if err != nil {
		return snapshot.StorageEntry{}, err
	}
	if !ok {
		return snapshot.StorageEntry{}, fmt.Errorf("zfs does not report the hold %s", tag)
	}
	p, err := h.get(ctx, name, "type", "guid", "createtxg", "referenced", "written")
	if err != nil {
		return snapshot.StorageEntry{}, err
	}
	if p["type"].value != "snapshot" {
		return snapshot.StorageEntry{}, fmt.Errorf("%s is a %s", name, p["type"].value)
	}
	return snapshot.StorageEntry{Node: e.Node, Host: e.Host, Role: e.Role, Volume: e.Volume, Dataset: e.Dataset, DatasetGUID: e.DatasetGUID,
		Snapshot: name, SnapshotGUID: p["guid"].value, CreateTXG: p["createtxg"].value, HoldTag: tag, Children: []snapshot.StorageChild{},
		EncryptionRoot: e.EncryptionRoot, KeyID: e.KeyID, ReferencedBytes: p["referenced"].value, WrittenBytes: p["written"].value}, nil
}

// Kept gives the place of dir in the held snapshot that e describes, for a reader. dir is where the daemon keeps that role; its dataset is mounted. It
// changes nothing. ZFS mounts a snapshot on the first look, and may let go of it again, so a reader asks once more when it is done.
func (h Host) Kept(ctx context.Context, e snapshot.StorageEntry, dir string) (string, error) {
	if e.Snapshot != e.Dataset+"@"+e.HoldTag || len(e.Children) != 0 {
		return "", fmt.Errorf("the entry of %s is none of the hold tool", e.Dataset)
	}
	ok, err := h.held(ctx, e.Snapshot, e.HoldTag)
	if err != nil {
		return "", err
	}
	if !ok {
		return "", fmt.Errorf("%s has no hold %s any more", e.Snapshot, e.HoldTag)
	}
	p, err := h.get(ctx, e.Snapshot, "guid", "createtxg")
	if err != nil {
		return "", err
	}
	if p["guid"].value != e.SnapshotGUID || p["createtxg"].value != e.CreateTXG {
		return "", fmt.Errorf("%s has guid %s, the entry names %s: it is another snapshot", e.Snapshot, p["guid"].value, e.SnapshotGUID)
	}
	at, err := h.MountOf(dir)
	if err != nil {
		return "", err
	}
	if at.Dataset != e.Dataset {
		return "", fmt.Errorf("%s is on %q, not on %s", dir, at.Dataset, e.Dataset)
	}
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return "", err
	}
	rel, err := filepath.Rel(at.Root, real)
	if err != nil || !filepath.IsLocal(rel) {
		return "", fmt.Errorf("%s is not below its mount %s", dir, at.Root)
	}
	kept := filepath.Join(at.Snapshots, e.HoldTag, rel)
	if _, err := os.ReadDir(kept); err != nil {
		return "", err
	}
	if at, err = h.MountOf(kept); err == nil && at.Dataset != e.Snapshot {
		err = fmt.Errorf("%s shows %q, not %s", kept, at.Dataset, e.Snapshot)
	}
	return kept, err
}
