package launchguard

import (
	"encoding/hex"
	"fmt"
	"os"
	"strings"

	"golang.org/x/sys/unix"
)

// readKernel is for a host of tests: no guard of the lab runs on Linux.
func readKernel() (firmware, system string, boot []byte, err error) {
	id, err := fromKernel("/proc/sys/kernel/random/boot_id", unix.PROC_SUPER_MAGIC)
	if err != nil {
		return "", "", nil, err
	}
	if boot, err = hex.DecodeString(strings.ReplaceAll(id, "-", "")); err != nil {
		return "", "", nil, fmt.Errorf("boot_id: %w", err)
	}
	if firmware, err = fromKernel("/sys/class/dmi/id/product_uuid", unix.SYSFS_MAGIC); err != nil {
		return "", "", nil, err
	}
	raw, err := os.ReadFile("/etc/machine-id")
	return firmware, strings.TrimSpace(string(raw)), boot, err
}

// fromKernel reads a file that the kernel makes. Another file system there has only somebody's copy.
func fromKernel(path string, magic int64) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }() // it was only read
	var st unix.Statfs_t
	if err := unix.Fstatfs(int(f.Fd()), &st); err != nil || int64(st.Type) != magic {
		return "", fmt.Errorf("%s is not of the kernel (file system %x): %v", path, st.Type, err)
	}
	raw := make([]byte, 128)
	n, err := f.Read(raw)
	return strings.TrimSpace(string(raw[:n])), err
}

// inMemory: a boot empties this file system.
func inMemory(st *unix.Statfs_t) bool { return int64(st.Type) == unix.TMPFS_MAGIC }
