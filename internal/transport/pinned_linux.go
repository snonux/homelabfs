package transport

import (
	"encoding/binary"
	"errors"
	"net/netip"
	"syscall"

	"golang.org/x/sys/unix"
)

// queued counts what the other end of a connection has not confirmed, the end of the stream too.
func queued(fd int) (int, error) {
	// After a reset of the other end the kernel sends nothing more, but goes on counting.
	if i, err := unix.GetsockoptTCPInfo(fd, unix.IPPROTO_TCP, unix.TCP_INFO); err != nil || i.State == unix.BPF_TCP_CLOSE {
		return 0, err
	}
	return unix.IoctlGetInt(fd, unix.SIOCOUTQ)
}

// silence has nothing to do: the reset of a dropped connection has no data here.
func silence(int) error { return nil }

// routeTo asks the kernel by which interface a packet from local to remote leaves.
func routeTo(local, remote netip.Addr) (_ int, retErr error) {
	fd, err := unix.Socket(unix.AF_NETLINK, unix.SOCK_RAW|unix.SOCK_CLOEXEC, unix.NETLINK_ROUTE)
	if err != nil {
		return 0, err
	}
	defer func() { retErr = errors.Join(retErr, unix.Close(fd)) }()
	if err := unix.SetsockoptTimeval(fd, unix.SOL_SOCKET, unix.SO_RCVTIMEO, &unix.Timeval{Sec: 1}); err != nil {
		return 0, err
	}
	family, bits := byte(unix.AF_INET), byte(32)
	if remote.Is6() {
		family, bits = unix.AF_INET6, 128
	}
	b := make([]byte, unix.SizeofNlMsghdr+unix.SizeofRtMsg)
	b[unix.SizeofNlMsghdr], b[unix.SizeofNlMsghdr+1], b[unix.SizeofNlMsghdr+2] = family, bits, bits
	for _, a := range []struct {
		kind uint16
		ip   netip.Addr
	}{{unix.RTA_DST, remote}, {unix.RTA_SRC, local}} {
		ip := a.ip.AsSlice() // 4 or 16 bytes: no padding
		b = binary.NativeEndian.AppendUint16(b, uint16(unix.SizeofRtAttr+len(ip)))
		b = append(binary.NativeEndian.AppendUint16(b, a.kind), ip...)
	}
	binary.NativeEndian.PutUint32(b, uint32(len(b))) //nolint:gosec // some 70 bytes
	binary.NativeEndian.PutUint16(b[4:], unix.RTM_GETROUTE)
	binary.NativeEndian.PutUint16(b[6:], unix.NLM_F_REQUEST)
	if err := unix.Sendto(fd, b, 0, &unix.SockaddrNetlink{Family: unix.AF_NETLINK}); err != nil {
		return 0, err
	}
	answer := make([]byte, 8192)
	n, from, err := unix.Recvfrom(fd, answer, 0)
	if err != nil {
		return 0, err
	}
	if k, ok := from.(*unix.SockaddrNetlink); !ok || k.Pid != 0 {
		return 0, errNoRouteAnswer
	}
	messages, err := syscall.ParseNetlinkMessage(answer[:n])
	if err != nil {
		return 0, err
	}
	for i := range messages {
		m := &messages[i]
		switch m.Header.Type {
		case unix.NLMSG_ERROR:
			if len(m.Data) >= 4 {
				if e := int32(binary.NativeEndian.Uint32(m.Data)); e < 0 { //nolint:gosec // a negative errno
					return 0, syscall.Errno(-e)
				}
			}
		case unix.RTM_NEWROUTE:
			attributes, err := syscall.ParseNetlinkRouteAttr(m)
			if err != nil {
				return 0, err
			}
			for _, a := range attributes {
				if a.Attr.Type == unix.RTA_OIF && len(a.Value) == 4 {
					return int(binary.NativeEndian.Uint32(a.Value)), nil
				}
			}
		}
	}
	return 0, errNoRouteAnswer
}
