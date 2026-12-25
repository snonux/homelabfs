// Package oldspacetest ends the changes to a directory of workspaces at any one of them, as a
// kill or a power cut does.
package oldspacetest

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"sync/atomic"
	"syscall"

	"git.buetow.org/homelabfs/internal/vfs"
)

var ErrCut = errors.New("the power is gone")

// FS is oldspace.FS, whose tests use this package.
type FS interface {
	vfs.FS
	vfs.Discovery
	vfs.Places
}

// Cut lets a number of changes through and none after them. Reads go on.
type Cut struct {
	fs   FS
	left atomic.Int64
	// Dead, if set, is called at each change that is refused: with the power the process ends.
	Dead func()
}

// New cuts f after n changes.
func New(f FS, n int) *Cut {
	c := &Cut{fs: f}
	c.left.Store(int64(n))
	return c
}

// Off says that a change was refused.

func (c *Cut) Off() bool { return c.left.Load() < 0 }

// Go on with the same number of changes in another FS.
func (c *Cut) Go(f FS) *Cut {
	next := New(f, int(max(c.left.Load(), -1)))
	next.Dead = c.Dead
	return next
}

func (c *Cut) now() bool {
	off := c.left.Add(-1) < 0
	if off && c.Dead != nil {
		c.Dead()
	}
	return off
}

func (c *Cut) Stat(ctx context.Context, name string) (vfs.Info, error) { return c.fs.Stat(ctx, name) }

func (c *Cut) OpenDir(ctx context.Context, name string) (vfs.Dir, error) {
	return c.fs.OpenDir(ctx, name)
}

func (c *Cut) Open(ctx context.Context, name string, flag int, perm fs.FileMode) (vfs.File, error) {
	if flag&os.O_CREATE != 0 && c.now() {
		return nil, ErrCut
	}
	return c.fs.Open(ctx, name, flag, perm)
}

func (c *Cut) Rename(ctx context.Context, a, b string) error {
	if c.now() {
		return ErrCut
	}
	return c.fs.Rename(ctx, a, b)
}

func (c *Cut) Unlink(ctx context.Context, name string) error {
	if c.now() {
		return ErrCut
	}
	return c.fs.Unlink(ctx, name)
}

func (c *Cut) Mkdir(ctx context.Context, name string, perm fs.FileMode) error {
	if c.now() {
		return ErrCut
	}
	return c.fs.Mkdir(ctx, name, perm)
}

func (c *Cut) SyncDir(ctx context.Context, name string) error {
	if c.now() {
		return ErrCut
	}
	return c.fs.SyncDir(ctx, name)
}

func (c *Cut) Rmdir(ctx context.Context, name string) error {
	if c.now() {
		return ErrCut
	}
	return c.fs.Rmdir(ctx, name)
}

// Place counts the changes through open directories too.
func (c *Cut) Place(ctx context.Context) (vfs.Place, error) {
	return Before(ctx, c.fs, func() error {
		if c.now() {
			return ErrCut
		}
		return nil
	})
}

// Before opens the root of f and calls do before each change through it or a directory below.
// An error of do is the answer, and the change is not made.
func Before(ctx context.Context, f vfs.Places, do func() error) (vfs.Place, error) {
	p, err := f.Place(ctx)
	if err != nil {
		return nil, err
	}
	return place{p, do}, nil
}

type place struct {
	vfs.Place
	do func() error
}

func (p place) Enter(ctx context.Context, name string) (vfs.Place, error) {
	in, err := p.Place.Enter(ctx, name)
	if err != nil {
		return nil, err
	}
	return place{in, p.do}, nil
}

func (p place) Rename(ctx context.Context, from, to string) error {
	if err := p.do(); err != nil {
		return err
	}
	return p.Place.Rename(ctx, from, to)
}

func (p place) Unlink(ctx context.Context, name string) error {
	if err := p.do(); err != nil {
		return err
	}
	return p.Place.Unlink(ctx, name)
}

func (p place) Rmdir(ctx context.Context, name string) error {
	if err := p.do(); err != nil {
		return err
	}
	return p.Place.Rmdir(ctx, name)
}

func (p place) Sync(ctx context.Context) error {
	if err := p.do(); err != nil {
		return err
	}
	return p.Place.Sync(ctx)
}

// Full is a directory of workspaces on a ZFS dataset at its quota, as a removal meets it: it
// refuses each rename through an open directory, and allows each unlink and rmdir.
type Full struct{ FS }

func (f Full) Place(ctx context.Context) (vfs.Place, error) {
	p, err := f.FS.Place(ctx)
	if err != nil {
		return nil, err
	}
	return fullPlace{p}, nil
}

type fullPlace struct{ vfs.Place }

func (p fullPlace) Enter(ctx context.Context, name string) (vfs.Place, error) {
	in, err := p.Place.Enter(ctx, name)
	if err != nil {
		return nil, err
	}
	return fullPlace{in}, nil
}

func (p fullPlace) Rename(_ context.Context, from, _ string) error {
	return &fs.PathError{Op: "renameat", Path: from, Err: syscall.EDQUOT}
}
