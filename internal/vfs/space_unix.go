//go:build linux || freebsd

package vfs

import (
	"os"
	"runtime"

	"golang.org/x/sys/unix"
)

func fileSystemSpace(d *os.File) (Space, error) {
	var stat unix.Statfs_t
	for {
		err := unix.Fstatfs(int(d.Fd()), &stat)
		runtime.KeepAlive(d)
		if err == unix.EINTR {
			continue
		}
		if err != nil {
			return Space{}, pathError("fstatfs", ".", err)
		}
		break
	}
	return spaceIn(&stat)
}

// spaceIn takes Bavail and not Bfree, which counts what only root may use. The types differ
// between the two systems: FreeBSD's Bavail is signed.
func spaceIn(stat *unix.Statfs_t) (Space, error) {
	return spaceOf(blockSize(stat), uint64(stat.Blocks), int64(stat.Bavail))
}
