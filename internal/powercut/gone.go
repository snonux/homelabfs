package powercut

import (
	"io"
	"os"
	"time"

	"golang.org/x/sys/unix"
)

// gonePoll is how often a writer looks whether somebody still reads its lines.
const gonePoll = 500 * time.Millisecond

// gone reports whether out is a pipe or a socket whose other end is closed. A write would say
// so too, but a writer whose jobs all wait writes nothing. Linux reports a pipe without a
// reader as POLLERR, FreeBSD as POLLHUP; both do it unasked. The poll does not wait, so no
// thread is spent on it. Nothing is written, so the recorder sees no difference. Anything else,
// as a file or a buffer of a test, is never gone.
func gone(out io.Writer) bool {
	f, ok := out.(*os.File)
	if !ok {
		return false
	}
	c, err := f.SyscallConn() // Fd would change how the file blocks
	if err != nil {
		return false
	}
	closed := false
	err = c.Control(func(fd uintptr) {
		p := []unix.PollFd{{Fd: int32(fd)}}
		n, err := unix.Poll(p, 0)
		closed = err == nil && n > 0 && p[0].Revents&(unix.POLLERR|unix.POLLHUP) != 0
	})
	return err == nil && closed
}
