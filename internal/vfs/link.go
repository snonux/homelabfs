package vfs

import (
	"context"
	"errors"
	"io/fs"
	"syscall"
)

// Linker is an optional part of a backend: a second name for an existing regular file,
// which no other file may have yet. Both names then report two Links, until one of them is
// removed or replaced. Sync the new name's parent to persist it.
type Linker interface {
	Link(ctx context.Context, oldname, newname string) error
}

var (
	_ Linker = (*OS)(nil)
	_ Linker = (*Simulator)(nil)
)

// Link implements Linker.
func (s *OS) Link(ctx context.Context, oldname, newname string) error {
	s.namespaceMu.Lock()
	defer s.namespaceMu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := s.checkPath(oldname, false); err != nil {
		return err
	}
	if err := s.checkPath(newname, true); err != nil {
		return err
	}
	if err := s.regular(oldname); err != nil {
		return err
	}
	return s.root.Link(oldname, newname)
}

// Link implements Linker.
func (s *Simulator) Link(ctx context.Context, oldname, newname string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	node, err := s.lookup(oldname)
	if err != nil {
		return err
	}
	if node.dir {
		return pathError("link", oldname, syscall.EINVAL)
	}
	parent, base, err := s.parent(newname)
	if err != nil {
		return err
	}
	if _, exists := parent.entries[base]; exists {
		return pathError("link", newname, fs.ErrExist)
	}
	s.linked = true
	s.change([]entryChange{{parent.id, base, node.id}}, []int{parent.id, node.id})
	return nil
}

// links counts the names of a file. Without a Link there is one, also of an open file whose
// name is gone.
func (s *Simulator) links(id int) (n uint64) {
	if !s.linked {
		return 1
	}
	for _, node := range s.nodes {
		if node == nil {
			continue
		}
		for _, entry := range node.entries {
			if entry == id {
				n++
			}
		}
	}
	return n
}

// Unreadable reports whether err of a read says that the disk cannot give the bytes of a
// file, as opposed to a file that is not there or may not be read. That is EIO, and
// errChecksum where the system has one of its own.
//
// ZFS checks each block and hands out no bad one. Its name for that is ECKSUM, which is
// EBADE on Linux and EINTEGRITY on FreeBSD (OpenZFS 2.2.2: include/os/linux/spl/sys/errno.h,
// include/os/freebsd/spl/sys/ccompile.h), but zfs_read gives EIO instead on both
// (module/zfs/zfs_vnops.c, "convert checksum errors into IO errors"). The own ones are taken
// too: they mean nothing else, should a version let one through.
func Unreadable(err error) bool {
	return errors.Is(err, syscall.EIO) || errChecksum != 0 && errors.Is(err, errChecksum)
}
