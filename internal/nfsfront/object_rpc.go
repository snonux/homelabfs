package nfsfront

// M1 uses one final fragment per ONC RPC v2 record. Before sending any
// NFSv3 or MOUNTv3 call, the disposable uncached client sends procedure
// 0 with the fixed eight bytes HFSNFS01. After each ordinary reply, even
// NULL, MOUNT or an error, it sends procedure 1 with the data call's XID
// and the fixed SHA-256 of the entire RPC reply without its record marker.
// Both private calls use empty AUTH_NONE credentials and verifier. Both
// answers are accepted SUCCESS void. The second follows the observer.
// This protocol assumes a cooperating client on the admitted lab address.

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"io"
	"time"
)

const (
	objectProgram = 0x40004d31
	objectVersion = 1
)

var errObjectProtocol = errors.New("nfsfront: invalid observed object RPC")

// A receipt is due within RecordTimeout from delivery. Only the first
// byte of a new data call can use the longer idle timeout.
func (s *Server) objectRecord(c *served, idle bool, limit int) ([]byte, error) {
	var marker [4]byte
	start := 0
	if idle {
		if err := c.conn.SetReadDeadline(time.Now().Add(s.c.IdleTimeout)); err != nil {
			return nil, err
		}
		if ending, _ := c.ending(); ending {
			return nil, errEnding
		}
		if _, err := io.ReadFull(c.conn, marker[:1]); err != nil {
			return nil, err
		}
		start = 1
	}
	if err := c.conn.SetReadDeadline(time.Now().Add(s.c.RecordTimeout)); err != nil {
		return nil, err
	}
	if ending, _ := c.ending(); ending {
		return nil, errEnding
	}
	if _, err := io.ReadFull(c.conn, marker[start:]); err != nil {
		return nil, err
	}
	head := binary.BigEndian.Uint32(marker[:])
	n := head & 0x7fffffff
	if head>>31 != 1 || n < 40 || n > uint32(limit) {
		return nil, errObjectProtocol
	}
	raw := make([]byte, n)
	_, err := io.ReadFull(c.conn, raw)
	return raw, err
}

func objectPrivate(d *decoder, proc uint32) (uint32, bool) {
	xid := d.uint32()
	for _, v := range [...]uint32{msgCall, rpcVersion, objectProgram, objectVersion, proc, authNone, 0, authNone, 0} {
		if d.uint32() != v {
			return 0, false
		}
	}
	return xid, xid != 0 && d.err == nil
}

func objectHello(msg []byte) (uint32, bool) {
	d := &decoder{b: msg}
	xid, ok := objectPrivate(d, 0)
	return xid, ok && string(d.b) == "HFSNFS01"
}

func objectReceipt(msg []byte, original uint32, reply []byte) (uint32, bool) {
	d := &decoder{b: msg}
	xid, ok := objectPrivate(d, 1)
	sum := sha256.Sum256(reply)
	return xid, ok && xid != original && d.uint32() == original && d.err == nil && bytes.Equal(d.b, sum[:])
}

func objectDataCall(msg []byte) (*call, bool) {
	c, deny, err := parseCall(msg)
	if c == nil || err != nil || deny != nil || c.xid == 0 || c.vers != 3 || c.prog != progNFS && c.prog != progMount {
		return nil, false
	}
	// This lab profile always uses an empty AUTH_NONE verifier.
	d := &decoder{b: msg[24:]} // behind the procedure: credential, then verifier
	d.uint32()                 // the credential's flavor, c.flavor
	cred := d.opaque(400)
	if d.uint32() != authNone || d.uint32() != 0 || d.err != nil {
		return nil, false
	}
	return c, c.flavor == authSys || c.proc == 0 && c.flavor == authNone && len(cred) == 0
}
