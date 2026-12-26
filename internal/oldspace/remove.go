package oldspace

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"syscall"
	"time"

	"git.buetow.org/homelabfs/internal/vfs"
)

// Remove removes the workspace id, in steps with a pause after each. It asks again all that
// List asked but for how id ended, and looks through the whole workspace before the first name
// goes: with anything in it that no start makes, or a mount, all of it stays.
//
// It goes down from one open directory to the next and uses no path, and each directory must be
// on the mount of the directory of workspaces, asked before each single name goes (vfs.Place).
// So a directory that somebody mounts or links in the middle ends the removal, and nothing
// behind it goes.
//
// It begins with one step that is durable before the next name goes (begin), and the marker goes
// last, when all else is durably gone. So after a kill or a power cut the rest still has its marker
// and says that its removal began, and the next removal goes on. A cut after the marker went
// leaves an empty directory, which stays.
func Remove(ctx context.Context, f FS, volume, id string, pause Pause) (gone Gone, err error) {
	last, names, err := look(ctx, f, volume)
	if err != nil {
		return gone, err
	}
	if last.ID == "" || last.ID == id || !slices.Contains(names, id) {
		return gone, fmt.Errorf("%s is not an old workspace", id)
	}
	info, err := f.Stat(ctx, ".")
	if err != nil {
		return gone, err
	}
	if info.Identity.Device == 0 {
		return gone, errors.New("the file system has no identity")
	}
	root, err := f.Place(ctx)
	if err != nil {
		return gone, err
	}
	defer func() { err = errors.Join(err, root.Close()) }()
	r := &removal{pause: pause, device: info.Identity.Device, begin: time.Now()}
	if err := r.workspace(ctx, root, volume, id); err != nil {
		return r.gone, fmt.Errorf("%s: %w", id, err)
	}
	if err := root.Rmdir(ctx, id); err != nil {
		return r.gone, err
	}
	return r.gone, root.Sync(ctx)
}

type removal struct {
	pause  Pause
	device uint64
	gone   Gone
	n      int // names since the last pause
	begin  time.Time
}

// workspace empties id.
func (r *removal) workspace(ctx context.Context, root vfs.Place, volume, id string) (err error) {
	top, err := root.Enter(ctx, id)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, top.Close()) }()
	if _, err := inspectTop(ctx, top, volume, id); err != nil {
		return err
	}
	if err := r.check(ctx, top, 0); err != nil {
		return err
	}
	if r.gone.Begun, err = begin(ctx, top); err != nil {
		return err
	}
	if err := r.tree(ctx, top, sign); err != nil {
		return err
	}
	// The index in data says what the workspace knew last, so it stays longer than the objects.
	if err := r.objects(ctx, top); err != nil {
		return err
	}
	for _, part := range []string{"journal", "data"} {
		if err := r.tree(ctx, top, part); err != nil {
			return err
		}
	}
	return end(ctx, top)
}

// begin says durably that the removal of top begins, in one step: the marker becomes Removing.
// ZFS at its quota refuses a rename and allows what frees, so then the empty directory sign goes
// instead. If something is in it no start made that, and Rmdir refuses. begun is true from that
// step on, also when its sync did not come to its end: top says then that its removal began.
func begin(ctx context.Context, top vfs.Place) (begun bool, err error) {
	page, err := entries(ctx, top)
	if err != nil {
		return false, err
	}
	name, signed := "", false
	for _, e := range page {
		switch {
		case slices.Contains(states, e.Name):
			name = e.Name
		case e.Name == sign:
			signed = true
		}
	}
	if name != Removing {
		err = top.Rename(ctx, name, Removing)
		if err != nil && (errors.Is(err, syscall.EDQUOT) || errors.Is(err, syscall.ENOSPC)) {
			if err = nil; signed {
				err = top.Rmdir(ctx, sign)
			}
		}
	}
	if err != nil {
		return false, err
	}
	return true, top.Sync(ctx)
}

func (r *removal) objects(ctx context.Context, top vfs.Place) error {
	data, err := top.Enter(ctx, "data")
	if missing(err) {
		return nil
	}
	if err != nil {
		return err
	}
	return errors.Join(r.tree(ctx, data, "objects"), data.Close())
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

// check looks through dir and changes nothing. To enter a directory on another mount is an
// error (vfs.Place).
func (r *removal) check(ctx context.Context, dir vfs.Place, depth int) error {
	if depth > maxDepth {
		return errors.New("it is deeper than a workspace")
	}
	d, err := dir.OpenDir(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = d.Close() }()
	for {
		page, readErr := d.ReadDir(ctx, step)
		for _, e := range page {
			switch {
			case e.Info.Mode.IsDir():
				err = r.checkIn(ctx, dir, e.Name, depth+1)
			case !e.Info.Mode.IsRegular():
				err = fmt.Errorf("%s is no file and no directory", e.Name)
			case e.Info.Identity.Device != r.device:
				err = fmt.Errorf("%s is of another file system", e.Name)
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

func (r *removal) checkIn(ctx context.Context, dir vfs.Place, name string, depth int) error {
	in, err := dir.Enter(ctx, name)
	if err != nil {
		return err
	}
	return errors.Join(r.check(ctx, in, depth), in.Close())
}

// tree removes name in dir and all that is in it. A removal that was cut can have left none.
func (r *removal) tree(ctx context.Context, dir vfs.Place, name string) error {
	in, err := dir.Enter(ctx, name)
	if missing(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := errors.Join(r.empty(ctx, in), in.Close()); err != nil {
		return err
	}
	return errors.Join(dir.Rmdir(ctx, name), r.one(ctx))
}

func (r *removal) empty(ctx context.Context, dir vfs.Place) error {
	for {
		page, err := entries(ctx, dir)
		if err != nil || len(page) == 0 {
			return err
		}
		for _, e := range page {
			if err := r.entry(ctx, dir, e); err != nil {
				return err
			}
		}
	}
}

func (r *removal) entry(ctx context.Context, dir vfs.Place, e vfs.Entry) error {
	if e.Info.Mode.IsDir() {
		return r.tree(ctx, dir, e.Name)
	}
	if err := dir.Unlink(ctx, e.Name); err != nil {
		return err
	}
	r.gone.Files++
	r.gone.Bytes += uint64(max(e.Info.Size, 0))
	return r.one(ctx)
}

// end removes the marker once all else is durably gone.
func end(ctx context.Context, top vfs.Place) error {
	if err := top.Sync(ctx); err != nil {
		return err
	}
	for _, name := range append([]string{Starting + ".tmp"}, states...) { // it has one of them
		if err := top.Unlink(ctx, name); err != nil && !missing(err) {
			return err
		}
	}
	return top.Sync(ctx)
}
