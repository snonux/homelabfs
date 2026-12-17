package nfsfront

import "golang.org/x/sys/unix"

// fionwrite is FreeBSD's FIONWRITE, _IOR('f', 119, int): the bytes in the
// send buffer, which keeps data until the peer acknowledges it. x/sys/unix
// does not define it.
const fionwrite = 0x40046677

// sendQueue returns the bytes in the socket's send buffer.
func sendQueue(fd int) (int, error) {
	return unix.IoctlGetInt(fd, fionwrite)
}
