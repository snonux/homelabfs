package rollback

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"git.buetow.org/homelabfs/internal/vfs"
	"golang.org/x/sys/unix"
)

// maxPaper bounds each file that the commands exchange. The largest is an order with the authorities that end, each with all its fences.
// A node takes as much of the same record (normalnode.maxStartBytes).
const maxPaper = 256 << 20

// ErrOther: a file is there already, with other bytes than the ones that would be written now. Nothing of a rollback is ever written over.
var ErrOther = errors.New("rollback: this file is there with other bytes")

// folder is a private directory of a command, of one user at a time. Each file in it is written whole or not at all, and never changed.
type folder struct {
	path string
	disk *vfs.OS
	lock io.Closer
	at   func(point string) error // of a test: it dies there
}

// openFolder locks dir. create makes it, if it is not there.
func openFolder(ctx context.Context, dir string, create bool) (*folder, error) {
	if !filepath.IsAbs(dir) || filepath.Clean(dir) != dir {
		return nil, fmt.Errorf("rollback: %q is no clean absolute path", dir)
	}
	if create {
		if err := os.Mkdir(dir, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
			return nil, err
		}
	}
	var st unix.Stat_t
	if err := unix.Lstat(dir, &st); err != nil {
		return nil, &fs.PathError{Op: "lstat", Path: dir, Err: err}
	}
	if uint32(st.Mode) != unix.S_IFDIR|0o700 || st.Uid != uint32(os.Geteuid()) { //nolint:unconvert,gosec // as at the authority file
		return nil, fmt.Errorf("rollback: %s has to be a directory with mode 0700 of this user", dir)
	}
	disk, err := vfs.NewOS(ctx, dir)
	if err != nil {
		return nil, err
	}
	lock, err := disk.LockDir(ctx, ".")
	if err != nil {
		return nil, errors.Join(err, disk.Close())
	}
	f := &folder{path: dir, disk: disk, lock: lock, at: func(string) error { return nil }}
	if create {
		if err := syncNames(filepath.Dir(dir)); err != nil {
			return nil, errors.Join(err, f.close())
		}
	}
	return f, nil
}

func (f *folder) close() error { return errors.Join(f.lock.Close(), f.disk.Close()) }

// put makes raw durable as name. The same bytes again are synced again, as the process that wrote them may have ended before its own sync.
func (f *folder) put(ctx context.Context, name string, raw []byte) error {
	have, ok, err := f.get(name)
	if err != nil {
		return err
	}
	if ok {
		if !bytes.Equal(have, raw) {
			return fmt.Errorf("%w: %s", ErrOther, filepath.Join(f.path, name))
		}
		return f.synced(name)
	}
	if err := f.at(name + " before"); err != nil {
		return err
	}
	return vfs.PublishFile(ctx, f.disk, "new.tmp", name, raw, func(step string) error { return f.at(name + " " + step) })
}

// get reads a file of this folder. False means that there is none.
func (f *folder) get(name string) ([]byte, bool, error) {
	raw, err := ReadFile(filepath.Join(f.path, name), maxPaper)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, false, nil
	}
	return raw, err == nil, err
}

func (f *folder) synced(name string) error {
	file, err := os.Open(filepath.Join(f.path, name))
	if err != nil {
		return err
	}
	return errors.Join(file.Sync(), file.Close(), syncNames(f.path))
}

func syncNames(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	return errors.Join(d.Sync(), d.Close())
}

// ReadFile reads a regular file of at most most bytes and follows no link. Whoever can write it decides nothing: each paper has its own sum, and
// the approval binds them all.
func ReadFile(name string, most int64) ([]byte, error) {
	fd, err := unix.Open(name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, &fs.PathError{Op: "open", Path: name, Err: err}
	}
	file := os.NewFile(uintptr(fd), name)
	defer func() { _ = file.Close() }()
	st, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() || st.Size() > most {
		return nil, fmt.Errorf("rollback: %s is no regular file of at most %d bytes", name, most)
	}
	raw, err := io.ReadAll(io.LimitReader(file, most+1))
	if err == nil && int64(len(raw)) > most {
		err = fmt.Errorf("rollback: %s grew over %d bytes", name, most)
	}
	return raw, err
}

// WriteNew makes raw durable as a new private file, and refuses a name that is there. Its directory has to be there.
func WriteNew(ctx context.Context, name string, raw []byte) error {
	if !filepath.IsAbs(name) || filepath.Clean(name) != name {
		return fmt.Errorf("rollback: %q is no clean absolute path", name)
	}
	if _, err := os.Lstat(name); !errors.Is(err, fs.ErrNotExist) {
		if err == nil {
			err = fs.ErrExist
		}
		return &fs.PathError{Op: "write a new file", Path: name, Err: err}
	}
	disk, err := vfs.NewOS(ctx, filepath.Dir(name))
	if err != nil {
		return err
	}
	base := filepath.Base(name)
	return errors.Join(vfs.PublishFile(ctx, disk, base+".tmp", base, raw, nil), disk.Close())
}
