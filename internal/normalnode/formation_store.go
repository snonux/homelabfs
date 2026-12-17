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
//	formation-v1/<cluster>/committed.json
//
// Each is written once, as a new private file linked into place without
// replacing anything (writePrivateTemp, as InstallAuthorityFile does), and
// never rewritten or removed by the daemon. Nothing creates the directory
// until FormationPrepare, so a node without readiness gating, or one that
// never forms, has no formation state.
const (
	formationRoot = "formation-v1"
	preparedName  = "prepared.json"
	committedName = "committed.json"
	// maxFormationBytes bounds a record: 4096 members of 32-byte launches
	// fit with JSON overhead.
	maxFormationBytes = 4 << 20
)

// formationStore is one node's formation records for its cluster.
type formationStore struct {
	control string // the node's control directory
	dir     string // formation-v1/<cluster> under control
}

func newFormationStore(control string, cluster fsapi.UUID) *formationStore {
	return &formationStore{control: control, dir: filepath.Join(control, formationRoot, cluster.String())}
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
	if err := f.mkdirs(); err != nil {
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
// and syncs each parent.
func (f *formationStore) mkdirs() error {
	for _, dir := range []string{filepath.Dir(f.dir), f.dir} {
		err := os.Mkdir(dir, 0o700)
		if errors.Is(err, os.ErrExist) {
			continue
		}
		if err == nil {
			err = syncDirectory(filepath.Dir(dir))
		}
		if err != nil {
			return fmt.Errorf("formation record: %w", err)
		}
	}
	return nil
}

// read returns a record, which must be a private regular file.
func (f *formationStore) read(ctx context.Context, name string) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	path := filepath.Join(f.dir, name)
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

// absent refuses unless name provably does not exist.
func (f *formationStore) absent(name string) error {
	_, err := os.Lstat(filepath.Join(f.dir, name))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err == nil {
		err = os.ErrExist
	}
	return fmt.Errorf("%w: %s: %w", ErrNotFormable, name, err)
}
