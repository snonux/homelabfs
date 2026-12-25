package vfs

import (
	"os"
	"runtime"

	"golang.org/x/sys/unix"
)

// mount tells mounts apart. nullfs has an identity and a mount point of its own, and so has
// each dataset.
type mount struct {
	device uint64
	fsid   unix.Fsid
	on     [1024]byte
}

func mountOf(dir *os.File) (mount, error) {
	var s unix.Statfs_t
	if err := unix.Fstatfs(int(dir.Fd()), &s); err != nil {
		return mount{}, pathError("fstatfs", dir.Name(), err)
	}
	var st unix.Stat_t
	err := unix.Fstat(int(dir.Fd()), &st)
	runtime.KeepAlive(dir)
	if err != nil {
		return mount{}, pathError("fstat", dir.Name(), err)
	}
	return mount{uint64(st.Dev), s.Fsid, s.Mntonname}, nil
}
