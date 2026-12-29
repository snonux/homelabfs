package participant

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strconv"
	"strings"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/vfs"
)

// tree is what the two stores here, that of the answers and that of the asks, do alike with a
// control root: they sync a directory or a file before they trust what it says.
type tree struct{ root Root }

// Damaged is an ErrCorrupt that names what a person looks at: Path is below the control root. In the log of
// the asks exactly that is moved out of the control root and kept, and then the log can be opened again
// (docs/spec/Takeover/18-building-the-controller.md, "9a").
type Damaged struct {
	Path string
	err  error
}

func (e *Damaged) Error() string { return e.Path + ": " + e.err.Error() }
func (e *Damaged) Unwrap() error { return e.err }

// newerElsewhere refuses a control root in which another version has answered
// in a directory of its own: the keys that it answered are not known here.
func (s tree) newerElsewhere(ctx context.Context, stem, own string) error {
	names, err := s.names(ctx)
	if err != nil {
		return err
	}
	for _, name := range names {
		version, ok := strings.CutPrefix(name, stem)
		if _, err := strconv.ParseUint(version, 10, 64); ok && err == nil && name != own {
			return fmt.Errorf("%w: directory %s", ErrNewer, name)
		}
	}
	return nil
}

// namer lists names only. The control root of a daemon that runs has its admin socket in it,
// and a listing with what each name is refuses a socket (vfs.Discovery).
type namer interface {
	Names(ctx context.Context, dir string) ([]string, error)
}

func (s tree) names(ctx context.Context) ([]string, error) {
	if r, ok := s.root.(namer); ok {
		return r.Names(ctx, ".")
	}
	entries, err := s.list(ctx, ".")
	var names []string
	for _, e := range entries {
		names = append(names, e.Name)
	}
	return names, err
}

// dirs lists a level whose every entry must be a directory named by a UUID.
func (s tree) dirs(ctx context.Context, dir string) ([]record.UUID, error) {
	entries, err := s.list(ctx, dir)
	if err != nil {
		return nil, err
	}
	var out []record.UUID
	for _, e := range entries {
		u, err := fsapi.ParseUUID(e.Name)
		if err != nil || !u.Valid() || u.String() != e.Name || !e.Info.Mode.IsDir() {
			return nil, &Damaged{dir + "/" + e.Name, corrupt("unexpected entry " + dir + "/" + e.Name)}
		}
		out = append(out, u)
	}
	return out, nil
}

// list syncs a directory and returns its entries.
func (s tree) list(ctx context.Context, dir string) ([]vfs.Entry, error) {
	d, err := s.root.OpenDir(ctx, dir)
	if err != nil {
		return nil, err
	}
	defer func() { _ = d.Close() }()
	if err := s.root.SyncDir(ctx, dir); err != nil {
		return nil, err
	}
	var out []vfs.Entry
	for {
		page, err := d.ReadDir(ctx, vfs.MaxReadDir)
		out = append(out, page...)
		if errors.Is(err, io.EOF) {
			return out, nil
		}
		if err != nil {
			return nil, err
		}
	}
}

// read syncs a file and returns its bytes. damage says that this file cannot be
// read; err, that nothing can be said about the disk or the caller gave up.
func (s tree) read(ctx context.Context, name string, info vfs.Info, most int64) (b []byte, damage, err error) {
	if !info.Mode.IsRegular() || info.Size <= 0 || info.Size > most {
		return nil, corrupt("type or size"), nil
	}
	f, err := s.root.Open(ctx, name, os.O_RDONLY, 0)
	if err != nil {
		return nil, err, ctx.Err()
	}
	defer func() { _ = f.Close() }()
	if err := f.Sync(ctx); err != nil {
		return nil, nil, fmt.Errorf("sync %s: %w", name, err)
	}
	b = make([]byte, info.Size)
	if n, err := f.ReadAt(ctx, b, 0); n != len(b) {
		return nil, errors.Join(corrupt("short read"), err), ctx.Err()
	}
	return b, nil, nil
}

// ensureDirs creates each level and syncs its parent, also of a level that
// exists: an earlier process may have ended between the two. The first lies in the root.
func (s tree) ensureDirs(ctx context.Context, dirs ...string) error {
	parent := "."
	for _, dir := range dirs {
		if err := s.root.Mkdir(ctx, dir, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
			return err
		}
		if err := s.root.SyncDir(ctx, parent); err != nil {
			return err
		}
		parent = dir
	}
	return nil
}
