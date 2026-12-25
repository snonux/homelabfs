package vfs

import "golang.org/x/sys/unix"

// blockSize is the unit of the block counts. Bsize is only the size that suits a transfer, and
// can be larger. An unset Frsize is an unknown size.
func blockSize(stat *unix.Statfs_t) uint64 { return uint64(max(stat.Frsize, 0)) }
