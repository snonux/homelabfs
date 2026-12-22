package filestore

import "golang.org/x/sys/unix"

func mountOf(path string) (Mount, error) {
	var st unix.Statfs_t
	if err := unix.Statfs(path, &st); err != nil {
		return Mount{}, err
	}
	return Mount{
		Type:    unix.ByteSliceToString(st.Fstypename[:]),
		Dataset: unix.ByteSliceToString(st.Mntfromname[:]),
		Point:   unix.ByteSliceToString(st.Mntonname[:]),
	}, nil
}
