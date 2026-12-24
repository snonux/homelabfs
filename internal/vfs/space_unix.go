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
	// The types differ between the two systems: FreeBSD's Bavail is signed.
	return spaceOf(uint64(stat.Bsize), uint64(stat.Blocks), int64(stat.Bavail))
}
