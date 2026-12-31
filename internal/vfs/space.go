package vfs

import (
	"context"
	"fmt"
	"io/fs"
	"math"
)

// Space is how much a file system holds, in bytes: all of it, and what this process may
// still write. Two directories with the same Device are of one file system; 0 is not known.
type Space struct{ Total, Free, Device uint64 }

// Space asks the file system that holds the root. Like every call it waits for a disk that
// hangs. It takes no lock, so others do not wait with it.
func (s *OS) Space(ctx context.Context) (Space, error) {
	if err := ctx.Err(); err != nil {
		return Space{}, err
	}
	d, err := s.root.Open(".")
	if err != nil {
		return Space{}, err
	}
	defer func() { _ = d.Close() }()
	return fileSystemSpace(d)
}

// spaceOf is the space of blocks of a size. A file system that states no size is unknown, not
// empty. Free may be below zero where root's reserve is in use: then nothing is free.
func spaceOf(size, total uint64, free int64) (Space, error) {
	if size == 0 || total == 0 {
		return Space{}, fmt.Errorf("the file system states no size: %w", fs.ErrInvalid)
	}
	count := func(blocks uint64) uint64 {
		if blocks > math.MaxUint64/size {
			return math.MaxUint64
		}
		return blocks * size
	}
	return Space{Total: count(total), Free: count(uint64(max(free, 0)))}, nil
}
