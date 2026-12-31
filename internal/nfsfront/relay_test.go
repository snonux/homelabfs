package nfsfront

import (
	"bytes"
	"context"
	"errors"
	"net"
	"net/netip"
	"slices"
	"sync/atomic"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// relayTo passes records to the server of a rig, as A does to C.
type relayTo struct {
	server *Server
	calls  atomic.Int64
	mute   atomic.Bool // the other node does not serve
	broken atomic.Bool
}

func (r *relayTo) Relay(_ context.Context, record []byte) ([]byte, error) {
	r.calls.Add(1)
	if r.broken.Load() {
		return nil, fsapi.IO
	}
	if r.mute.Load() {
		return nil, nil
	}
	return r.server.Relayed(context.Background(), record), nil
}

func (r *relayTo) FinalRefusal() (fsapi.Errno, bool) { return fsapi.IO, r.broken.Load() }

// newRelayRig is a serving front end and a relay in front of it. dial connects
// to the relay.
func newRelayRig(t *testing.T) (r *rig, to *relayTo, dial func() *client) {
	t.Helper()
	r = newRig(t, nil)
	to = &relayTo{server: r.srv}
	auth := NewAuthority()
	if err := auth.Grant(1); err != nil {
		t.Fatal(err)
	}
	s, err := New(relayConfig(r, to, auth))
	if err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	served := make(chan error, 1)
	go func() { served <- s.Serve(l) }()
	t.Cleanup(func() {
		if err := errors.Join(s.Close(), <-served); err != nil {
			t.Error(err)
		}
	})
	return r, to, func() *client {
		conn, err := net.Dial("tcp4", l.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = conn.Close() })
		c := r.dial() // for its credentials
		_ = c.conn.Close()
		c.conn = conn
		return c
	}
}

func relayConfig(r *rig, to *relayTo, auth *Authority) Config {
	return Config{Enabled: true, Relay: to, FinalRefusal: to, Authority: auth, Volume: r.vol.Info.Volume, Root: r.vol.Info.Root,
		IOBytes: 16 << 10, Clients: []netip.Addr{netip.MustParseAddr("127.0.0.1")}, AllowUnreservedPorts: true}
}

// One volume, two ways in: the same handles, bytes, listing and verifier.
func TestRelayServesTheOtherNodesVolume(t *testing.T) {
	r, to, dial := newRelayRig(t)
	far, near := dial(), r.dial()
	root := far.mnt("/")
	if to.calls.Load() != 0 {
		t.Fatal("MOUNT went to the other node")
	}
	if !bytes.Equal(root, near.mnt("/")) {
		t.Fatal("two roots")
	}
	st, fh := far.create(root, "file", createUnchecked, 0o644)
	if st != nfs3OK {
		t.Fatal("CREATE", st)
	}
	data := bytes.Repeat([]byte{0, 1, 255}, 5000)
	st, n, stable, verifier := far.write(fh, 0, data, stableFileSync)
	if st != nfs3OK || n != uint32(len(data)) || stable != stableFileSync || verifier != r.srv.verifier {
		t.Fatal("WRITE", st, n, stable)
	}
	if st, got, _ := near.read(fh, 0, 16<<10); st != nfs3OK || !bytes.Equal(got, data) {
		t.Fatal("READ at the serving node", st, len(got))
	}
	if st, _, _, _ := near.write(fh, 0, []byte("near"), stableFileSync); st != nfs3OK {
		t.Fatal(st)
	}
	if st, got, _ := far.read(fh, 0, 4); st != nfs3OK || string(got) != "near" {
		t.Fatalf("READ through the relay: %d %q", st, got)
	}
	names := []string{}
	for _, e := range far.list(true, root, 4096) {
		names = append(names, e.name)
	}
	if !slices.Equal(names, []string{"file"}) {
		t.Fatal(names)
	}
}

// A retransmission gets the first answer. The same transaction ID from a client
// of the serving node itself is another call.
func TestRelayDuplicates(t *testing.T) {
	r, to, dial := newRelayRig(t)
	c := dial()
	root := c.mnt("/")
	st, fh := c.create(root, "file", createGuarded, 0o644)
	ran := to.calls.Load()
	again, near := dial(), r.dial()
	again.sameXID(c)
	near.sameXID(c)
	if got, same := again.create(root, "file", createGuarded, 0o644); st != nfs3OK || got != nfs3OK || !bytes.Equal(same, fh) || to.calls.Load() != ran {
		t.Fatal("retransmission", st, got)
	}
	if got, _ := near.create(root, "file", createGuarded, 0o644); got != nfs3ErrExist {
		t.Fatal("another client's call was answered from the relay's cache", got)
	}
}

// Two guests mount at the relay and send the same call with the same transaction ID, which
// each of them chooses for itself. The second is a call of its own: the first one's answer
// would tell it that it made the file. Each one's retransmission gets its own answer.
func TestRelayKeepsTwoClientsApart(t *testing.T) {
	r, to, _ := newRelayRig(t)
	auth := NewAuthority()
	if err := auth.Grant(1); err != nil {
		t.Fatal(err)
	}
	config := relayConfig(r, to, auth)
	config.Clients = append(config.Clients, netip.MustParseAddr("127.0.0.2"))
	s, err := New(config)
	if err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	served := make(chan error, 1)
	go func() { served <- s.Serve(l) }()
	t.Cleanup(func() {
		if err := errors.Join(s.Close(), <-served); err != nil {
			t.Error(err)
		}
	})
	from := func(address string) *client {
		d := net.Dialer{LocalAddr: &net.TCPAddr{IP: net.ParseIP(address)}}
		conn, err := d.Dial("tcp4", l.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = conn.Close() })
		c := r.dial() // for its credentials
		_ = c.conn.Close()
		c.conn = conn
		return c
	}
	one := from("127.0.0.1")
	root := one.mnt("/")
	two, oneAgain, twoAgain := from("127.0.0.2"), from("127.0.0.1"), from("127.0.0.2")
	if st, _ := one.create(root, "file", createGuarded, 0o644); st != nfs3OK {
		t.Fatal(st)
	}
	for _, c := range []*client{two, oneAgain, twoAgain} {
		c.sameXID(one)
	}
	if st, _ := two.create(root, "file", createGuarded, 0o644); st != nfs3ErrExist {
		t.Fatal("the second guest got the first one's answer:", st)
	}
	ran := to.calls.Load()
	if st, _ := oneAgain.create(root, "file", createGuarded, 0o644); st != nfs3OK {
		t.Fatal("retransmission of the first", st)
	}
	if st, _ := twoAgain.create(root, "file", createGuarded, 0o644); st != nfs3ErrExist {
		t.Fatal("retransmission of the second", st)
	}
	if to.calls.Load() != ran {
		t.Fatal("a retransmission went to the other node")
	}
}

// A node that does not serve yet costs the client its connection, and it may
// come again. A lost answer is an error for good, never a retry.
func TestRelayWithoutAnAnswer(t *testing.T) {
	_, to, dial := newRelayRig(t)
	c := dial()
	root := c.mnt("/")
	to.mute.Store(true)
	if err := nfs4Send(c.conn, 7, progNFS, procGetattr, c.cred, fhArgs(root).b); err != nil {
		t.Fatal(err)
	}
	assertNoReply(t, c.conn)
	to.mute.Store(false)
	c = dial()
	if st, _ := c.getattr(root); st != nfs3OK {
		t.Fatal("after it serves", st)
	}
	to.broken.Store(true)
	for range 2 {
		if st, _ := c.create(root, "file", createGuarded, 0o644); st != nfs3ErrIO {
			t.Fatal("in doubt", st)
		}
	}
	c.call(progNFS, procNull, nil, acceptSuccess)
}

func TestRelayedNeedsAServingFrontEnd(t *testing.T) {
	r, _, dial := newRelayRig(t)
	_ = dial().mnt("/")
	if got := r.srv.Relayed(context.Background(), []byte("not a call")); got != nil {
		t.Fatalf("garbage: %x", got)
	}
	s := r.srv
	if got := s.Relayed(context.Background(), nullCall()); got == nil {
		t.Fatal("no answer while it serves")
	}
	r.stop()
	if got := s.Relayed(context.Background(), nullCall()); got != nil {
		t.Fatalf("after Close: %x", got)
	}
}

func TestRelayConfig(t *testing.T) {
	r := newRig(t, nil)
	good := relayConfig(r, &relayTo{}, NewAuthority())
	if _, err := New(good); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*Config){
		"both":         func(c *Config) { c.Service = r.vol.Service },
		"neither":      func(c *Config) { c.Relay = nil },
		"no authority": func(c *Config) { c.Authority = nil },
		"no refusal":   func(c *Config) { c.FinalRefusal = nil },
		"object mode":  func(c *Config) { c.ObjectMode = true },
		"a view":       func(c *Config) { c.View.ReadOnly = true },
	} {
		c := good
		change(&c)
		if _, err := New(c); !errors.Is(err, fsapi.Invalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
