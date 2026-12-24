package powercut

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"time"
)

// A small NFSv3 client for the daemon job. The kernel's client would cache, and in the
// guest it would mount a server on the same machine. This one has no cache: a reply is
// the server's word that the command is durable (every WRITE is answered FILE_SYNC).

const (
	nfsProgram, mountProgram = 100003, 100005

	nfsSetattr, nfsLookup, nfsRead, nfsWrite, nfsCreate, nfsRemove, nfsRename, nfsReaddir = 2, 3, 6, 7, 8, 12, 14, 16

	// nfsJukebox: not executed, ask again.
	nfsJukebox = 10008
	nfsPiece   = 64 << 10
	// nfsPatience is how long one call may take, with all its repeats.
	nfsPatience = 60 * time.Second
	maxReply    = 2 << 20
)

type nfsClient struct {
	conn net.Conn
	xid  uint32
	root []byte
}

// xdr builds arguments and reads replies. A reply that is too short sets bad.
type xdr struct {
	b   []byte
	bad bool
}

func (x *xdr) put(v ...uint32) *xdr {
	for _, n := range v {
		x.b = binary.BigEndian.AppendUint32(x.b, n)
	}
	return x
}

func (x *xdr) put64(v uint64) *xdr {
	x.b = binary.BigEndian.AppendUint64(x.b, v)
	return x
}

func (x *xdr) putBytes(v []byte) *xdr {
	x.put(uint32(len(v)))
	x.b = append(append(x.b, v...), make([]byte, -len(v)&3)...)
	return x
}

func (x *xdr) take(n int) []byte {
	if n < 0 || n > len(x.b) {
		x.b, x.bad = nil, true
		return make([]byte, min(max(n, 0), 8))
	}
	v := x.b[:n]
	x.b = x.b[n:]
	return v
}

func (x *xdr) u32() uint32 { return binary.BigEndian.Uint32(x.take(4)) }
func (x *xdr) u64() uint64 { return binary.BigEndian.Uint64(x.take(8)) }

func (x *xdr) bytes() []byte {
	n := int(x.u32())
	v := x.take(n)
	x.take(-n & 3)
	return v
}

// attr skips a post_op_attr.
func (x *xdr) attr() {
	if x.u32() == 1 {
		x.take(84)
	}
}

// dialNFS connects from the address client and mounts the export. The daemon takes only
// reserved source ports; without reserved any port does (tests).
func dialNFS(server string, client netip.Addr, reserved bool) (*nfsClient, error) {
	var conn net.Conn
	err := errors.New("no reserved port is free")
	for port := 1023; port > 700; port-- {
		if !reserved {
			port = 0
		}
		d := net.Dialer{Timeout: 5 * time.Second, LocalAddr: net.TCPAddrFromAddrPort(netip.AddrPortFrom(client, uint16(port)))}
		// A port that an earlier connection used waits for its time: take the next.
		if conn, err = d.Dial("tcp", server); err == nil || !reserved {
			break
		}
	}
	if err != nil {
		return nil, err
	}
	c := &nfsClient{conn: conn}
	r, err := c.call(mountProgram, 1, new(xdr).putBytes([]byte("/")))
	if err == nil {
		c.root = append(c.root, r.bytes()...)
		if r.bad || len(c.root) == 0 {
			err = errors.New("mount: a short reply")
		}
	}
	if err != nil {
		return nil, errors.Join(err, conn.Close())
	}
	return c, nil
}

func (c *nfsClient) close() { _ = c.conn.Close() }

// call sends one call until it has an answer that is not "later". The reader it returns
// stands behind the status.
func (c *nfsClient) call(program, proc uint32, args *xdr) (*xdr, error) {
	end := time.Now().Add(nfsPatience)
	for {
		r, err := c.once(program, proc, args, end)
		if err != nil {
			return nil, fmt.Errorf("NFS call %d: %w", proc, err)
		}
		status := r.u32()
		switch {
		case r.bad:
			return nil, fmt.Errorf("NFS call %d: a short reply", proc)
		case status == 0:
			return r, nil
		case status != nfsJukebox || time.Now().After(end):
			return nil, fmt.Errorf("NFS call %d: status %d", proc, status)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func (c *nfsClient) once(program, proc uint32, args *xdr, end time.Time) (*xdr, error) {
	c.xid++
	cred := new(xdr).put(0).putBytes([]byte("hfs-powercut")).put(uint32(os.Geteuid()), uint32(os.Getegid()), 0)
	m := new(xdr).put(0, c.xid, 0, 2, program, 3, proc, 1).putBytes(cred.b).put(0, 0)
	m.b = append(m.b, args.b...)
	binary.BigEndian.PutUint32(m.b, uint32(len(m.b)-4)|1<<31)
	if err := c.conn.SetDeadline(end); err != nil {
		return nil, err
	}
	if _, err := c.conn.Write(m.b); err != nil {
		return nil, err
	}
	raw, err := c.record()
	if err != nil {
		return nil, err
	}
	r := &xdr{b: raw}
	if id, kind, denied := r.u32(), r.u32(), r.u32(); r.bad || id != c.xid || kind != 1 || denied != 0 {
		return nil, errors.New("the call was denied")
	}
	r.u32()
	r.bytes()
	if s := r.u32(); r.bad || s != 0 {
		return nil, fmt.Errorf("the call was not accepted: %d", s)
	}
	return r, nil
}

// record reads one reply, which may come in several fragments.
func (c *nfsClient) record() (raw []byte, err error) {
	for {
		var h [4]byte
		if _, err = io.ReadFull(c.conn, h[:]); err != nil {
			return nil, err
		}
		v := binary.BigEndian.Uint32(h[:])
		n := int(v &^ (1 << 31))
		if len(raw)+n > maxReply {
			return nil, errors.New("the reply is too long")
		}
		part := make([]byte, n)
		if _, err = io.ReadFull(c.conn, part); err != nil {
			return nil, err
		}
		if raw = append(raw, part...); v>>31 == 1 {
			return raw, nil
		}
	}
}

// at is the root and a name in it, as most calls want them.
func (c *nfsClient) at(name string) *xdr {
	return new(xdr).putBytes(c.root).putBytes([]byte(name))
}

func (c *nfsClient) handle(name string) ([]byte, error) {
	r, err := c.call(nfsProgram, nfsLookup, c.at(name))
	if err != nil {
		return nil, err
	}
	h := r.bytes()
	if r.bad || len(h) == 0 {
		return nil, errors.New("LOOKUP: a short reply")
	}
	return h, nil
}

// run executes one command of the script.
func (c *nfsClient) run(o Op) error {
	var err error
	switch o.Kind {
	case "create": // GUARDED, mode 0600, nothing else set
		_, err = c.call(nfsProgram, nfsCreate, c.at(o.Name).put(1, 1, 0o600, 0, 0, 0, 0, 0))
	case "rename":
		a := c.at(o.Name)
		a.b = append(a.b, c.at(o.To).b...)
		_, err = c.call(nfsProgram, nfsRename, a)
	case "unlink", "reap":
		_, err = c.call(nfsProgram, nfsRemove, c.at(o.Name))
	case "truncate":
		var h []byte
		if h, err = c.handle(o.Name); err == nil {
			_, err = c.call(nfsProgram, nfsSetattr, new(xdr).putBytes(h).put(0, 0, 0, 1).put64(uint64(o.Size)).put(0, 0, 0))
		}
	case "write":
		err = c.write(o)
	default:
		err = errors.New("unknown command")
	}
	if err != nil {
		return fmt.Errorf("%s %s: %w", o.Kind, o.Name, err)
	}
	return nil
}

// write is one call: a command that took two could be half done after a cut, which is a
// state that the script does not have.
func (c *nfsClient) write(o Op) error {
	if len(o.Data) > nfsPiece {
		return fmt.Errorf("%d bytes are more than one WRITE", len(o.Data))
	}
	h, err := c.handle(o.Name)
	if err != nil {
		return err
	}
	n := uint32(len(o.Data))
	r, err := c.call(nfsProgram, nfsWrite, new(xdr).putBytes(h).put64(uint64(o.Off)).put(n, 2).putBytes(o.Data))
	if err != nil {
		return err
	}
	if r.u32() == 1 {
		r.take(24)
	}
	r.attr()
	if count, stable := r.u32(), r.u32(); r.bad || count != n || stable != 2 {
		return fmt.Errorf("%d of %d bytes, stable %d", count, n, stable)
	}
	return nil
}

func (c *nfsClient) names() (names []string, err error) {
	cookie, verifier := uint64(0), make([]byte, 8)
	for {
		a := new(xdr).putBytes(c.root).put64(cookie)
		a.b = append(a.b, verifier...)
		r, err := c.call(nfsProgram, nfsReaddir, a.put(nfsPiece))
		if err != nil {
			return nil, err
		}
		r.attr()
		copy(verifier, r.take(8))
		seen := len(names)
		for r.u32() == 1 {
			r.u64()
			names = append(names, string(r.bytes()))
			cookie = r.u64()
		}
		if end := r.u32() == 1; r.bad || !end && len(names) == seen {
			return nil, errors.New("READDIR: a short reply")
		} else if end {
			return names, nil
		}
	}
}

// snapshot reads every name of the root and every byte of each file.
func (c *nfsClient) snapshot() (map[string][]byte, error) {
	names, err := c.names()
	if err != nil {
		return nil, err
	}
	got := map[string][]byte{}
	for _, name := range names {
		h, err := c.handle(name)
		if err != nil {
			return nil, err
		}
		data := []byte{}
		for end := false; !end; {
			r, err := c.call(nfsProgram, nfsRead, new(xdr).putBytes(h).put64(uint64(len(data))).put(nfsPiece))
			if err != nil {
				return nil, err
			}
			r.attr()
			r.u32()
			end = r.u32() == 1
			part := r.bytes()
			if r.bad || !end && len(part) == 0 {
				return nil, errors.New("READ: a short reply")
			}
			data = append(data, part...)
		}
		got[name] = data
	}
	return got, nil
}
