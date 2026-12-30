package daemoncli

import (
	"bytes"
	"encoding/binary"
	"net"
	"net/netip"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/testport"
)

func withLabMount(c *Config, listen string) {
	withLabNFS(c, listen)
	c.AllOriginNFSLabMount = true
}

// labMounts are three daemons in this process with the export for a kernel
// client, and an ordinary NFS connection to A (0) and to C (2).
type labMounts struct {
	*catchUpCluster
	rpc  [3]*rpcClient
	root []byte
}

func newLabMounts(t *testing.T, more ...func(*Config)) *labMounts {
	t.Helper()
	testNFSLoopback, testNFSUnreservedPorts = true, true // reserved ports need root
	t.Cleanup(func() { testNFSLoopback, testNFSUnreservedPorts = false, false })
	x := &labMounts{catchUpCluster: &catchUpCluster{serveCluster: newServeCluster(t)}}
	x.published = true
	for m := range x.configs {
		withLabMount(&x.configs[m], "127.0.0.1:"+itoa(testport.Reserve(t)))
		for _, set := range more {
			set(&x.configs[m])
		}
		writeAllOrigin(t, configName(x.configs[m]), x.configs[m])
	}
	return x
}

func startLabMounts(t *testing.T, more ...func(*Config)) *labMounts {
	t.Helper()
	return startLabMountsWith(t, retentionServeOptions, more...)
}

func startLabMountsWith(t *testing.T, opts serveOptions, more ...func(*Config)) *labMounts {
	t.Helper()
	x := newLabMounts(t, more...)
	x.mounted(opts)
	return x
}

// mounted starts the daemons and mounts the volume at A and at C.
func (x *labMounts) mounted(opts serveOptions) {
	t := x.t
	t.Helper()
	x.run(opts)
	for _, m := range []int{0, 2} {
		x.await("an export", func() bool { return strings.Contains(x.logs[m].String(), labReady) })
		x.rpc[m] = dialRPC(t, x.configs[m].AllOriginNFSLabListen)
		root := x.rpc[m].mountRoot(t)
		if x.root != nil && !bytes.Equal(root, x.root) {
			t.Fatal("A and C export two roots")
		}
		x.root = root
	}
	x.await("B's word", func() bool { return strings.Contains(x.logs[1].String(), labIsB) })
}

// nfs calls proc at daemon m and returns the status and what follows it.
func (x *labMounts) nfs(m int, proc uint32, args []byte) (uint32, []byte) {
	x.t.Helper()
	_ = x.rpc[m].conn.SetDeadline(time.Now().Add(30 * time.Second)) // for each call
	body, err := x.rpc[m].call(100003, 3, proc, args)
	if err != nil || len(body) < 4 {
		x.t.Fatalf("procedure %d at daemon %d: %v", proc, m, err)
	}
	return binary.BigEndian.Uint32(body), body[4:]
}

func (x *labMounts) create(m int, name string) []byte {
	x.t.Helper()
	args := append(opaque(opaque(nil, x.root), []byte(name)), make([]byte, 4+6*4)...) // UNCHECKED, no attributes
	st, body := x.nfs(m, 8, args)
	if st != 0 || len(body) < 44 {
		x.t.Fatalf("CREATE at daemon %d: %d", m, st)
	}
	return body[8:44]
}

func (x *labMounts) write(m int, file []byte, data string) uint32 {
	x.t.Helper()
	args := be32(be32(opaque(nil, file), 0), 0)
	st, _ := x.nfs(m, 7, opaque(be32(be32(args, uint32(len(data))), 2), []byte(data)))
	return st
}

func (x *labMounts) read(m int, file []byte) (uint32, string) {
	x.t.Helper()
	st, body := x.nfs(m, 6, be32(be32(be32(opaque(nil, file), 0), 0), 4096))
	if st != 0 {
		return st, ""
	}
	body = body[4+84:]
	return st, string(body[12 : 12+binary.BigEndian.Uint32(body)])
}

// What one node's client wrote the other's reads, through ordinary NFS calls
// without receipts, also after B has stopped. Neither end calls that over.
func TestLabMountExportsWithoutB(t *testing.T) {
	x := startLabMounts(t)
	file := x.create(0, "file")
	turn := func(from, to int, data string) {
		t.Helper()
		if st := x.write(from, file, data); st != 0 {
			t.Fatalf("WRITE at daemon %d: %d", from, st)
		}
		if st, got := x.read(to, file); st != 0 || got != data {
			t.Fatalf("READ at daemon %d: %d %q", to, st, got)
		}
	}
	turn(0, 2, "one from A")
	turn(2, 0, "two from C")
	x.stopOne(1)
	a := x.serves[0].node.Replication()
	x.await("B gone", func() bool { _, ok := a.SessionWith(x.auth.OwnerPartner.Node); return !ok })
	turn(0, 2, "new from A")
	turn(2, 0, "old from C")
	for _, m := range []int{0, 2} {
		if strings.Contains(x.logs[m].String(), labOver) {
			t.Errorf("daemon %d calls a good run over", m)
		}
	}
}

// Without the session between A and C both answer an error for good, never
// "later": a kernel client would wait for that without end.
func TestLabMountSessionLost(t *testing.T) {
	x := startLabMounts(t)
	file := x.create(2, "file")
	r := x.serves[0].node.Replication()
	session, ok := r.SessionWith(x.serves[2].node.Identity().Node)
	if !ok {
		t.Fatal("no session between A and C")
	}
	r.CloseSession(session)
	for _, m := range []int{0, 2} {
		x.await("the end", func() bool { return strings.Contains(x.logs[m].String(), labOver) })
		if st, _ := x.read(m, file); st != 5 {
			t.Errorf("READ at daemon %d: %d", m, st)
		}
		if st := x.write(m, file, "x"); st != 5 {
			t.Errorf("WRITE at daemon %d: %d", m, st)
		}
	}
}

// C cannot listen. A would tell its client to come again for ever, so the run is
// over at both ends.
func TestLabMountWithoutAListenerAtC(t *testing.T) {
	x := newLabMounts(t)
	taken, err := net.Listen("tcp4", x.configs[2].AllOriginNFSLabListen)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = taken.Close() }()
	x.run(retentionServeOptions)
	x.await("C's word", func() bool { return strings.Contains(x.logs[2].String(), "the run is over: ") })
	x.await("A's word", func() bool {
		log := x.logs[0].String()
		return strings.Contains(log, labOver) || strings.Contains(log, "lab NFS export")
	})
	if !strings.Contains(x.logs[0].String(), labReady) {
		return // A never let a client in
	}
	x.await("the end at A", func() bool { return strings.Contains(x.logs[0].String(), labOver) })
	c := dialRPC(t, x.configs[0].AllOriginNFSLabListen)
	x.rpc[0], x.root = c, c.mountRoot(t)
	if st, _ := x.nfs(0, 1, opaque(nil, x.root)); st != 5 {
		t.Errorf("GETATTR at A: %d", st)
	}
}

func TestLabMountKey(t *testing.T) {
	refusedConfigs(t, map[string]func(*Config){
		"the mount alone": func(c *Config) {
			withRetention(c)
			c.AllOriginClientIO, c.AllOriginNFSLabMount = true, true
		},
		"without the lab": func(c *Config) { withLabMount(c, "127.0.0.1:20490"); c.AllOriginNFSLab = false },
		"large without the mount": func(c *Config) {
			withLabMount(c, "127.0.0.1:20490")
			c.AllOriginNFSLabLarge, c.AllOriginNFSLabMount = true, false
		},
		"large alone": func(c *Config) { c.AllOriginNFSLabLarge = true },
	})
	c := newServeCluster(t).configs[0]
	withLabMount(&c, "127.0.0.1:20490")
	o := serveReplication(c, nil, nil).Client
	if !o.LabMount || o.LabNFS || o.Numbered || !o.Barriers || o.ReplyTimeout != labReplyTimeout {
		t.Fatalf("%+v", o)
	}
	l, err := openLabNFS(c, true, false, netip.AddrPort{})
	if err != nil || !l.mount {
		t.Fatalf("%+v, %v", l, err)
	}
	if _, err := openLabNFS(c, false, false, netip.AddrPort{}); err == nil {
		t.Fatal("a node that ran before may export")
	}
}
