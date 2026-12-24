package brokerend

import (
	"unsafe"

	"golang.org/x/sys/unix"
)

// clockState is ntp_adjtime(2) with a struct timex of zeros. Its first field is modes, so nothing is set, and only the
// returned state is used. The buffer is larger than the struct (17 words at most), so its layout does not matter.
func clockState() (int, error) {
	var timex [64]uint64
	state, _, errno := unix.Syscall(unix.SYS_NTP_ADJTIME, uintptr(unsafe.Pointer(&timex)), 0, 0)
	if errno != 0 {
		return 0, errno
	}
	return int(state), nil
}
