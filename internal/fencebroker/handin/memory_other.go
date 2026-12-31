//go:build !linux && !freebsd

package handin

import "golang.org/x/sys/unix"

func inMemory(*unix.Statfs_t) bool { return false }
