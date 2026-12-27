package nfsfront

import (
	"context"
	"io"
	"net"
	"sync/atomic"
	"syscall"
	"time"
)

// One owner per connection (task 755, review round 3, observer): only the
// goroutine that serves a connection closes its socket, in served.close,
// exactly once, and only after that Close has returned does it leave the
// registries (Server.endConn). Everybody else, Revoke and Server.Close,
// only signals: it raises the end reason and wakes the owner with an
// immediate deadline. Deadlines, read and write errors and peer resets end
// the owner's loop by themselves. TestOnlyOwnerClosesConnections checks
// that Close, CloseWrite and SetLinger on NFS connections appear only in
// this file.

// End reasons, ordered: a signal only ever raises the reason.
const (
	endNone     int32 = iota
	endShutdown       // Server.Close: a clean end while the authority holds
	endReset          // Revoke: the authority is lost, so reset
)

// closeLinger bounds how long a clean close waits for the client's own FIN
// and for the last reply bytes to be acknowledged.
const closeLinger = 2 * time.Second

// served is one accepted NFS connection.
type served struct {
	conn          net.Conn
	reason        atomic.Int32
	gone          chan struct{}   // closed once the owner closed it; nil if it was never served
	objectContext context.Context // only for the observed lab profile
	objectCancel  context.CancelFunc
}

// signal raises the end reason to r and wakes the owner from any read or
// write. The owner sets every deadline before it reads the reason, so the
// wake is never lost: either the owner sees r, or this deadline lands after
// the owner's and ends its blocking call.
func (c *served) signal(r int32) {
	if c.objectCancel != nil {
		c.objectCancel()
	}
	for {
		old := c.reason.Load()
		if old >= r || c.reason.CompareAndSwap(old, r) {
			break
		}
	}
	_ = c.conn.SetDeadline(time.Now())
}

// ending reports a signalled end; reset reports that it must be a reset.
func (c *served) ending() (ending, reset bool) {
	r := c.reason.Load()
	return r != endNone, r == endReset
}

// Close modes of served.close.
type closeMode int

const (
	closeRefused closeMode = iota // never served: a normal close
	closeReset                    // linger 0: unsent bytes are discarded
	closeClean                    // FIN, drain, then a normal close or a reset
)

// close is the only place that closes an NFS connection. A reset discards
// whatever is still unsent, so no byte of the socket leaves after Close
// returns. A clean close sends FIN, waits for the client's FIN and for every
// byte sent to be acknowledged, and closes normally only then; otherwise
// (timeout, a reset signalled meanwhile, a queue it cannot read) it resets.
// A normal close with bytes still queued would let the kernel send them
// after Close returned.
func (c *served) close(mode closeMode) {
	switch {
	case mode == closeRefused, mode == closeClean && c.drain():
		_ = c.conn.Close()
		return
	}
	if l, ok := c.conn.(interface{ SetLinger(int) error }); ok {
		_ = l.SetLinger(0)
	}
	_ = c.conn.Close()
}

// drain sends FIN and reports whether a normal close is safe now.
func (c *served) drain() bool {
	cw, ok := c.conn.(interface{ CloseWrite() error })
	if !ok || cw.CloseWrite() != nil {
		return false
	}
	deadline := time.Now().Add(closeLinger)
	_ = c.conn.SetReadDeadline(deadline)
	if _, reset := c.ending(); reset {
		return false
	}
	if _, err := io.Copy(io.Discard, c.conn); err != nil {
		return false // no FIN from the client in time, or woken by a reset
	}
	for {
		if _, reset := c.ending(); reset {
			return false
		}
		n, ok := unsent(c.conn)
		if !ok {
			return false
		}
		if n == 0 {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// unsent returns the bytes of conn not yet acknowledged by the peer
// (sendQueue, per platform); ok is false when it cannot be read.
func unsent(conn net.Conn) (n int, ok bool) {
	sc, isSys := conn.(syscall.Conn)
	if !isSys {
		return 0, false
	}
	raw, err := sc.SyscallConn()
	if err != nil {
		return 0, false
	}
	var qerr error
	if err := raw.Control(func(fd uintptr) { n, qerr = sendQueue(int(fd)) }); err != nil || qerr != nil {
		return 0, false
	}
	return n, true
}
