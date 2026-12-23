// Package vfstest cuts the power at every step of code that writes through
// vfs.FS. It is for tests only.
package vfstest

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"testing"

	"git.buetow.org/homelabfs/internal/vfs"
)

// ErrCut is what every changing call returns from the cut on.
var ErrCut = errors.New("vfstest: the power is cut")

// Cut is a simulated disk that stops at one changing call: a create, write,
// sync, rename, unlink, mkdir or directory sync. That call does not happen,
// except that a write leaves Part of its bytes. Every later one fails too.
type Cut struct {
	*vfs.Simulator
	// Left is how many changing calls still work; negative means no cut.
	Left int
	// Part is how much of the cut write reaches the file: none (0), a half (1)
	// or everything (2).
	Part int
	// Owner is the user that every file and directory belongs to; the simulator
	// itself has no users.
	Owner uint32
	// Hit is set once the cut came.
	Hit bool
}

// step counts one changing call. first tells the call at the cut itself.
func (c *Cut) step() (first bool, err error) {
	if c.Left < 0 {
		return false, nil
	}
	if c.Left > 0 {
		c.Left--
		return false, nil
	}
	first, c.Hit = !c.Hit, true
	return first, ErrCut
}

func (c *Cut) do(op func() error) error {
	if _, err := c.step(); err != nil {
		return err
	}
	return op()
}

// Open counts only an open that may create.
func (c *Cut) Open(ctx context.Context, name string, flag int, mode fs.FileMode) (vfs.File, error) {
	if flag&os.O_CREATE != 0 {
		if _, err := c.step(); err != nil {
			return nil, err
		}
	}
	f, err := c.Simulator.Open(ctx, name, flag, mode)
	if err != nil {
		return nil, err
	}
	return &file{File: f, cut: c}, nil
}

func (c *Cut) Rename(ctx context.Context, from, to string) error {
	return c.do(func() error { return c.Simulator.Rename(ctx, from, to) })
}

func (c *Cut) Unlink(ctx context.Context, name string) error {
	return c.do(func() error { return c.Simulator.Unlink(ctx, name) })
}

func (c *Cut) Mkdir(ctx context.Context, name string, mode fs.FileMode) error {
	return c.do(func() error { return c.Simulator.Mkdir(ctx, name, mode) })
}

func (c *Cut) SyncDir(ctx context.Context, name string) error {
	return c.do(func() error { return c.Simulator.SyncDir(ctx, name) })
}

// Stat reports Owner as the owner.
func (c *Cut) Stat(ctx context.Context, name string) (vfs.Info, error) {
	info, err := c.Simulator.Stat(ctx, name)
	info.UID = c.Owner
	return info, err
}

// OpenDir reports the same owner as Stat.
func (c *Cut) OpenDir(ctx context.Context, name string) (vfs.Dir, error) {
	d, err := c.Simulator.OpenDir(ctx, name)
	return dir{d, c}, err
}

type dir struct {
	vfs.Dir
	cut *Cut
}

func (d dir) ReadDir(ctx context.Context, n int) ([]vfs.Entry, error) {
	entries, err := d.Dir.ReadDir(ctx, n)
	for i := range entries {
		entries[i].Info.UID = d.cut.Owner
	}
	return entries, err
}

type file struct {
	vfs.File
	cut *Cut
}

func (f *file) WriteAt(ctx context.Context, p []byte, off int64) (int, error) {
	first, err := f.cut.step()
	if err == nil {
		return f.File.WriteAt(ctx, p, off)
	}
	if first {
		_, _ = f.File.WriteAt(ctx, p[:len(p)*f.cut.Part/2], off)
	}
	return 0, err
}

func (f *file) Sync(ctx context.Context) error {
	return f.cut.do(func() error { return f.File.Sync(ctx) })
}

func (f *file) Stat(ctx context.Context) (vfs.Info, error) {
	info, err := f.File.(vfs.Statter).Stat(ctx)
	info.UID = f.cut.Owner
	return info, err
}

// Sweep runs write on a fresh disk with the power cut at its first changing
// call, then at its second, and so on until it gets through, each time with
// every amount of the cut write and every kind of loss: what was not synced is
// gone, only the bytes are gone, or nothing is. prepare fills the disk first,
// without a cut. After each cut check gets the disk as the next start finds it.
func Sweep(t *testing.T, prepare func(*testing.T, *Cut), write func(*testing.T, *Cut) error, check func(*testing.T, *Cut)) {
	t.Helper()
	for _, loss := range []struct {
		name        string
		data, names vfs.LossMode
	}{{"all lost", vfs.Lose, vfs.Lose}, {"bytes lost", vfs.Lose, vfs.Keep}, {"nothing lost", vfs.Keep, vfs.Keep}} {
		for part := range 3 {
			for at := 0; ; at++ {
				through := false
				t.Run(fmt.Sprintf("%s/part %d/step %d", loss.name, part, at), func(t *testing.T) {
					sim, err := vfs.NewSimulator(vfs.Config{DataLoss: loss.data, NamespaceLoss: loss.names})
					if err != nil {
						t.Fatal(err)
					}
					c := &Cut{Simulator: sim, Left: -1}
					prepare(t, c)
					c.Left, c.Part = at, part
					err = write(t, c)
					if through = !c.Hit; through && err != nil {
						t.Fatalf("without a cut: %v", err)
					}
					if !through && err == nil {
						t.Fatal("a write that was cut reported success")
					}
					sim.Crash()
					c.Left = -1
					check(t, c)
				})
				if through || t.Failed() && at > 200 {
					break
				}
			}
		}
	}
}
