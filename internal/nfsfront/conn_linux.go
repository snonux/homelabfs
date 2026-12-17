package nfsfront

import "golang.org/x/sys/unix"

// sendQueue returns the bytes in the socket's send queue not yet
// acknowledged (Linux SIOCOUTQ; after shutdown(SHUT_WR) it also counts the
// FIN until it is acknowledged).
func sendQueue(fd int) (int, error) {
	return unix.IoctlGetInt(fd, unix.SIOCOUTQ)
}
