package receiver

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"sort"
	"strings"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Roots of the three receiver trees. They never overlap the origin-v3/ tree in
// which r writes the streams it creates, and no file moves between trees.
const (
	originRoot     = "origin-v3"
	replicaRoot    = "replica-v3"
	quarantineRoot = "replica-quarantine-v3"
	gatedRoot      = "replica-gated-v3"
)

// streamSuffix is the original stream identity path below the tree root.
func streamSuffix(s record.OriginStream) string {
	return strings.TrimPrefix(segment.OriginDirectory(s), originRoot+"/")
}

// replicaDirectory names the byte-exact copy of foreign stream s.
func replicaDirectory(s record.OriginStream) string { return replicaRoot + "/" + streamSuffix(s) }

// volumeDirectory is the copy tree prefix shared by every stream of one
// volume history (cluster, volume, generation, configuration, epoch).
func volumeDirectory(s record.OriginStream) string {
	return fmt.Sprintf("%s/%s/%s/%s/%s/e%020d", replicaRoot, s.Cluster, s.Volume, s.Generation, s.Configuration, s.Epoch)
}

// replicaBackend maps the origin-v3/ paths that segment.OriginSource uses onto
// replica-v3/, so a copy follows every OriginSource file rule (exclusive
// immutable frames, contiguity, creator check, sync before success, sealed
// rollover) while it can never be opened as, or written into, r's own tree.
type replicaBackend struct{ segment.Backend }

func (b replicaBackend) rewrite(name string) string {
	if name == originRoot || strings.HasPrefix(name, originRoot+"/") {
		return replicaRoot + strings.TrimPrefix(name, originRoot)
	}
	return name
}

func (b replicaBackend) Open(ctx context.Context, name string, flag int, perm fs.FileMode) (vfs.File, error) {
	return b.Backend.Open(ctx, b.rewrite(name), flag, perm)
}

func (b replicaBackend) Rename(ctx context.Context, from, to string) error {
	return b.Backend.Rename(ctx, b.rewrite(from), b.rewrite(to))
}

func (b replicaBackend) Unlink(ctx context.Context, name string) error {
	return b.Backend.Unlink(ctx, b.rewrite(name))
}

func (b replicaBackend) Mkdir(ctx context.Context, name string, perm fs.FileMode) error {
	return b.Backend.Mkdir(ctx, b.rewrite(name), perm)
}

func (b replicaBackend) SyncDir(ctx context.Context, name string) error {
	return b.Backend.SyncDir(ctx, b.rewrite(name))
}

func (b replicaBackend) Stat(ctx context.Context, name string) (vfs.Info, error) {
	return b.Backend.Stat(ctx, b.rewrite(name))
}

func (b replicaBackend) OpenDir(ctx context.Context, name string) (vfs.Dir, error) {
	return b.Backend.OpenDir(ctx, b.rewrite(name))
}

// mkdirAll creates every missing private component of dir and syncs each
// parent, so every directory is durable before anything is written in it. The
// parent is synced also when the component exists: a lifetime that was killed
// between Mkdir and SyncDir left a name that a power cut takes away, with all
// that is written below it.
func mkdirAll(ctx context.Context, b segment.Backend, dir string) error {
	cur := "."
	for _, part := range strings.Split(dir, "/") {
		next := path.Join(cur, part)
		if err := b.Mkdir(ctx, next, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
			return err
		}
		if err := b.SyncDir(ctx, cur); err != nil {
			return err
		}
		cur = next
	}
	return nil
}

// listNames returns the sorted entry names of dir; a missing dir is empty.
func listNames(ctx context.Context, b segment.Backend, dir string) (_ []string, retErr error) {
	d, err := b.OpenDir(ctx, dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer func() { retErr = errors.Join(retErr, d.Close()) }()
	var names []string
	for {
		entries, err := d.ReadDir(ctx, 64)
		for _, e := range entries {
			names = append(names, e.Name)
		}
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
	}
	sort.Strings(names)
	return names, nil
}

// readWhole reads one private regular file in full.
func readWhole(ctx context.Context, b segment.Backend, name string) (_ []byte, retErr error) {
	f, err := b.Open(ctx, name, os.O_RDONLY, 0)
	if err != nil {
		return nil, err
	}
	defer func() { retErr = errors.Join(retErr, f.Close()) }()
	st, ok := f.(vfs.Statter)
	if !ok {
		return nil, fmt.Errorf("receiver requires descriptor metadata")
	}
	info, err := st.Stat(ctx)
	if err != nil {
		return nil, err
	}
	if info.Size > record.MaxFrame {
		return nil, fmt.Errorf("receiver preserved file %s too large", name)
	}
	data := make([]byte, int(info.Size))
	if n, err := f.ReadAt(ctx, data, 0); err != nil && (!errors.Is(err, io.EOF) || n != len(data)) {
		return nil, err
	}
	return data, nil
}

// preserve writes data once into dir under a name derived from its SHA-256,
// syncing the file and dir. An identical earlier file is accepted unchanged;
// nothing is ever overwritten.
func preserve(ctx context.Context, b segment.Backend, dir, prefix string, data []byte) (string, error) {
	if err := mkdirAll(ctx, b, dir); err != nil {
		return "", err
	}
	sum := sha256.Sum256(data)
	name := fmt.Sprintf("%s/%s-%x.bin", dir, prefix, sum)
	f, err := b.Open(ctx, name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if errors.Is(err, fs.ErrExist) {
		old, rerr := readWhole(ctx, b, name)
		if rerr != nil || string(old) != string(data) {
			return "", errors.Join(fmt.Errorf("receiver preserved file %s differs", name), rerr)
		}
		return name, nil
	}
	if err != nil {
		return "", err
	}
	if n, err := f.WriteAt(ctx, data, 0); err != nil || n != len(data) {
		return "", errors.Join(io.ErrShortWrite, err, f.Close())
	}
	if err := errors.Join(f.Sync(ctx), f.Close()); err != nil {
		return "", err
	}
	return name, b.SyncDir(ctx, dir)
}
