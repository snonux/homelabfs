// Package oldspacetest ends the changes to a directory of workspaces at any one of them, as a
// kill or a power cut does.
package oldspacetest

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"sync/atomic"

	"git.buetow.org/homelabfs/internal/vfs"
)

var ErrCut = errors.New("the power is gone")

// FS is oldspace.FS, whose tests use this package.
type FS interface {
	vfs.FS
	vfs.Discovery
}

// Cut lets a number of changes through and none after them. Reads go on.
type Cut struct {
	fs   FS
	left atomic.Int64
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
func (c *Cut) Go(f FS) *Cut { return New(f, int(max(c.left.Load(), -1))) }

func (c *Cut) now() bool { return c.left.Add(-1) < 0 }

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
