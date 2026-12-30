package closurestore

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strings"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/vfs"
)

// publish makes data durable as name, a content-addressed file. An existing
// file must hold exactly data and is never replaced, unless the store heals
// (mend). It is durable: a file
// gets its name only once its bytes are synced, and Open or this lifetime's
// own publication synced the name. Before the rename a failure leaves name
// absent and the store usable. From the rename on the outcome is unknown, and
// the store refuses everything until it is reopened.
func (s *Store) publish(ctx context.Context, name string, data []byte) error {
	target := s.dir + "/" + name
	switch _, err := s.b.Stat(ctx, target); {
	case err == nil:
		if s.heal != nil {
			return s.mend(ctx, name, data)
		}
		return s.confirm(ctx, name, data)
	case !errors.Is(err, fs.ErrNotExist):
		return err
	}
	temp, err := s.spool(ctx, data)
	if err != nil {
		return err
	}
	return s.expose(ctx, temp, target)
}

// confirm verifies that the existing file name holds data.
func (s *Store) confirm(ctx context.Context, name string, data []byte) error {
	got, err := s.read(ctx, name, int64(len(data)), int64(len(data)))
	if err != nil {
		return err
	}
	if !bytes.Equal(got, data) {
		return fmt.Errorf("%w: %s holds other bytes than its name says", ErrCorrupt, name)
	}
	return nil
}

// spool writes data to a fresh private file and syncs it. The file is removed
// again when that fails; one a crash leaves behind is never read.
func (s *Store) spool(ctx context.Context, data []byte) (string, error) {
	return s.spoolFrom(ctx, func(f vfs.File) error { return writeAll(ctx, f, data, 0) })
}

func writeAll(ctx context.Context, f vfs.File, p []byte, at int64) error {
	n, err := f.WriteAt(ctx, p, at)
	if err == nil && n != len(p) {
		return io.ErrShortWrite
	}
	return err
}

// spoolFrom is spool with the bytes that fill writes.
func (s *Store) spoolFrom(ctx context.Context, fill func(vfs.File) error) (_ string, retErr error) {
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		return "", err
	}
	name := s.dir + "/" + tempPrefix + hex.EncodeToString(id[:])
	f, err := s.b.Open(ctx, name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", err
	}
	defer func() {
		if retErr = errors.Join(retErr, f.Close()); retErr != nil {
			_ = s.b.Unlink(context.WithoutCancel(ctx), name)
		}
	}()
	if err := fill(f); err != nil {
		return "", err
	}
	return name, f.Sync(ctx)
}

// expose renames a synced file to target and syncs the directory. The two
// steps are not cut by ctx: canceled between them, a sound store would become
// uncertain. After a failed rename temp is removed: nothing reads it, and a
// producer that tries again every few seconds would fill the disk with them. If
// the rename took effect nevertheless, temp is gone and target stays.
func (s *Store) expose(ctx context.Context, temp, target string) error {
	if err := ctx.Err(); err != nil {
		_ = s.b.Unlink(context.WithoutCancel(ctx), temp)
		return err
	}
	ctx = context.WithoutCancel(ctx)
	err := s.b.Rename(ctx, temp, target)
	if err != nil {
		_ = s.b.Unlink(ctx, temp) // sweep tries again; the caller needs the rename's error
	} else {
		err = s.b.SyncDir(ctx, s.dir)
	}
	if err != nil {
		s.err = fmt.Errorf("%w: %w", ErrUncertain, err)
		return s.err
	}
	return nil
}

// spooled reports whether e is surely a file that spool made: its exact name
// form, a private regular file (Mode holds the kind too).
func spooled(e vfs.Entry) bool {
	digits, ok := strings.CutPrefix(e.Name, tempPrefix)
	id, err := hex.DecodeString(digits)
	return ok && err == nil && len(id) == 16 && hex.EncodeToString(id) == digits && private(e.Info)
}

// sweep removes what earlier lifetimes left of their spools, after a crash or
// a failed removal. The directory's lock is held and this store has written
// nothing yet, so no such file is in use. It is housekeeping only: whatever
// fails here is left for the next Open and does not stop this one.
func (s *Store) sweep(ctx context.Context) {
	d, err := s.b.OpenDir(ctx, s.dir)
	if err != nil {
		return
	}
	var left []string // removed after the listing, which a removal could disturb
	for {
		entries, err := d.ReadDir(ctx, 64)
		for _, e := range entries {
			if spooled(e) {
				left = append(left, s.dir+"/"+e.Name)
			}
		}
		if err != nil || len(entries) == 0 {
			break
		}
	}
	_ = d.Close()
	for _, name := range left {
		_ = s.b.Unlink(ctx, name)
	}
}

// read returns the whole private file name, whose size lies in [lo, hi].
func (s *Store) read(ctx context.Context, name string, lo, hi int64) (_ []byte, retErr error) {
	f, info, err := s.openPrivate(ctx, name)
	if err != nil {
		return nil, err
	}
	defer func() { retErr = errors.Join(retErr, f.Close()) }()
	size := info.Size
	if size < lo || size > hi {
		return nil, fmt.Errorf("%w: %s has a wrong size", ErrCorrupt, name)
	}
	data := make([]byte, size)
	if n, err := f.ReadAt(ctx, data, 0); n != len(data) {
		return nil, s.readFailed(name, err)
	}
	s.wasRead(name)
	return data, nil
}

// openPrivate opens the file name to read and returns what it is. One that is not the
// store's kind of file is refused.
func (s *Store) openPrivate(ctx context.Context, name string) (_ vfs.File, _ vfs.Info, retErr error) {
	f, err := s.b.Open(ctx, s.dir+"/"+name, os.O_RDONLY, 0)
	if err != nil {
		return nil, vfs.Info{}, err
	}
	defer func() {
		if retErr != nil {
			retErr = errors.Join(retErr, f.Close())
		}
	}()
	st, ok := f.(vfs.Statter)
	if !ok {
		return nil, vfs.Info{}, errors.New("closure store: the backend has no descriptor metadata")
	}
	info, err := st.Stat(ctx)
	if err != nil {
		return nil, vfs.Info{}, err
	}
	if info.Links != 1 { // none: another file has the name now; two: linkAside is at work
		return nil, vfs.Info{}, fmt.Errorf("%w: %s has %d names: %w", ErrCorrupt, name, info.Links, errMeanwhile)
	}
	if !private(info) {
		return nil, vfs.Info{}, fmt.Errorf("%w: %s has a wrong mode", ErrCorrupt, name)
	}
	return f, info, nil
}

func private(i vfs.Info) bool { return i.Mode == 0o600 && i.Links == 1 }

// makeDirectory creates dir's components as private directories and makes
// each name durable, also one that an earlier lifetime created. One that group
// or others can write is refused: they could replace any file in it.
func makeDirectory(ctx context.Context, b Backend, components ...string) (string, error) {
	parent := "."
	for _, c := range components {
		dir := c
		if parent != "." {
			dir = parent + "/" + c
		}
		if err := b.Mkdir(ctx, dir, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
			return "", err
		}
		i, err := b.Stat(ctx, dir)
		if err != nil {
			return "", err
		}
		if i.Mode.Perm()&0o022 != 0 {
			return "", fmt.Errorf("%w: directory %s has mode %o", ErrCorrupt, dir, i.Mode.Perm())
		}
		if err := b.SyncDir(ctx, parent); err != nil {
			return "", err
		}
		parent = dir
	}
	return parent, nil
}

// The names of the files whose content they fix (contentNamed).
const (
	artifactPrefix = "artifact-"
	manifestPrefix = "manifest-"
)

func artifactName(sum record.Hash) string { return artifactPrefix + hex.EncodeToString(sum[:]) }
func manifestName(d record.Hash) string   { return manifestPrefix + hex.EncodeToString(d[:]) }
