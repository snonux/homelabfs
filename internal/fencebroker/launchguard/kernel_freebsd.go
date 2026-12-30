//go:build amd64 || arm64

package launchguard

import (
	"fmt"
	"unsafe"

	"golang.org/x/sys/unix"
)

// readKernel: the loader hands the UUID of the firmware to the kernel, and rc.d/hostid that of the system.
func readKernel() (firmware, system string, boot []byte, err error) {
	if firmware, err = kenv("smbios.system.uuid"); err != nil {
		return "", "", nil, err
	}
	if system, err = unix.Sysctl("kern.hostuuid"); err != nil {
		return "", "", nil, fmt.Errorf("kern.hostuuid: %w", err)
	}
	if boot, err = unix.SysctlRaw("kern.boot_id"); err != nil {
		return "", "", nil, fmt.Errorf("kern.boot_id: %w", err)
	}
	return firmware, system, boot, nil
}

// kenv is kenv(2) with KENV_GET.
func kenv(name string) (string, error) {
	const get = 0
	key, err := unix.BytePtrFromString(name)
	if err != nil {
		return "", err
	}
	var value [128]byte // KENV_MVALLEN
	if _, _, errno := unix.Syscall6(unix.SYS_KENV, get, uintptr(unsafe.Pointer(key)), uintptr(unsafe.Pointer(&value[0])), uintptr(len(value)), 0, 0); errno != 0 {
		return "", fmt.Errorf("kenv %s: %w", name, errno)
	}
	return unix.ByteSliceToString(value[:]), nil
}

// inMemory: a boot empties this file system.
func inMemory(st *unix.Statfs_t) bool { return unix.ByteSliceToString(st.Fstypename[:]) == "tmpfs" }
