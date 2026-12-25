package vfs

import (
	"errors"
	"os"
	"runtime"

	"golang.org/x/sys/unix"
)

// mount tells mounts apart. A bind mount has the device of what it shows, so the device
// alone is not enough.
type mount struct {
	major, minor uint32
	id           uint64
}

func mountOf(dir *os.File) (mount, error) {
	var x unix.Statx_t
	err := unix.Statx(int(dir.Fd()), "", unix.AT_EMPTY_PATH, unix.STATX_MNT_ID, &x)
	runtime.KeepAlive(dir)
	if err != nil {
		return mount{}, pathError("statx", dir.Name(), err)
	}
	if x.Mask&unix.STATX_MNT_ID == 0 { // before Linux 5.8
		return mount{}, pathError("statx", dir.Name(), errors.New("the kernel does not say which mount it is"))
	}
	return mount{x.Dev_major, x.Dev_minor, x.Mnt_id}, nil
}
