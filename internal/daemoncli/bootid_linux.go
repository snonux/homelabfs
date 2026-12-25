package daemoncli

import (
	"os"
	"strings"
)

// bootID is the kernel's random ID of this boot, or "" if it is not known.
func bootID() string {
	raw, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if err != nil {
		return ""
	}
	return strings.ReplaceAll(strings.TrimSpace(string(raw)), "-", "")
}
