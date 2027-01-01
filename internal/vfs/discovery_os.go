package vfs

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"strings"
	"sync"
	"syscall"
)

type osDir struct {
	backend *OS
	file    *os.File
	mu      sync.Mutex
	closed  bool
}

var (
	_ Discovery = (*OS)(nil)
	_ Statter   = (*osFile)(nil)
	_ Dir       = (*osDir)(nil)
)

// Stat returns no-follow physical information for a regular file or directory.
func (s *OS) Stat(ctx context.Context, name string) (out Info, err error) {
	s.namespaceMu.Lock()
	defer s.namespaceMu.Unlock()
	if err := ctx.Err(); err != nil {
		return Info{}, err
	}
	err = s.walk(name, false, func(_ *os.Root, _ string, info fs.FileInfo) (err error) {
		out, err = physicalInfo(info)
		return err
	})
	return out, err
}

// OpenDir opens a directory for bounded discovery without following symlinks.
func (s *OS) OpenDir(ctx context.Context, name string) (Dir, error) {
	s.namespaceMu.Lock()
	defer s.namespaceMu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var file *os.File
	err := s.walk(name, false, func(dir *os.Root, base string, info fs.FileInfo) (err error) {
		if !info.IsDir() {
			return pathError("opendir", name, syscall.ENOTDIR)
		}
		file, err = dir.Open(base)
		return err
	})
	if err != nil {
		return nil, err
	}
	return &osDir{backend: s, file: file}, nil
}

// Names lists a directory by name only. Unlike ReadDir it takes one with special files, such as
// a socket, and says nothing of what a name is.
func (s *OS) Names(ctx context.Context, name string) ([]string, error) {
	dir, err := s.OpenDir(ctx, name)
	if err != nil {
		return nil, err
	}
	defer func() { _ = dir.Close() }()
	var all []string
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		names, err := dir.(*osDir).file.Readdirnames(MaxReadDir)
		all = append(all, names...)
		if errors.Is(err, io.EOF) {
			return all, nil
		}
		if err != nil {
			return nil, err
		}
	}
}

// Rmdir removes one empty directory, never a regular file or the backing root.
func (s *OS) Rmdir(ctx context.Context, name string) error {
	s.namespaceMu.Lock()
	defer s.namespaceMu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := s.checkPath(name, false); err != nil {
		return err
	}
	if name == "." {
		return pathError("rmdir", name, fs.ErrInvalid)
	}
	info, err := s.root.Lstat(name)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return pathError("rmdir", name, syscall.ENOTDIR)
	}
	return s.root.Remove(name)
}

func (f *osFile) Stat(ctx context.Context) (Info, error) {
	if err := ctx.Err(); err != nil {
		return Info{}, err
	}
	info, err := f.file.Stat()
	if err != nil {
		return Info{}, err
	}
	return physicalInfo(info)
}

func (d *osDir) Stat(ctx context.Context) (Info, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return Info{}, err
	}
	if d.closed {
		return Info{}, fs.ErrClosed
	}
	info, err := d.file.Stat()
	if err != nil {
		return Info{}, err
	}
	return physicalInfo(info)
}

func (d *osDir) ReadDir(ctx context.Context, n int) ([]Entry, error) {
	d.backend.namespaceMu.Lock()
	defer d.backend.namespaceMu.Unlock()
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if d.closed {
		return nil, fs.ErrClosed
	}
	if n < 1 || n > MaxReadDir {
		return nil, fs.ErrInvalid
	}
	// Read names without triggering os.DirEntry's eager or pathname-based
	// metadata lookup, whose behavior differs between Go 1.26 patch releases.
	names, readErr := d.file.Readdirnames(n)
	result, err := physicalEntries(ctx, names, func(name string) (Info, error) {
		return statDirEntry(d.file, name)
	})
	if err != nil {
		return result, err
	}
	return result, readErr
}

// physicalEntries checks cancellation before each actual metadata lookup. Its
// small lookup seam also lets tests count native descriptor-relative calls.
func physicalEntries(ctx context.Context, names []string, stat func(string) (Info, error)) ([]Entry, error) {
	result := make([]Entry, 0, len(names))
	for _, name := range names {
		if err := ctx.Err(); err != nil {
			return result, err
		}
		info, err := stat(name)
		if err != nil {
			return result, err
		}
		result = append(result, Entry{Name: name, Info: info})
	}
	return result, nil
}

func (d *osDir) Close() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return fs.ErrClosed
	}
	d.closed = true
	return d.file.Close()
}

// checkPath is walk for a caller that goes on with the whole name.
func (s *OS) checkPath(name string, missingFinal bool) error {
	return s.walk(name, missingFinal, func(*os.Root, string, fs.FileInfo) error { return nil })
}

// walk rejects every symlink component, including links whose targets are
// inside the root, and then calls do with the directory that name is in and with what it is
// there: nil if it is missing and may be. The namespace lock protects the
// check/use sequence only from this backend; admission must establish
// exclusive ownership of the tree.
//
// It goes down once: each component is looked up in its parent, which was
// checked and is open. No directory stays open behind the call, so each call answers from the path as
// it is now (docs/spec/Local-io.md, "Cost of the path walk").
func (s *OS) walk(name string, missingFinal bool, do func(dir *os.Root, base string, info fs.FileInfo) error) error {
	if err := validName(name); err != nil {
		return err
	}
	dir := s.root
	defer func() {
		if dir != s.root {
			_ = dir.Close()
		}
	}()
	components := strings.Split(name, "/")
	for i, base := range components {
		current, last := func() string { return strings.Join(components[:i+1], "/") }, i == len(components)-1
		info, err := dir.Lstat(base)
		switch {
		case err != nil && missingFinal && last && errors.Is(err, fs.ErrNotExist):
			info = nil
		case err != nil:
			return underName(err, current())
		case info.Mode()&fs.ModeSymlink != 0:
			return pathError("nofollow", current(), syscall.ELOOP)
		case !info.IsDir() && (!info.Mode().IsRegular() || !last):
			return pathError("type", current(), syscall.EINVAL)
		}
		if last {
			return underName(do(dir, base, info), name)
		}
		next, err := dir.OpenRoot(base)
		if err != nil {
			return underName(err, current())
		}
		if dir != s.root {
			_ = dir.Close()
		}
		dir = next
	}
	return nil
}

// underName gives an error that names a file in its directory the name below the root.
func underName(err error, name string) error {
	if e, ok := err.(*fs.PathError); ok { //nolint:errorlint // a wrapped one is not of a call in the directory
		return pathError(e.Op, name, e.Err)
	}
	return err
}
