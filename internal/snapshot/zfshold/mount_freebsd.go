package zfshold

import (
	"fmt"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
)

// MountOf says what dir is on, by the kernel's list of mounts.
func MountOf(dir string) (Mount, error) {
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return Mount{}, err
	}
	var st unix.Statfs_t
	if err := unix.Statfs(real, &st); err != nil {
		return Mount{}, fmt.Errorf("%s: %w", dir, err)
	}
	m := Mount{Root: unix.ByteSliceToString(st.Mntonname[:])}
	if unix.ByteSliceToString(st.Fstypename[:]) == "zfs" {
		m.Dataset = unix.ByteSliceToString(st.Mntfromname[:])
		m.Snapshots = filepath.Join(m.Root, ".zfs", "snapshot")
	}
	m.Below, err = mountsBelow(real)
	return m, err
}

// mountsBelow lists the mount points below dir. Snapshots that somebody looked
// into are mounted too, below .zfs; they hold no data of their own.
func mountsBelow(dir string) ([]string, error) {
	n, err := unix.Getfsstat(nil, unix.MNT_NOWAIT)
	if err != nil {
		return nil, err
	}
	all := make([]unix.Statfs_t, n+64) // room for mounts that come meanwhile
	got, err := unix.Getfsstat(all, unix.MNT_NOWAIT)
	if err != nil {
		return nil, err
	}
	if got == len(all) {
		return nil, fmt.Errorf("more than %d mounts; try again", got)
	}
	var below []string
	for _, st := range all[:got] {
		at := unix.ByteSliceToString(st.Mntonname[:])
		if strings.HasPrefix(at, strings.TrimSuffix(dir, "/")+"/") && !strings.Contains(at, "/.zfs/") {
			below = append(below, at)
		}
	}
	return below, nil
}
