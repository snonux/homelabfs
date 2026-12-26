package normalnode

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"git.buetow.org/homelabfs/internal/fsapi"
	"golang.org/x/sys/unix"
)

// The formation records (W1) live in the control root:
//
//	formation-v1/<cluster>/prepared.json
//	formation-v1/<cluster>/committed.json            (055: before SERVING)
//	formation-v1/<cluster>.abandoned-<formation>/   (055: FormationAbandon)
//
// Every record carries the scheme formationScheme ("authenticated-v2" since
// 055); prepared.json on its own proves only this member's preparation, the
// peers' come as votes on authenticated sessions. Older schemes prove
// nothing. committed.json is no evidence of formation (zz4 review round 2,
// B1, still holds): it only proves that this member may have served, and
// refuses a recovery. Each record is written once, as a new private file
// linked into place without replacing anything (writePrivateTemp, as
// InstallAuthorityFile does), and never rewritten or removed by the daemon.
// The one move is FormationAbandon's: after abandoned.json is recorded, the
// whole formation directory is renamed aside, intact, to
// <cluster>.abandoned-<formation>, so the records are preserved for
// inspection and the recovery. Nothing creates the directory until
// FormationPrepare, so a node without readiness gating, or one that never
// forms, has no formation state.
const (
	formationRoot = "formation-v1"
	preparedName  = "prepared.json"
	committedName = "committed.json"
	abandonedName = "abandoned.json"
	// abandonedInfix joins the cluster and the formation UUID in the name
	// of an abandoned formation directory.
	abandonedInfix = ".abandoned-"
	// maxFormationBytes bounds a record: 4096 members of 32-byte launches
	// fit with JSON overhead.
	maxFormationBytes = 4 << 20
)

// formationStore is one node's formation records for its cluster.
type formationStore struct {
	control string     // the node's control directory
	cluster fsapi.UUID // the node's cluster
	dir     string     // formation-v1/<cluster> under control
}

func newFormationStore(control string, cluster fsapi.UUID) *formationStore {
	return &formationStore{control: control, cluster: cluster, dir: filepath.Join(control, formationRoot, cluster.String())}
}

// abandonedDir is where FormationAbandon moves formation's directory.
func (f *formationStore) abandonedDir(formation fsapi.UUID) string {
	return filepath.Join(f.control, formationRoot, f.cluster.String()+abandonedInfix+formation.String())
}

// empty proves the node empty: no formation root at all (not merely no
// record: any entry, a leftover temporary file included, refuses) and the
// current incarnation is the only lifetime the control root has recorded
// (cluster.Start's incarnations/<id>.json, one per lifetime, never
// removed). Missing or unreadable evidence refuses; only the positive proof
// admits.
func (f *formationStore) empty(ctx context.Context, incarnation fsapi.UUID) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if _, err := os.Lstat(filepath.Join(f.control, formationRoot)); !errors.Is(err, os.ErrNotExist) {
		if err == nil {
			err = os.ErrExist
		}
		return fmt.Errorf("%w: formation state present: %w", ErrNotFormable, err)
	}
	entries, err := os.ReadDir(filepath.Join(f.control, "incarnations"))
	if err != nil {
		return fmt.Errorf("%w: lifetimes unreadable: %w", ErrNotFormable, err)
	}
	if len(entries) != 1 || entries[0].Name() != incarnation.String()+".json" {
		return fmt.Errorf("%w: %d recorded lifetimes, not this first one", ErrNotFormable, len(entries))
	}
	return nil
}

// write records name once. The directories are created private on first
// use; an existing name is refused and left untouched.
func (f *formationStore) write(ctx context.Context, name string, raw []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(raw) > maxFormationBytes {
		return fmt.Errorf("%w: record of %d bytes", ErrNotFormable, len(raw))
	}
	if err := f.mkdirs(syncDirectory); err != nil {
		return err
	}
	temp, err := writePrivateTemp(f.dir, raw)
	if err != nil {
		return err
	}
	if err := os.Link(temp, filepath.Join(f.dir, name)); err != nil {
		_ = os.Remove(temp)
		return fmt.Errorf("%w: %s: %w", ErrNotFormable, name, err)
	}
	if err := os.Remove(temp); err != nil {
		return fmt.Errorf("formation record: remove %s: %w", temp, err)
	}
	return syncDirectory(f.dir)
}

// mkdirs creates formation-v1 and formation-v1/<cluster> 0700 when absent
// and syncs each parent even if a previous attempt left the directory there
// without making its name durable.
func (f *formationStore) mkdirs(syncParent func(string) error) error {
	for _, dir := range []string{filepath.Dir(f.dir), f.dir} {
		if err := os.Mkdir(dir, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
			return fmt.Errorf("formation record: %w", err)
		}
		if err := syncParent(filepath.Dir(dir)); err != nil {
			return fmt.Errorf("formation record: %w", err)
		}
	}
	return nil
}

// read returns a record of the live formation directory, which must be a
// private regular file.
func (f *formationStore) read(ctx context.Context, name string) ([]byte, error) {
	return f.readIn(ctx, f.dir, name)
}

// names lists dir's entries; dir must be a real directory, not a link.
func (f *formationStore) names(ctx context.Context, dir string) ([]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	st, err := os.Lstat(dir)
	if err == nil && !st.IsDir() {
		err = fmt.Errorf("not a directory")
	}
	var entries []os.DirEntry
	if err == nil {
		entries, err = os.ReadDir(dir)
	}
	if err != nil {
		return nil, fmt.Errorf("%w: %s: %w", ErrNotFormable, dir, err)
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names, nil
}

// abandon moves the live formation directory, which holds abandoned.json,
// aside to abandonedDir(formation) and syncs formation-v1. The target must
// not exist.
func (f *formationStore) abandon(formation fsapi.UUID) error {
	target := f.abandonedDir(formation)
	if _, err := os.Lstat(target); !errors.Is(err, os.ErrNotExist) {
		if err == nil {
			err = os.ErrExist
		}
		return fmt.Errorf("%w: %s: %w", ErrNotFormable, target, err)
	}
	if err := os.Rename(f.dir, target); err != nil {
		return fmt.Errorf("formation record: %w", err)
	}
	return syncDirectory(filepath.Dir(f.dir))
}

// readIn returns a record of dir, which must be a private regular file.
func (f *formationStore) readIn(ctx context.Context, dir, name string) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	path := filepath.Join(dir, name)
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, fmt.Errorf("%w: %s: %w", ErrNotFormable, name, err)
	}
	file := os.NewFile(uintptr(fd), path)
	defer func() { _ = file.Close() }()
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		return nil, err
	}
	if uint32(st.Mode) != unix.S_IFREG|0o600 || st.Uid != uint32(os.Geteuid()) || st.Nlink != 1 || st.Size > maxFormationBytes {
		return nil, fmt.Errorf("%w: %s is not a private, singly linked, bounded regular file", ErrNotFormable, name)
	}
	return io.ReadAll(io.LimitReader(file, maxFormationBytes+1))
}
