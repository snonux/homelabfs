//go:build !freebsd

package zfshold

import "fmt"

// MountedDataset works on FreeBSD only, which all storage hosts run.
func MountedDataset(dir string) (string, error) {
	return "", fmt.Errorf("%s: its ZFS dataset is only known on FreeBSD", dir)
}
