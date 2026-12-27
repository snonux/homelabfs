package daemoncli

import (
	"bytes"
	"errors"
	"net"
	"net/netip"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/m1client"
	"git.buetow.org/homelabfs/internal/nfsfront"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/vfs"
)

// labExports are the exports of A and C over three daemons in this process:
// real sessions, journals and NFS sockets. Only the configuration key is missing.
type labExports struct {
	*catchUpCluster
	conn [3]net.Conn
	auth [3]*nfsfront.Authority
	srv  [3]*nfsfront.Server
}

func startLabExports(t *testing.T) *labExports {
	t.Helper()
	s := newClientCluster(t)
	opts := retentionServeOptions
	opts.assemble = func(_ Config, _ *vfs.OS, r *normalnode.ReplicationConfig) {
		r.Client.Numbered, r.Client.Barriers, r.Client.LabNFS = true, true, true
		r.Client.ReplyTimeout = 12 * time.Second
	}
	s.run(opts)
	x := &labExports{catchUpCluster: s}
	loopback := netip.MustParseAddr("127.0.0.1")
	if _, err := newLabNFS(s.serves[1].node.Client(), loopback, true, nfsfront.NewAuthority()); !errors.Is(err, fsapi.Unsupported) {
		t.Fatalf("B has an export: %v", err)
	}
	for _, m := range []int{0, 2} {
		x.auth[m] = nfsfront.NewAuthority()
		srv, err := newLabNFS(s.serves[m].node.Client(), loopback, true, x.auth[m])
		if err == nil {
			err = x.auth[m].Grant(1)
		}
		if err != nil {
			t.Fatal(err)
		}
		l, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		served := make(chan error, 1)
		go func() { served <- srv.Serve(l) }()
		t.Cleanup(func() {
			_ = srv.Close()
			if err := <-served; err != nil {
				t.Errorf("export %d: %v", m, err)
			}
		})
		if x.conn[m], err = net.Dial("tcp4", l.Addr().String()); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = x.conn[m].Close() })
		x.srv[m] = srv
	}
	return x
}

// What milestone M1 asks for, inside one process: a client reads at A what it
// wrote at C and the other way round, and B stops half way.
func TestLabExportsBothDirectionsWithoutB(t *testing.T) {
	x := startLabExports(t)
	var out bytes.Buffer
	stopB := func() error {
		x.stopOne(1)
		a := x.serves[0].node.Replication()
		x.await("B gone", func() bool { _, ok := a.SessionWith(x.catchUpCluster.auth.OwnerPartner.Node); return !ok })
		return nil
	}
	if err := m1client.Exercise(x.conn[0], x.conn[2], uuidN(7), &out, stopB); err != nil {
		t.Fatalf("%v after\n%s", err, out.String())
	}
	if n := strings.Count(out.String(), "verified="); n != 4 || strings.Count(out.String(), "WAIT_B_STOP") != 1 {
		t.Fatalf("output:\n%s", out.String())
	}
	// Every answer was confirmed, so both exports close as quiescent.
	for _, m := range []int{0, 2} {
		if err := errors.Join(x.srv[m].Close(), x.auth[m].Revoke(t.Context())); err != nil {
			t.Errorf("export %d: %v", m, err)
		}
	}
}

// The client of one export goes away with an answer it never confirmed. That
// export never closes as quiescent, and the other one gives no success any more.
func TestLabExportsLostReceipt(t *testing.T) {
	for _, lost := range []int{0, 2} {
		x := startLabExports(t)
		other := 2 - lost
		// The third record is the confirmation of the CREATE: hello, MOUNT, its
		// confirmation and CREATE come before it.
		cut := &cutConn{Conn: x.conn[lost], after: 4}
		conns := [2]m1client.Stream{x.conn[0], x.conn[2]}
		conns[lost/2] = cut
		var out bytes.Buffer
		a, c := conns[0], conns[1]
		if lost == 0 { // the exercise creates at its second argument
			a, c = c, a
		}
		cause := m1client.Exercise(a, c, uuidN(7), &out, func() error { return errors.New("not reached") })
		if cause == nil || out.Len() != 0 {
			t.Fatalf("lost at %d: %v, %s", lost, cause, out.String())
		}
		if err := x.srv[lost].Close(); !errors.Is(err, nfsfront.ErrNotClosed) {
			t.Fatalf("export %d closed as quiescent: %v; the client: %v", lost, err, cause)
		}
		root := x.root(other)
		e, err := x.serves[other].node.Client().LabEndpoint()
		if err != nil {
			continue // it has ended already
		}
		q := createCommand(root, "later")
		q.Mount = root.Home
		if got := e.Call(t.Context(), 1000, clientRoot, q); got.Code == fsapi.OK {
			t.Fatalf("export %d changed the volume past an unconfirmed answer", other)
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
