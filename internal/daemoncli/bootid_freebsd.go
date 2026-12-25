package daemoncli

import (
	"encoding/hex"

	"golang.org/x/sys/unix"
)

// bootID is the kernel's random ID of this boot, or "" if it is not known.
func bootID() string {
	raw, err := unix.SysctlRaw("kern.boot_id")
	if err != nil {
		return ""
	}
	return hex.EncodeToString(raw)
}
