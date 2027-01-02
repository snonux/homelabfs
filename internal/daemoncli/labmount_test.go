package daemoncli

import (
	"bufio"
	"bytes"
	"cmp"
	"encoding/binary"
	"net"
	"net/netip"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/nfsfront"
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

	patience time.Duration // for each call, 0: half a minute
	asked    [3]time.Time  // when the client at a daemon made its last call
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
	if last := x.asked[m]; !last.IsZero() && time.Since(last) > nfsfront.DefaultIdleTimeout-time.Minute {
		x.rpc[m] = x.rpc[m].again(x.t)
	}
	x.asked[m] = time.Now()
	_ = x.rpc[m].conn.SetDeadline(time.Now().Add(cmp.Or(x.patience, 30*time.Second)))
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
	if st != 0 {
		x.t.Fatalf("CREATE at daemon %d: %d", m, st)
	}
	return handleAt(x.t, "CREATE "+name, body)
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

// Two guests with an address each, at both nodes. At A each sends the same call under the
// same transaction ID; the second is told that the file is there. A third address gets no
// answer, and without the key nor does the second (TestLabMountOneGuest).
func TestLabMountTwoGuests(t *testing.T) {
	x := startLabMounts(t, func(c *Config) { c.AllOriginNFSLabSecondClient = "127.0.0.2" })
	guarded := append(be32(opaque(opaque(nil, x.root), []byte("claim")), 1), make([]byte, 6*4)...)
	other := map[int]*rpcClient{}
	for _, m := range []int{0, 2} {
		other[m] = x.dialFrom("127.0.0.2", m)
		if !bytes.Equal(other[m].mountRoot(t), x.root) {
			t.Fatal("another root for the second guest")
		}
		x.refuses("127.0.0.3", m)
		if n := x.answers(m).nfs; n.Client != "127.0.0.1" || n.SecondClient != "127.0.0.2" || n.MaxConnections != 8 {
			t.Errorf("daemon %d: %+v", m, n)
		}
	}
	const guardedExists = 17
	x.rpc[0].xid, other[0].xid = 77, 77
	first, _ := x.nfs(0, 8, guarded)
	body, err := other[0].call(100003, 3, 8, guarded)
	if err != nil || len(body) < 4 || first != 0 || binary.BigEndian.Uint32(body) != guardedExists {
		t.Fatalf("the same CREATE from two guests: %d, then %x, %v", first, body, err)
	}
	x.rpc[0].xid, other[0].xid = 77, 77 // each sends it again
	first, _ = x.nfs(0, 8, guarded)
	if body, err = other[0].call(100003, 3, 8, guarded); err != nil || first != 0 || binary.BigEndian.Uint32(body) != guardedExists {
		t.Fatalf("sent again: %d, then %x, %v", first, body, err)
	}
	file := x.create(0, "file")
	mine := x.rpc
	x.rpc = [3]*rpcClient{0: other[0], 2: other[2]}
	if st := x.write(2, file, "from the second guest"); st != 0 {
		t.Fatal("WRITE", st)
	}
	x.rpc = mine
	for range labConnections - 1 { // the first guest has all its connections, and the second still gets in
		_ = x.dialFrom("127.0.0.1", 0).mountRoot(t)
	}
	_ = x.dialFrom("127.0.0.2", 0).mountRoot(t)
	if st, got := x.read(0, file); st != 0 || got != "from the second guest" {
		t.Fatalf("READ: %d %q", st, got)
	}
}

func TestLabMountOneGuest(t *testing.T) {
	x := startLabMounts(t)
	for _, m := range []int{0, 2} {
		x.refuses("127.0.0.2", m)
	}
}

// dialFrom connects to daemon m from another address of the loopback.
func (x *labMounts) dialFrom(address string, m int) *rpcClient {
	x.t.Helper()
	d := net.Dialer{LocalAddr: &net.TCPAddr{IP: net.ParseIP(address)}, Timeout: 5 * time.Second}
	conn, err := d.Dial("tcp", x.configs[m].AllOriginNFSLabListen)
	if err != nil {
		x.t.Fatal(err)
	}
	x.t.Cleanup(func() { _ = conn.Close() })
	_ = conn.SetDeadline(time.Now().Add(30 * time.Second))
	return &rpcClient{conn: conn, r: bufio.NewReader(conn), xid: 0x855000}
}

func (x *labMounts) refuses(address string, m int) {
	x.t.Helper()
	before := x.serves[m].lab.server.Stats().Refused
	if body, err := x.dialFrom(address, m).call(100003, 3, 0, nil); err == nil {
		x.t.Fatalf("daemon %d answers %s: %x", m, address, body)
	}
	x.await("a refusal", func() bool { return x.serves[m].lab.server.Stats().Refused == before+1 })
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
	second := func(address string) func(*Config) {
		return func(c *Config) {
			withLabMount(c, "127.0.0.1:20490")
			c.AllOriginNFSLabSecondClient = address
		}
	}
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
		"a second guest without the mount": func(c *Config) {
			withLabNFS(c, "127.0.0.1:20490")
			c.AllOriginNFSLabSecondClient = "127.0.0.2"
		},
		"a second guest alone":              func(c *Config) { c.AllOriginNFSLabSecondClient = "127.0.0.2" },
		"the same guest twice":              second("127.0.0.1"),
		"a second guest of another kind":    second("10.77.0.14"),
		"a second guest of another family":  second("::1"),
		"a second guest that is a net":      second("127.0.0.0/8"),
		"a second guest that is everyone":   second("0.0.0.0"),
		"a second guest with a mapped name": second("::ffff:127.0.0.2"),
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
