package zfshold

import (
	"fmt"

	"golang.org/x/sys/unix"
)

// MountedDataset is DatasetOf by the mount that dir is on.
func MountedDataset(dir string) (string, error) {
	var st unix.Statfs_t
	if err := unix.Statfs(dir, &st); err != nil {
		return "", fmt.Errorf("%s: %w", dir, err)
	}
	if kind := unix.ByteSliceToString(st.Fstypename[:]); kind != "zfs" {
		return "", fmt.Errorf("%s is on %s, not on ZFS", dir, kind)
	}
	return unix.ByteSliceToString(st.Mntfromname[:]), nil
}
