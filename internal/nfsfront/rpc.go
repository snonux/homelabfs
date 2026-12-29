package nfsfront

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// ONC RPC version 2 (RFC 5531) constants used by this slice.
const (
	rpcVersion = 2
	msgCall    = 0
	msgReply   = 1

	replyAccepted = 0
	replyDenied   = 1

	acceptSuccess      = 0
	acceptProgUnavail  = 1
	acceptProgMismatch = 2
	acceptProcUnavail  = 3
	acceptGarbageArgs  = 4

	rejectRPCMismatch = 0
	rejectAuthError   = 1

	authNone = 0
	authSys  = 1

	authBadCred = 1
	authTooWeak = 5

	progNFS   = 100003
	progMount = 100005
	versNFS   = 3
	versMount = 3

	// maxRecord bounds one assembled RPC record: one maximal WRITE plus
	// headers. Larger records close the connection.
	maxRecord = (1 << 20) + 64<<10
	// maxGroups is the AUTH_SYS supplementary group limit (RFC 5531).
	maxGroups = 16
)

// call is one decoded RPC call header; args is the undecoded procedure body.
type call struct {
	xid, prog, vers, proc uint32
	flavor                uint32
	cred                  fsapi.Cred
	args                  *decoder
	epoch                 uint64 // authority epoch it was admitted under; 0 if not
	record                []byte // the whole message, for a relay (relay.go)
}

// readRecord assembles one record-marked RPC message (RFC 5531 section 11).
func readRecord(r io.Reader) ([]byte, error) {
	var out []byte
	for {
		var h [4]byte
		if _, err := io.ReadFull(r, h[:]); err != nil {
			return nil, err
		}
		v := binary.BigEndian.Uint32(h[:])
		n := int(v & 0x7fffffff)
		if len(out)+n > maxRecord {
			return nil, fmt.Errorf("nfsfront: record exceeds %d bytes", maxRecord)
		}
		start := len(out)
		out = append(out, make([]byte, n)...)
		if _, err := io.ReadFull(r, out[start:]); err != nil {
			return nil, err
		}
		if v&0x80000000 != 0 {
			return out, nil
		}
	}
}

// writeRecord sends body as one last fragment.
func writeRecord(w io.Writer, body []byte) error {
	if len(body) > 0x7fffffff {
		return errors.New("nfsfront: reply too large")
	}
	buf := make([]byte, 4, 4+len(body))
	binary.BigEndian.PutUint32(buf, uint32(len(body))|0x80000000)
	_, err := w.Write(append(buf, body...))
	return err
}

// parseCall decodes the call header. A nil call with nil error means the
// message is not a call and is ignored. deny holds a complete MSG_DENIED
// reply when the header is a call this server must reject.
func parseCall(msg []byte) (c *call, deny []byte, err error) {
	d := &decoder{b: msg}
	xid := d.uint32()
	if d.uint32() != msgCall {
		if d.err != nil {
			return nil, nil, d.err
		}
		return nil, nil, nil
	}
	if d.uint32() != rpcVersion {
		if d.err != nil {
			return nil, nil, d.err
		}
		e := denied(xid, rejectRPCMismatch)
		e.uint32(rpcVersion)
		e.uint32(rpcVersion)
		return nil, e.b, nil
	}
	c = &call{xid: xid, prog: d.uint32(), vers: d.uint32(), proc: d.uint32()}
	c.flavor = d.uint32()
	body := d.opaque(400)
	d.uint32() // verifier flavor: ignored, replies carry AUTH_NONE
	d.opaque(400)
	if d.err != nil {
		return nil, nil, d.err
	}
	switch c.flavor {
	case authSys:
		cred, ok := parseAuthSys(body)
		if !ok {
			e := denied(xid, rejectAuthError)
			e.uint32(authBadCred)
			return nil, e.b, nil
		}
		c.cred = cred
	case authNone:
	default:
		e := denied(xid, rejectAuthError)
		e.uint32(authTooWeak)
		return nil, e.b, nil
	}
	c.args = d
	return c, nil, nil
}

// parseAuthSys decodes AUTH_SYS credentials. The guest kernel is trusted for
// uid, gid and up to 16 groups; admission limits which clients can connect.
func parseAuthSys(body []byte) (fsapi.Cred, bool) {
	d := &decoder{b: body}
	d.uint32() // stamp
	d.opaque(255)
	cred := fsapi.Cred{UID: d.uint32(), GID: d.uint32()}
	n := d.uint32()
	if d.err != nil || n > maxGroups {
		return fsapi.Cred{}, false
	}
	for range n {
		cred.Groups = append(cred.Groups, d.uint32())
	}
	if d.err != nil || len(d.b) != 0 {
		return fsapi.Cred{}, false
	}
	return cred, true
}

func denied(xid, stat uint32) *encoder {
	e := &encoder{}
	e.uint32(xid)
	e.uint32(msgReply)
	e.uint32(replyDenied)
	e.uint32(stat)
	return e
}

// accepted starts an accepted reply with an AUTH_NONE verifier.
func accepted(xid, stat uint32) *encoder {
	e := &encoder{}
	e.uint32(xid)
	e.uint32(msgReply)
	e.uint32(replyAccepted)
	e.uint32(authNone)
	e.uint32(0)
	e.uint32(stat)
	return e
}

func tooWeak(xid uint32) []byte {
	e := denied(xid, rejectAuthError)
	e.uint32(authTooWeak)
	return e.b
}
