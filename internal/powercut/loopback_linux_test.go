package powercut

import (
	"errors"
	"net/netip"

	"golang.org/x/sys/unix"
)

// addLoopback gives the interface alias name (lo:1) the address.
func addLoopback(name, address string) error {
	fd, err := unix.Socket(unix.AF_INET, unix.SOCK_DGRAM, 0)
	if err != nil {
		return err
	}
	r, err := unix.NewIfreq(name)
	if err == nil {
		a := netip.MustParseAddr(address).As4()
		if err = r.SetInet4Addr(a[:]); err == nil {
			err = unix.IoctlIfreq(fd, unix.SIOCSIFADDR, r)
		}
	}
	return errors.Join(err, unix.Close(fd))
}
