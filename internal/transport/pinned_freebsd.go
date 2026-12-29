package transport

import (
	"errors"
	"net/netip"
	"os"
	"sync/atomic"
	"time"

	"golang.org/x/net/route"
	"golang.org/x/sys/unix"
)

// queued counts what the other end of a connection has not confirmed.
func queued(fd int) (int, error) {
	const fionwrite = 0x40046677 // of sys/filio.h, which x/sys does not have
	return unix.IoctlGetInt(fd, fionwrite)
}

var routeAsked atomic.Uint32

// routeTo asks the kernel by which interface a packet to remote leaves. FreeBSD does not look at
// the sender's address for that.
func routeTo(_, remote netip.Addr) (_ int, retErr error) {
	fd, err := unix.Socket(unix.AF_ROUTE, unix.SOCK_RAW|unix.SOCK_CLOEXEC, unix.AF_UNSPEC)
	if err != nil {
		return 0, err
	}
	defer func() { retErr = errors.Join(retErr, unix.Close(fd)) }()
	if err := unix.SetsockoptTimeval(fd, unix.SOL_SOCKET, unix.SO_RCVTIMEO, &unix.Timeval{Sec: 1}); err != nil {
		return 0, err
	}
	var to route.Addr = &route.Inet6Addr{IP: remote.As16()}
	if remote.Is4() {
		to = &route.Inet4Addr{IP: remote.As4()}
	}
	seq := int(routeAsked.Add(1) & 0x7fffffff)
	ask := route.RouteMessage{Version: unix.RTM_VERSION, Type: unix.RTM_GET, Flags: unix.RTF_UP | unix.RTF_HOST, ID: uintptr(os.Getpid()), Seq: seq, Addrs: []route.Addr{to}} //nolint:gosec // a pid
	b, err := ask.Marshal()
	if err != nil {
		return 0, err
	}
	if _, err := unix.Write(fd, b); err != nil {
		return 0, err // ESRCH: no route
	}
	// The socket hears every change of the routes too.
	answer := make([]byte, 4096)
	for end := time.Now().Add(time.Second); time.Now().Before(end); {
		n, err := unix.Read(fd, answer)
		if err != nil {
			return 0, err
		}
		all, err := route.ParseRIB(route.RIBTypeRoute, answer[:n])
		if err != nil {
			continue
		}
		for _, m := range all {
			if r, ok := m.(*route.RouteMessage); ok && r.Type == unix.RTM_GET && r.Seq == seq && r.ID == uintptr(os.Getpid()) { //nolint:gosec // a pid
				if r.Err != nil {
					return 0, r.Err
				}
				if r.Flags&(unix.RTF_REJECT|unix.RTF_BLACKHOLE) != 0 {
					return 0, errors.New("the route drops everything")
				}
				return r.Index, nil
			}
		}
	}
	return 0, errNoRouteAnswer
}
