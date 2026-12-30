package daemoncli

import "golang.org/x/sys/unix"

// physicalMemory is in bytes.
func physicalMemory() (uint64, error) {
	var i unix.Sysinfo_t
	if err := unix.Sysinfo(&i); err != nil {
		return 0, err
	}
	return uint64(i.Totalram) * uint64(i.Unit), nil //nolint:unconvert // other widths on other machines
}
