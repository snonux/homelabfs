package m1client

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"time"
)

const (
	profile  = 0x40004d31
	mount    = 100005
	nfs      = 100003
	last     = 1 << 31
	maxReply = 64 << 10
)

// Stream is a connection to one export (net.Conn).
type Stream interface {
	io.ReadWriter
	SetDeadline(time.Time) error
}

// Shared by A and C. Data XIDs increase even when switching endpoints.
// The private program gets an independent, disjoint upper half.
type counters struct{ data, private uint32 }

type peer struct {
	name     string
	conn     Stream
	ids      *counters
	root     handle
	verifier [8]byte
	written  bool
}

type xdr []byte

func (b xdr) words(v ...uint32) xdr {
	for _, x := range v {
		b = binary.BigEndian.AppendUint32(b, x)
	}
	return b
}

func (b xdr) opaque(body []byte) xdr {
	b = append(b.words(uint32(len(body))), body...)
	return append(b, make([]byte, -len(body)&3)...)
}

func u32(b []byte) uint32 { return binary.BigEndian.Uint32(b) }

// exchange writes exactly one record and bounds both the wait and the
// allocation for a single last fragment. Never repeat an uncertain call.
func exchange(conn Stream, call xdr) ([]byte, error) {
	if err := conn.SetDeadline(time.Now().Add(15 * time.Second)); err != nil {
		return nil, err
	}
	msg := append(xdr{}.words(last|uint32(len(call))), call...)
	if n, err := conn.Write(msg); err != nil {
		return nil, err
	} else if n != len(msg) {
		return nil, io.ErrShortWrite
	}
	var marker [4]byte
	if _, err := io.ReadFull(conn, marker[:]); err != nil {
		return nil, err
	}
	tag := u32(marker[:])
	if tag < last+8 || tag > last+maxReply {
		return nil, errors.New("invalid or fragmented RPC reply")
	}
	b := make([]byte, tag-last)
	if _, err := io.ReadFull(conn, b); err != nil {
		return nil, err
	}
	if u32(b) != u32(call) || u32(b[4:]) != 1 {
		return nil, errors.New("unmatched RPC reply")
	}
	return b, nil
}

func success(xid uint32) xdr { return xdr{}.words(xid, 1, 0, 0, 0, 0) }

func (p *peer) private(proc uint32, args []byte) error {
	p.ids.private++
	xid := last | p.ids.private
	q := xdr{}.words(xid, 0, 2, profile, 1, proc, 0, 0, 0, 0)
	raw, err := exchange(p.conn, append(q, args...))
	if err != nil {
		return err
	}
	if !bytes.Equal(raw, success(xid)) {
		return fmt.Errorf("profile procedure %d did not return SUCCESS void", proc)
	}
	return nil
}

// Process the entire reply before releasing its observation. A matching
// error reply also requires a receipt. The record marker is never hashed.
func (p *peer) rpc(prog, proc uint32, args xdr, consume func([]byte) error) error {
	p.ids.data++
	xid := p.ids.data
	auth := xdr{}.words(0).opaque([]byte("m1")).words(0, 0, 0) // AUTH_SYS root, no supplementary groups
	q := xdr{}.words(xid, 0, 2, prog, 3, proc, 1).opaque(auth).words(0, 0)
	raw, err := exchange(p.conn, append(q, args...))
	if err != nil {
		return err
	}
	sum := sha256.Sum256(raw)
	switch {
	case len(raw) < 28 || !bytes.HasPrefix(raw, success(xid)):
		err = fmt.Errorf("RPC %d rejected or malformed", xid)
	case u32(raw[24:]) != 0:
		err = fmt.Errorf("RPC %d returned status %d", xid, u32(raw[24:]))
	default:
		err = consume(raw[28:])
	}
	if ack := p.private(1, append(xdr{}.words(xid), sum[:]...)); ack != nil {
		return errors.Join(err, fmt.Errorf("receipt for RPC %d: %w", xid, ack))
	}
	return err
}
