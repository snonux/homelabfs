//go:build amd64 || arm64

package brokerend

import (
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

// timex is struct timex of FreeBSD's sys/timex.h as far as it is used here. Its longs have 64 bits on these machines, so
// maxerror is the fourth 8-byte word. What follows in C is shorter than the rest here.
type timex struct {
	modes        uint32 // zero: it only reads
	offset, freq int64
	maxError     int64 // µs
	_            [60]uint64
}

// clockState is ntp_adjtime(2) without a mode. ntptime(8) shows the same two values (kernel_freebsd_test.go).
func clockState() (int, time.Duration, error) {
	var t timex
	state, _, errno := unix.Syscall(unix.SYS_NTP_ADJTIME, uintptr(unsafe.Pointer(&t)), 0, 0)
	if errno != 0 {
		return 0, 0, errno
	}
	return int(state), time.Duration(t.maxError) * time.Microsecond, nil
}
