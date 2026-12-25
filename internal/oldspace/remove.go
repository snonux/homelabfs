package oldspace

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"slices"
	"time"

	"git.buetow.org/homelabfs/internal/vfs"
)

// Remove removes the workspace id, in steps with a pause after each. It asks again all that
// List asked, and looks through the whole workspace before the first name goes: with anything
// in it that no start makes, all of it stays.
//
// The marker goes last, and only when it is durable that all else is gone. So after a kill or
// a power cut the rest still has its marker, and the next removal goes on. A cut after the
// marker went leaves an empty directory, which stays.
func Remove(ctx context.Context, f FS, volume, id string, pause Pause) (gone Gone, err error) {
	last, names, err := look(ctx, f, volume)
	if err != nil {
		return gone, err
	}
	if last == "" || last == id || !slices.Contains(names, id) {
		return gone, fmt.Errorf("%s is not an old workspace", id)
	}
	if err := marked(ctx, f, volume, id); err != nil {
		return gone, fmt.Errorf("%s: %w", id, err)
	}
	r := &removal{fs: f, pause: pause, begin: time.Now()}
	top, err := f.Stat(ctx, ".")
	if err != nil {
		return gone, err
	}
	if r.device = top.Identity.Device; r.device == 0 {
		return gone, errors.New("the file system has no identity")
	}
	if err := r.check(ctx, id, 0); err != nil {
		return gone, err
	}
	for _, part := range parts {
		if err := r.tree(ctx, path.Join(id, part)); err != nil {
			return r.gone, err
		}
	}
	return r.gone, r.end(ctx, id)
}

type removal struct {
	fs     FS
	pause  Pause
	device uint64
	gone   Gone
	n      int // names since the last pause
	begin  time.Time
}

// one counts a name and pauses after each step.
func (r *removal) one(ctx context.Context) error {
	if r.n++; r.n < step {
		return ctx.Err()
	}
	took := time.Since(r.begin)
	err := r.pause(ctx, took)
	r.n, r.begin = 0, time.Now()
	return errors.Join(err, ctx.Err())
}

// check looks through dir and changes nothing.
func (r *removal) check(ctx context.Context, dir string, depth int) error {
	if depth > maxDepth {
		return fmt.Errorf("%s is deeper than a workspace", dir)
	}
	info, err := r.fs.Stat(ctx, dir)
	if err != nil {
		return err
	}
	if info.Identity.Device != r.device {
		return fmt.Errorf("%s is another file system", dir)
	}
	d, err := r.fs.OpenDir(ctx, dir)
	if err != nil {
		return err
	}
	defer func() { _ = d.Close() }()
	for {
		page, readErr := d.ReadDir(ctx, step)
		for _, e := range page {
			name := path.Join(dir, e.Name)
			switch {
			case e.Info.Mode.IsDir():
				err = r.check(ctx, name, depth+1)
			case !e.Info.Mode.IsRegular():
				err = fmt.Errorf("%s is no file and no directory", name)
			case e.Info.Identity.Device != r.device:
				err = fmt.Errorf("%s is of another file system", name)
			}
			if err = errors.Join(err, r.one(ctx)); err != nil {
				return err
			}
		}
		if errors.Is(readErr, io.EOF) {
			return nil
		}
		if readErr != nil {
			return readErr
		}
	}
}

// tree removes dir and all that is in it. A removal that was cut can have left no dir.
func (r *removal) tree(ctx context.Context, dir string) error {
	for {
		page, err := entries(ctx, r.fs, dir)
		if missing(err) {
			return nil
		}
		if err != nil {
			return err
		}
		if len(page) == 0 {
			return errors.Join(r.fs.Rmdir(ctx, dir), r.one(ctx))
		}
		for _, e := range page {
			if err := r.entry(ctx, path.Join(dir, e.Name), e); err != nil {
				return err
			}
		}
	}
}

func (r *removal) entry(ctx context.Context, name string, e vfs.Entry) error {
	if e.Info.Mode.IsDir() {
		return r.tree(ctx, name)
	}
	if err := r.fs.Unlink(ctx, name); err != nil {
		return err
	}
	r.gone.Files++
	r.gone.Bytes += uint64(max(e.Info.Size, 0))
	return r.one(ctx)
}

// end removes the marker and the empty workspace.
func (r *removal) end(ctx context.Context, id string) error {
	if err := r.fs.SyncDir(ctx, id); err != nil {
		return err
	}
	for _, name := range []string{Marker + ".tmp", Marker} {
		if err := r.fs.Unlink(ctx, path.Join(id, name)); err != nil && !missing(err) {
			return err
		}
	}
	if err := r.fs.SyncDir(ctx, id); err != nil {
		return err
	}
	if err := r.fs.Rmdir(ctx, id); err != nil {
		return err
	}
	return r.fs.SyncDir(ctx, ".")
}

func missing(err error) bool { return errors.Is(err, fs.ErrNotExist) }
