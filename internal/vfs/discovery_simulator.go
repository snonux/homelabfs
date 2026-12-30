package vfs

import (
	"context"
	"io"
	"io/fs"
	"slices"
	"syscall"
)

type memDir struct {
	sim        *Simulator
	id         int
	generation uint64
	last       string
	closed     bool
}

var (
	_ Discovery = (*Simulator)(nil)
	_ Statter   = (*memFile)(nil)
	_ Dir       = (*memDir)(nil)
)

// Stat reports the simulator's physical identity, type and configured mode.
func (s *Simulator) Stat(ctx context.Context, name string) (Info, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return Info{}, err
	}
	node, err := s.lookup(name)
	if err != nil {
		return Info{}, err
	}
	return s.info(node), nil
}

// OpenDir binds a discovery handle to the directory's local identity.
func (s *Simulator) OpenDir(ctx context.Context, name string) (Dir, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	node, err := s.lookup(name)
	if err != nil {
		return nil, err
	}
	if !node.dir {
		return nil, pathError("opendir", name, syscall.ENOTDIR)
	}
	return &memDir{sim: s, id: node.id, generation: s.generation}, nil
}

// Rmdir removes an empty directory; its parent barrier makes removal durable.
func (s *Simulator) Rmdir(ctx context.Context, name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	parent, base, err := s.parent(name)
	if err != nil {
		return err
	}
	id, exists := parent.entries[base]
	if !exists {
		return pathError("rmdir", name, fs.ErrNotExist)
	}
	node := s.nodes[id]
	if !node.dir {
		return pathError("rmdir", name, syscall.ENOTDIR)
	}
	if len(node.entries) != 0 {
		return pathError("rmdir", name, syscall.ENOTEMPTY)
	}
	s.change([]entryChange{{parent.id, base, -1}}, []int{parent.id, id})
	return nil
}

func (f *memFile) Stat(ctx context.Context) (Info, error) {
	f.sim.mu.Lock()
	defer f.sim.mu.Unlock()
	if err := f.check(ctx); err != nil {
		return Info{}, err
	}
	return f.sim.info(f.sim.nodes[f.id]), nil
}

func (d *memDir) Stat(ctx context.Context) (Info, error) {
	d.sim.mu.Lock()
	defer d.sim.mu.Unlock()
	if err := d.check(ctx); err != nil {
		return Info{}, err
	}
	return d.sim.info(d.sim.nodes[d.id]), nil
}

func (d *memDir) ReadDir(ctx context.Context, n int) ([]Entry, error) {
	d.sim.mu.Lock()
	defer d.sim.mu.Unlock()
	if err := d.check(ctx); err != nil {
		return nil, err
	}
	if n < 1 || n > MaxReadDir {
		return nil, fs.ErrInvalid
	}
	names, err := d.following(ctx, n)
	result := make([]Entry, 0, len(names))
	for _, name := range names {
		result = append(result, Entry{Name: name, Info: d.sim.info(d.sim.nodes[d.sim.nodes[d.id].entries[name]])})
		d.last = name
	}
	if err == nil && len(result) < n {
		err = io.EOF
	}
	return result, err
}

// following is the first n names behind the last one that was read, in order. One pass keeps only the lowest n: O(n) memory
// for a directory of any size, and no pass for each name, which took minutes for a journal of some 10,000 files.
func (d *memDir) following(ctx context.Context, n int) ([]string, error) {
	var names []string
	for name := range d.sim.nodes[d.id].entries {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if name <= d.last || len(names) == n && name > names[n-1] {
			continue
		}
		at, _ := slices.BinarySearch(names, name)
		if len(names) == n {
			names = names[:n-1]
		}
		names = slices.Insert(names, at, name)
	}
	return names, nil
}

func (d *memDir) Close() error {
	d.sim.mu.Lock()
	defer d.sim.mu.Unlock()
	if err := d.check(context.Background()); err != nil {
		return err
	}
	d.closed = true
	return nil
}

func (d *memDir) check(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if d.closed || d.generation != d.sim.generation {
		return fs.ErrClosed
	}
	return nil
}

func (s *Simulator) info(node *memNode) Info {
	size, links := int64(len(node.data)), uint64(1)
	if node.dir {
		size = 0
	} else {
		links = s.links(node.id)
	}
	return Info{Mode: node.mode, Size: size, Links: links, Identity: Identity{Device: s.device, File: uint64(node.id) + 1}}
}
