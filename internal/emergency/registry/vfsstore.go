package registry

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"

	em "git.buetow.org/homelabfs/internal/journal/emergency"
	"git.buetow.org/homelabfs/internal/vfs"
)

const objectsDir = "objects"

// VFSStore keeps objects under objects/<kind>-<sha256> and pointers at the
// root of one vfs.FS (the OS or vfs.Simulator).
type VFSStore struct {
	fs vfs.FS
}

// NewVFSStore returns a store over fsys. It writes nothing until the first
// CreateObject or ReplacePointer.
func NewVFSStore(fsys vfs.FS) *VFSStore { return &VFSStore{fs: fsys} }

func objectName(ref em.ObjectRef) string {
	return fmt.Sprintf("%s/%d-%s", objectsDir, ref.Kind, hex.EncodeToString(ref.SHA256[:]))
}

func notFound(err error) error {
	if errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("%w: %v", ErrNotFound, err)
	}
	return err
}

// CreateObject implements Store: exclusive create, write, file sync, close
// and parent sync. An existing name whose bytes were read and differ is the
// residue of an unsynced create (a synced content-addressed object cannot
// differ), so it is unlinked, the parent synced and the create repeated
// once. Any read error is returned unchanged and nothing is unlinked.
func (s *VFSStore) CreateObject(ctx context.Context, ref em.ObjectRef, b []byte) error {
	if !matches(ref, b) {
		return fmt.Errorf("%w: bytes do not match ref", ErrCorrupt)
	}
	if err := s.ensureObjectsDir(ctx); err != nil {
		return err
	}
	name := objectName(ref)
	for attempt := 0; attempt < 2; attempt++ {
		err := s.writeExclusive(ctx, name, b)
		if !errors.Is(err, fs.ErrExist) {
			if err != nil {
				return err
			}
			return s.fs.SyncDir(ctx, objectsDir)
		}
		got, rerr := s.readFile(ctx, name)
		if rerr != nil {
			return rerr // never unlink what could not be read: it may be durable
		}
		if matches(ref, got) {
			// Exclusive creation writes the final name directly. A previous
			// attempt can leave complete bytes after a failed file sync.
			if err := s.syncExisting(ctx, name); err != nil {
				return err
			}
			return s.fs.SyncDir(ctx, objectsDir)
		}
		if err := s.fs.Unlink(ctx, name); err != nil {
			return err
		}
		if err := s.fs.SyncDir(ctx, objectsDir); err != nil {
			return err
		}
	}
	return fmt.Errorf("%w: cannot create %s", ErrCorrupt, name)
}

func (s *VFSStore) syncExisting(ctx context.Context, name string) error {
	f, err := s.fs.Open(ctx, name, os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	return errors.Join(f.Sync(ctx), f.Close())
}

func (s *VFSStore) ensureObjectsDir(ctx context.Context) error {
	err := s.fs.Mkdir(ctx, objectsDir, 0o700)
	if err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}
	// A previous attempt may have made the directory but failed its sync.
	return s.fs.SyncDir(ctx, ".")
}

// writeExclusive creates name exclusively, writes b and syncs the file.
func (s *VFSStore) writeExclusive(ctx context.Context, name string, b []byte) (err error) {
	f, err := s.fs.Open(ctx, name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	defer func() {
		if cerr := f.Close(); err == nil {
			err = cerr
		}
	}()
	if _, err := f.WriteAt(ctx, b, 0); err != nil {
		return err
	}
	return f.Sync(ctx)
}

// readFile reads a whole file of at most the object size bound.
func (s *VFSStore) readFile(ctx context.Context, name string) (out []byte, err error) {
	f, err := s.fs.Open(ctx, name, os.O_RDONLY, 0)
	if err != nil {
		return nil, notFound(err)
	}
	defer func() {
		if cerr := f.Close(); err == nil {
			err = cerr
		}
	}()
	buf := make([]byte, 64<<10)
	for {
		n, rerr := f.ReadAt(ctx, buf, int64(len(out)))
		out = append(out, buf[:n]...)
		if len(out) > em.ObjectMaxLength {
			return nil, fmt.Errorf("%w: %s exceeds the object bound", ErrCorrupt, name)
		}
		if errors.Is(rerr, io.EOF) {
			return out, nil
		}
		if rerr != nil {
			return nil, rerr
		}
	}
}

// ReadObject implements Store and verifies the bytes against ref.
func (s *VFSStore) ReadObject(ctx context.Context, ref em.ObjectRef) ([]byte, error) {
	b, err := s.readFile(ctx, objectName(ref))
	if err != nil {
		return nil, err
	}
	if !matches(ref, b) {
		return nil, fmt.Errorf("%w: %s", ErrCorrupt, objectName(ref))
	}
	return b, nil
}

// ReadPointer implements Store.
func (s *VFSStore) ReadPointer(ctx context.Context, name string) ([]byte, error) {
	return s.readFile(ctx, name)
}

// ReplacePointer implements Store: exclusive temporary file (a stale one
// from a crash is unlinked first), write, file sync, rename over name and
// parent sync.
func (s *VFSStore) ReplacePointer(ctx context.Context, name string, b []byte) error {
	tmp := name + ".tmp"
	err := s.writeExclusive(ctx, tmp, b)
	if errors.Is(err, fs.ErrExist) {
		if err := s.fs.Unlink(ctx, tmp); err != nil {
			return err
		}
		err = s.writeExclusive(ctx, tmp, b)
	}
	if err != nil {
		return err
	}
	if err := s.fs.Rename(ctx, tmp, name); err != nil {
		return err
	}
	return s.fs.SyncDir(ctx, ".")
}
