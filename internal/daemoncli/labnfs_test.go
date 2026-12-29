package daemoncli

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/m1client"
	"git.buetow.org/homelabfs/internal/nfsfront"
	"git.buetow.org/homelabfs/internal/testport"
)

const (
	labReady = "lab NFS export ready"
	labIsB   = "lab NFS: this node is B and has no export"
	labOver  = "lab NFS: the run is over"
)

// labExports are three daemons in this process that serve the lab export from
// their configuration, over real sessions, journals and NFS sockets, and a
// client's connection to A (0) and to C (2).
type labExports struct {
	*catchUpCluster
	conn [3]net.Conn
}

func withLabNFS(c *Config, listen string) {
	withRetention(c)
	c.AllOriginClientIO, c.AllOriginNFSLab, c.AllOriginNFSLabListen, c.AllOriginNFSLabClient = true, true, listen, "127.0.0.1"
}

func newLabCluster(t *testing.T) *catchUpCluster {
	t.Helper()
	testNFSLoopback, testNFSUnreservedPorts = true, true // reserved ports need root
	t.Cleanup(func() { testNFSLoopback, testNFSUnreservedPorts = false, false })
	s := &catchUpCluster{serveCluster: newServeCluster(t)}
	s.published = true
	for m := range s.configs {
		withLabNFS(&s.configs[m], "127.0.0.1:"+itoa(testport.Reserve(t)))
		writeAllOrigin(t, configName(s.configs[m]), s.configs[m])
	}
	return s
}

func startLabExports(t *testing.T) *labExports {
	t.Helper()
	x := &labExports{catchUpCluster: newLabCluster(t)}
	x.run(retentionServeOptions)
	for _, m := range []int{0, 2} {
		x.await("an export", func() bool { return strings.Contains(x.logs[m].String(), labReady) })
		var err error
		if x.conn[m], err = net.Dial("tcp4", x.configs[m].AllOriginNFSLabListen); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = x.conn[m].Close() })
	}
	x.await("B's word", func() bool { return strings.Contains(x.logs[1].String(), labIsB) })
	if c, err := net.Dial("tcp4", x.configs[1].AllOriginNFSLabListen); err == nil {
		_ = c.Close()
		t.Fatal("B listens")
	}
	return x
}

// end stops daemon m and returns what it closed with.
func (x *labExports) end(m int) error {
	x.t.Helper()
	x.cancels[m]()
	err := <-x.done[m]
	x.done[m] = nil
	return err
}

// What milestone M1 asks for, inside one process: a client reads at A what it
// wrote at C and the other way round, and B stops half way.
func TestLabExportsBothDirectionsWithoutB(t *testing.T) {
	x := startLabExports(t)
	var out bytes.Buffer
	stopB := func() error {
		x.stopOne(1)
		a := x.serves[0].node.Replication()
		x.await("B gone", func() bool { _, ok := a.SessionWith(x.auth.OwnerPartner.Node); return !ok })
		return nil
	}
	if err := m1client.Exercise(x.conn[0], x.conn[2], uuidN(7), &out, stopB); err != nil {
		t.Fatalf("%v after\n%s", err, out.String())
	}
	if n := strings.Count(out.String(), "verified="); n != 4 || strings.Count(out.String(), "WAIT_B_STOP") != 1 {
		t.Fatalf("output:\n%s", out.String())
	}
	for _, m := range []int{0, 2} { // before A stops, for that ends the run at C
		if strings.Contains(x.logs[m].String(), labOver) {
			t.Errorf("daemon %d calls a good run over", m)
		}
	}
	for _, m := range []int{0, 2} { // every answer was confirmed
		if err := x.end(m); errors.Is(err, nfsfront.ErrNotClosed) {
			t.Errorf("daemon %d: %v", m, err)
		}
	}
}

// The client of one export goes away with an answer it never confirmed. That
// daemon says so when it stops, and the other export gives no success any more.
func TestLabExportsLostReceipt(t *testing.T) {
	for _, lost := range []int{0, 2} {
		x := startLabExports(t)
		// Before the confirmation of the CREATE come the hello, MOUNT, its
		// confirmation and the CREATE. The exercise creates at its second argument.
		cut := &cutConn{Conn: x.conn[lost], after: 4}
		cause := m1client.Exercise(x.conn[2-lost], cut, uuidN(7), io.Discard, nil)
		if cause == nil || !strings.Contains(cause.Error(), "receipt for RPC 3") {
			t.Fatalf("lost at %d: %v", lost, cause)
		}
		e, err := x.serves[2-lost].node.Client().LabEndpoint()
		if err == nil {
			root := x.root(2 - lost)
			q := createCommand(root, "later")
			q.Mount = root.Home
			if got := e.Call(t.Context(), 1000, clientRoot, q); got.Code == fsapi.OK {
				t.Fatalf("export %d changed the volume past an unconfirmed answer", 2-lost)
			}
		}
		if err := x.end(lost); !errors.Is(err, nfsfront.ErrNotClosed) {
			t.Fatalf("daemon %d stopped without a word: %v; the client: %v", lost, err, cause)
		}
	}
}

// A and C lose their session while the client is idle, because one of them
// stops: the other says that the run is over, and its next call gets an error,
// not a wait.
func TestLabExportsSessionLost(t *testing.T) {
	for _, stopped := range []int{0, 2} {
		x := startLabExports(t)
		left := 2 - stopped
		x.stopOne(stopped)
		x.await("the other's word", func() bool { return strings.Contains(x.logs[left].String(), labOver) })
		if err := m1client.Exercise(x.conn[left], x.conn[left], uuidN(7), io.Discard, nil); err == nil {
			t.Fatalf("node %d serves without node %d", left, stopped)
		}
	}
}

// cutConn closes the connection in place of the write number after+1.
type cutConn struct {
	net.Conn
	after int
}

func (c *cutConn) Write(b []byte) (int, error) {
	if c.after == 0 {
		_ = c.Close()
		return 0, net.ErrClosed
	}
	c.after--
	return c.Conn.Write(b)
}

// A node that ran before stays out, whether or not it wrote anything, and with
// or without its journal. Its files stay as they are.
func TestLabNFSTakesOnlyAFirstStart(t *testing.T) {
	s := newLabCluster(t)
	s.start(retentionServeOptions)
	s.stop()
	again := func(why string) {
		t.Helper()
		_, err := startReplicationServe(t.Context(), s.configs[2], slog.New(slog.DiscardHandler), retentionServeOptions)
		if err == nil || !strings.Contains(err.Error(), "stays out") {
			t.Fatalf("%s: %v", why, err)
		}
	}
	again("a second start")
	if ids, err := incarnations(s.configs[2].ControlDir); err != nil || len(ids) != 1 {
		t.Fatalf("the refused start left %v, %v", ids, err)
	}
	if err := os.RemoveAll(filepath.Join(s.configs[2].ControlDir, "normal-journal")); err != nil {
		t.Fatal(err)
	}
	again("without its journal")
}

func TestLabNFSRefusesTheReplicationAddress(t *testing.T) {
	c := newLabCluster(t).configs[0]
	at := netip.MustParseAddrPort(c.AllOriginNFSLabListen)
	if l, err := openLabNFS(c, true, false, at); l != nil || err == nil || !strings.Contains(err.Error(), "replication address") {
		t.Fatalf("%v, %v", l, err)
	}
	if l, err := openLabNFS(c, true, false, netip.AddrPortFrom(at.Addr(), at.Port()+1)); l == nil || err != nil {
		t.Fatal(err)
	}
}

// A front end whose listener fails is noticed while the daemon runs, and close
// still gets the same result.
func TestLabNFSNoticesAStoppedListener(t *testing.T) {
	l := &labNFS{served: make(chan error, 1)}
	if err := l.stopped(); err != nil {
		t.Fatal(err)
	}
	l.served <- net.ErrClosed
	for range 2 {
		if err := l.stopped(); !errors.Is(err, net.ErrClosed) {
			t.Fatal(err)
		}
	}
}

func TestLabNFSKeys(t *testing.T) {
	good := func(c *Config) { withLabNFS(c, "127.0.0.1:20490") }
	with := func(change func(*Config)) func(*Config) { return func(c *Config) { good(c); change(c) } }
	refusedConfigs(t, map[string]func(*Config){
		"without all_origin":    with(func(c *Config) { c.AllOrigin, c.AllOriginAuthority = false, "" }),
		"without client io":     with(func(c *Config) { c.AllOriginClientIO = false }),
		"addresses alone":       with(func(c *Config) { c.AllOriginNFSLab = false }),
		"no listen address":     with(func(c *Config) { c.AllOriginNFSLabListen = "" }),
		"no client":             with(func(c *Config) { c.AllOriginNFSLabClient = "" }),
		"with checkpoints":      with(func(c *Config) { c.AllOriginCheckpoints = true }),
		"with readiness":        with(func(c *Config) { c.AllOriginReadiness = true }),
		"with accept loss":      with(func(c *Config) { c.AllOriginAcceptLoss = true }),
		"every address":         with(func(c *Config) { c.AllOriginNFSLabListen = "0.0.0.0:20490" }),
		"a public address":      with(func(c *Config) { c.AllOriginNFSLabListen, c.AllOriginNFSLabClient = "8.8.8.8:20490", "8.8.4.4" }),
		"a name":                with(func(c *Config) { c.AllOriginNFSLabListen = "localhost:20490" }),
		"the NFS port":          with(func(c *Config) { c.AllOriginNFSLabListen = "127.0.0.1:2049" }),
		"a reserved port":       with(func(c *Config) { c.AllOriginNFSLabListen = "127.0.0.1:900" }),
		"a client net":          with(func(c *Config) { c.AllOriginNFSLabClient = "127.0.0.0/8" }),
		"loopback and private":  with(func(c *Config) { c.AllOriginNFSLabClient = "10.77.0.14" }),
		"two address families":  with(func(c *Config) { c.AllOriginNFSLabClient = "::1" }),
		"a mapped IPv4 address": with(func(c *Config) { c.AllOriginNFSLabClient = "::ffff:127.0.0.1" }),
	})
	for _, x := range [][2]string{{"127.0.0.1:20490", "127.0.0.1"}, {"10.77.0.11:20490", "10.77.0.14"}} {
		c := newServeCluster(t).configs[0]
		withLabNFS(&c, x[0])
		c.AllOriginNFSLabClient = x[1]
		writeAllOrigin(t, configName(c), c)
		loaded, err := loadConfig(t.Context(), configName(c))
		if err != nil {
			t.Fatal(err)
		}
		n, err := labNFSSettingsOf(loaded)
		if err != nil || n.listen != netip.MustParseAddrPort(x[0]) || n.client != netip.MustParseAddr(x[1]) {
			t.Fatalf("%v: %+v, %v", x, n, err)
		}
	}
}

// Without the key there is no export, no listener and no change of the client path.
func TestLabNFSOffByDefault(t *testing.T) {
	c := newServeCluster(t).configs[0]
	withRetention(&c)
	c.AllOriginClientIO = true
	if l, err := openLabNFS(c, false, false, netip.AddrPort{}); l != nil || err != nil {
		t.Fatalf("%v, %v", l, err)
	}
	r := serveReplication(c, nil, nil)
	if o := r.Client; o.LabNFS || o.Numbered || o.Barriers || o.ReplyTimeout != 0 {
		t.Fatalf("%+v", o)
	}
	var none *labNFS
	none.run(context.Background(), nil)
	if err := none.close(); err != nil {
		t.Fatal(err)
	}
}
