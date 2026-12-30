//go:build !linux

package daemoncli

import "golang.org/x/sys/unix"

// physicalMemory is in bytes.
func physicalMemory() (uint64, error) { return unix.SysctlUint64("hw.physmem") }
