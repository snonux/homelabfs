//go:build linux || freebsd

package vfs

import (
	"context"
	"fmt"
	"os"
	"runtime"
	"syscall"

	"golang.org/x/sys/unix"
)

type osPlace struct {
	backend *OS
	dir     *os.File
	home    mount // that of the root
}

// Place opens the root. A root that is itself a mount is the home all the same.
func (s *OS) Place(ctx context.Context) (Place, error) {
	s.namespaceMu.Lock()
	defer s.namespaceMu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	dir, err := s.root.Open(".")
	if err != nil {
		return nil, err
	}
	home, err := mountOf(dir)
	if err != nil {
		_ = dir.Close()
		return nil, err
	}
	return &osPlace{s, dir, home}, nil
}

// at runs do with the open directory, once that is on the mount of the root.
func (p *osPlace) at(ctx context.Context, op string, names []string, do func(fd int) error) error {
	for _, name := range names {
		if err := oneName(name); err != nil {
			return err
		}
	}
	p.backend.namespaceMu.Lock()
	defer p.backend.namespaceMu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := p.atHome(p.dir); err != nil {
		return err
	}
	for {
		err := do(int(p.dir.Fd()))
		runtime.KeepAlive(p.dir)
		if err == unix.EINTR {
			continue
		}
		if _, ok := err.(syscall.Errno); ok {
			return pathError(op, p.dir.Name()+"/"+fmt.Sprint(names), err)
		}
		return err
	}
}

func (p *osPlace) atHome(dir *os.File) error {
	now, err := mountOf(dir)
	if err != nil {
		return err
	}
	if now != p.home {
		return pathError("place", dir.Name(), ErrOtherMount)
	}
	return nil
}

func (p *osPlace) open(ctx context.Context, name string, flag int) (f *os.File, err error) {
	names := []string{name}
	if name == "." {
		names = nil
	}
	err = p.at(ctx, "openat", names, func(fd int) error {
		// Without O_NONBLOCK a FIFO would hold the open.
		n, err := unix.Openat(fd, name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC|unix.O_NONBLOCK|flag, 0)
		if err != nil {
			return err
		}
		f = os.NewFile(uintptr(n), p.dir.Name()+"/"+name)
		if err := p.atHome(f); err != nil {
			_ = f.Close()
			return err
		}
		return nil
	})
	return f, err
}

func (p *osPlace) Enter(ctx context.Context, name string) (Place, error) {
	if err := oneName(name); err != nil {
		return nil, err
	}
	f, err := p.open(ctx, name, unix.O_DIRECTORY)
	if err != nil {
		return nil, err
	}
	return &osPlace{p.backend, f, p.home}, nil
}

func (p *osPlace) OpenDir(ctx context.Context) (Dir, error) {
	f, err := p.open(ctx, ".", unix.O_DIRECTORY)
	if err != nil {
		return nil, err
	}
	return &osDir{backend: p.backend, file: f}, nil
}

func (p *osPlace) Open(ctx context.Context, name string) (File, error) {
	if err := oneName(name); err != nil {
		return nil, err
	}
	f, err := p.open(ctx, name, 0)
	if err != nil {
		return nil, err
	}
	if info, err := f.Stat(); err != nil || !info.Mode().IsRegular() {
		_ = f.Close()
		return nil, firstErr(err, pathError("open", name, syscall.EINVAL))
	}
	return &osFile{file: f}, nil
}

func (p *osPlace) Rename(ctx context.Context, from, to string) error {
	return p.at(ctx, "renameat", []string{from, to}, func(fd int) error {
		if err := p.regular(from); err != nil {
			return err
		}
		return unix.Renameat(fd, from, fd, to)
	})
}

func (p *osPlace) Unlink(ctx context.Context, name string) error {
	return p.at(ctx, "unlinkat", []string{name}, func(fd int) error {
		if err := p.regular(name); err != nil {
			return err
		}
		return unix.Unlinkat(fd, name, 0)
	})
}

func (p *osPlace) regular(name string) error {
	info, err := statDirEntry(p.dir, name)
	if err == nil && !info.Mode.IsRegular() {
		err = pathError("regular", name, syscall.EINVAL)
	}
	return err
}

func (p *osPlace) Rmdir(ctx context.Context, name string) error {
	return p.at(ctx, "rmdirat", []string{name}, func(fd int) error {
		return unix.Unlinkat(fd, name, unix.AT_REMOVEDIR)
	})
}

func (p *osPlace) Sync(ctx context.Context) error {
	return p.at(ctx, "syncdir", nil, func(int) error { return p.dir.Sync() })
}

func (p *osPlace) Close() error { return p.dir.Close() }
