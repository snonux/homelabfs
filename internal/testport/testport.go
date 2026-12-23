// Package testport reserves TCP ports for tests whose server binds a
// configured port itself, so that the test can neither pass it a listener nor
// let it choose port 0. Only tests import it.
//
// Binding port 0, closing the listener and using its port later does not
// reserve anything: the kernel may give the port to the next caller, in this
// or in another test process (task 8c5).
package testport

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"net"
	"syscall"
	"testing"
)

// Reserved ports lie below the ephemeral ranges of Linux (32768) and FreeBSD
// (10000), so the kernel never gives one to a socket that asks for port 0 or
// connects.
const (
	firstPort = 5000
	portCount = 5000
)

// Reserve returns a TCP port that is free on every host (127.0.0.1 if none is
// given) and that no other call, in any process of this machine, returns until
// t has ended. The server under test binds the port itself and may bind it
// again; if that fails, the fault is the server's.
func Reserve(t testing.TB, hosts ...string) int {
	t.Helper()
	guard, port, err := reserve(firstPort, portCount, hosts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = guard.Close() })
	return port
}

// reserve holds the reservation as a UDP socket on 127.0.0.1 with the port's
// number: only one process can have it, it goes away with its process, and it
// does not stand in the way of a TCP listener on any address.
func reserve(first, count int, hosts []string) (*net.UDPConn, int, error) {
	if len(hosts) == 0 {
		hosts = []string{"127.0.0.1"}
	}
	start := rand.IntN(count)
	for i := range count {
		port := first + (start+i)%count
		guard, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: port})
		if errors.Is(err, syscall.EADDRINUSE) {
			continue // reserved by another test
		}
		if err != nil {
			return nil, 0, err
		}
		err = free(port, hosts)
		if err == nil {
			return guard, port, nil
		}
		_ = guard.Close()
		if !errors.Is(err, syscall.EADDRINUSE) {
			return nil, 0, err
		}
	}
	return nil, 0, fmt.Errorf("no free port on %v in %d-%d", hosts, first, first+count-1)
}

// free reports whether port can be bound on every host: a program that does
// not reserve its ports here may listen on it.
func free(port int, hosts []string) error {
	for _, host := range hosts {
		l, err := net.Listen("tcp4", net.JoinHostPort(host, fmt.Sprint(port)))
		if err != nil {
			return err
		}
		if err := l.Close(); err != nil {
			return err
		}
	}
	return nil
}
