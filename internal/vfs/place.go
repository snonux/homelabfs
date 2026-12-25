package vfs

import (
	"context"
	"errors"
	"io/fs"
	"path"
	"strings"
	"syscall"
)

// Place is an open directory, for a removal that must not leave its tree (task fl5). Names
// are single names in it, resolved from the open directory and never through a path again, so
// nothing that is renamed, linked or mounted above it leads a later step elsewhere.
//
// A Place knows the mount of the root it was entered from. Each method that enters, reads or
// changes asks for the mount of the open directory first and refuses another one with
// ErrOtherMount: another file system, and also another mount of the same one (a bind mount,
// nullfs). Where the system does not say which mount it is, everything is refused.
type Place interface {
	// Enter opens a directory in it and follows no link.
	Enter(ctx context.Context, name string) (Place, error)
	// OpenDir lists it from the beginning.
	OpenDir(ctx context.Context) (Dir, error)
	// Open opens a regular file for reading.
	Open(ctx context.Context, name string) (File, error)
	// Rename changes the name of a regular file in it.
	Rename(ctx context.Context, from, to string) error
	// Unlink removes the name of a regular file, Rmdir an empty directory.
	Unlink(ctx context.Context, name string) error
	Rmdir(ctx context.Context, name string) error
	// Sync makes the changes of its names durable.
	Sync(ctx context.Context) error
	Close() error
}

// Places is a backend that opens its root as a Place.
type Places interface {
	Place(ctx context.Context) (Place, error)
}

// ErrOtherMount says that a directory is on another mount than the root.
var ErrOtherMount = errors.New("another mount than the root")

var (
	_ Places = (*OS)(nil)
	_ Places = (*Simulator)(nil)
)

// oneName refuses all that is not a single name.
func oneName(name string) error {
	if name == "." || strings.Contains(name, "/") {
		return pathError("place", name, fs.ErrInvalid)
	}
	return validName(name)
}

// simPlace is a Place of the simulator, which has neither links between directories nor
// mounts: there a path is as good as a handle.
type simPlace struct {
	sim *Simulator
	dir string
}

// Place opens the root.
func (s *Simulator) Place(ctx context.Context) (Place, error) {
	return simPlace{s, "."}, ctx.Err()
}

func (p simPlace) Enter(ctx context.Context, name string) (Place, error) {
	if err := oneName(name); err != nil {
		return nil, err
	}
	d, err := p.sim.OpenDir(ctx, path.Join(p.dir, name))
	if err != nil {
		return nil, err
	}
	return simPlace{p.sim, path.Join(p.dir, name)}, d.Close()
}

func (p simPlace) OpenDir(ctx context.Context) (Dir, error) { return p.sim.OpenDir(ctx, p.dir) }

func (p simPlace) Open(ctx context.Context, name string) (File, error) {
	if err := oneName(name); err != nil {
		return nil, err
	}
	return p.sim.Open(ctx, path.Join(p.dir, name), 0, 0)
}

func (p simPlace) Rename(ctx context.Context, from, to string) error {
	if err := firstErr(oneName(from), oneName(to)); err != nil {
		return err
	}
	info, err := p.sim.Stat(ctx, path.Join(p.dir, from))
	if err != nil {
		return err
	}
	if !info.Mode.IsRegular() {
		return pathError("rename", from, syscall.EINVAL)
	}
	return p.sim.Rename(ctx, path.Join(p.dir, from), path.Join(p.dir, to))
}

func (p simPlace) Unlink(ctx context.Context, name string) error {
	if err := oneName(name); err != nil {
		return err
	}
	return p.sim.Unlink(ctx, path.Join(p.dir, name))
}

func (p simPlace) Rmdir(ctx context.Context, name string) error {
	if err := oneName(name); err != nil {
		return err
	}
	return p.sim.Rmdir(ctx, path.Join(p.dir, name))
}

func (p simPlace) Sync(ctx context.Context) error { return p.sim.SyncDir(ctx, p.dir) }
func (p simPlace) Close() error                   { return nil }

func firstErr(errs ...error) error {
	for _, err := range errs {
		if err != nil {
			return err
		}
	}
	return nil
}
