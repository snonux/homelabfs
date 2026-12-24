package vfs

import "golang.org/x/sys/unix"

// blockSize is the unit of the block counts.
func blockSize(stat *unix.Statfs_t) uint64 { return uint64(stat.Bsize) }
