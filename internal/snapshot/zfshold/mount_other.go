//go:build !freebsd

package zfshold

import "fmt"

// MountOf works on FreeBSD only, which all storage hosts run.
func MountOf(dir string) (Mount, error) {
	return Mount{}, fmt.Errorf("%s: its ZFS dataset is only known on FreeBSD", dir)
}
