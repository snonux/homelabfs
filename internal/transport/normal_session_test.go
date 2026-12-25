package transport

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"net"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// Task 135: the live socket Endpoint speaks the normal 3.0 envelope and
// exchanges HFSNCAP in the greeting only with Config.Normal set (off by
// default).

func normalConfig(t *testing.T, n byte, features uint64) Config {
	t.Helper()
	descriptor, err := EncodeNormalCapability(NormalCapability{3, 3, 3, 3, features})
	if err != nil {
		t.Fatal(err)
	}
	cfg := config(t, n)
	cfg.Authorizer = &negotiator{descriptor: descriptor}
	cfg.Normal = true
	return cfg
}

// firstFrame dials from e to a raw listener on peer 3's address and returns
// the bytes of the first frame e sends. The dial ends when the listener has
// read that frame and closes; its time is only a guard.
func firstFrame(t *testing.T, e *Endpoint, class Class) []byte {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.3:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	got := make(chan []byte, 1)
	go func() {
		c, err := l.Accept()
		if err != nil {
			got <- nil
			return
		}
		defer func() { _ = c.Close() }()
		_ = c.SetReadDeadline(time.Now().Add(30 * time.Second))
		b, _ := readRaw(c, MaxMessage)
		got <- b
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	addr, err := observed(l.Addr())
	if err != nil {
		t.Fatal(err)
	}
	_, _ = e.Dial(ctx, uid(3), addr, class)
	return <-got
}

func TestDefaultEndpointOffersNoNormalCapability(t *testing.T) {
	cfg := normalConfig(t, 2, 3)
	cfg.Normal = false // a Negotiator alone never turns 3.0 on
	e := endpoint(t, cfg)
	b := firstFrame(t, e, Control)
	if len(b) != HeaderSize+helloSize || binary.BigEndian.Uint16(b[8:]) != 1 || binary.BigEndian.Uint16(b[HeaderSize:]) != 1 {
		t.Fatalf("default HELLO is not the 1.0 greeting: len %d %x", len(b), b[:16])
	}
	other := endpoint(t, config(t, 3))
	c, d := connect(t, e, other, Control)
	if c.NormalDescriptor() != nil || d.NormalDescriptor() != nil {
		t.Fatal("default session reports a normal capability")
	}
	if err := c.SendNormal(context.Background(), []byte("x")); err == nil {
		t.Fatal("default session sent a normal envelope")
	}
}

func TestNormalEndpointSendsRuntimeGreeting(t *testing.T) {
	e := endpoint(t, normalConfig(t, 2, 3))
	b := firstFrame(t, e, Control)
	if len(b) != HeaderSize+normalGreetingSize || binary.BigEndian.Uint16(b[8:]) != 3 {
		t.Fatalf("normal HELLO envelope: len %d", len(b))
	}
	f, err := DecodeNormalFrame(b, MaxMessage, runtimeCapability)
	if err != nil || f.Kind != Hello || f.Class != Control {
		t.Fatalf("normal HELLO: %+v %v", f, err)
	}
}

func TestNormalSessionNegotiatesAndCarriesEnvelopes(t *testing.T) {
	a, b := endpoint(t, normalConfig(t, 2, 3)), endpoint(t, normalConfig(t, 3, 3))
	c, d := connect(t, a, b, Control)
	want, _ := EncodeNormalCapability(runtimeCapability)
	if !bytes.Equal(c.NormalDescriptor(), want) || !bytes.Equal(d.NormalDescriptor(), want) {
		t.Fatalf("negotiated descriptors %x %x", c.NormalDescriptor(), d.NormalDescriptor())
	}
	x, y := connect(t, a, b, Live)
	if !bytes.Equal(x.NormalDescriptor(), want) || !bytes.Equal(y.NormalDescriptor(), want) {
		t.Fatal("live connection lost the session's capability")
	}
	ready := sessionControl(t, c, record.SessionReady{Local: record.Hash{1}, Peer: record.Hash{2}})
	if err := c.SendNormal(context.Background(), ready); err != nil {
		t.Fatal(err)
	}
	got := receiveWire(t, d)
	if !bytes.Equal(got, ready) {
		t.Fatal("control envelope changed in carriage")
	}
	request := sessionControl(t, x, record.Cancel{Operation: uid(30)})
	if err := x.SendNormal(context.Background(), request); err != nil {
		t.Fatal(err)
	}
	if got := receiveWire(t, y); !bytes.Equal(got, request) {
		t.Fatal("live envelope changed in carriage")
	}
	if err := c.Send(context.Background(), Ping, fsapi.UUID{}, uid(50), nil); err == nil {
		t.Fatal("1.0 PING sent on a normal session")
	}
	if err := c.SendNormal(context.Background(), request); err == nil {
		t.Fatal("live control kind sent on the control connection")
	}
	for name, mutate := range map[string]func(*Frame){
		"another session":     func(f *Frame) { f.Session = uid(77) },
		"another connection":  func(f *Frame) { f.Connection = uid(78) },
		"another destination": func(f *Frame) { f.DestinationIncarnation = uid(79) },
		"another source":      func(f *Frame) { f.SourceIncarnation = uid(80) },
	} {
		if err := x.SendNormal(context.Background(), envelope(t, x, record.Cancel{Operation: uid(31)}, mutate)); err == nil {
			t.Fatalf("envelope for %s sent", name)
		}
	}
}

// The handshake binds the session with each side's Negotiator before any
// traffic can arrive, so a peer's first frame never meets an unbound
// session; a Negotiator that refuses fails the handshake.
func TestNormalHandshakeBindsSession(t *testing.T) {
	ca, cb := normalConfig(t, 2, 3), normalConfig(t, 3, 3)
	a, b := endpoint(t, ca), endpoint(t, cb)
	c, d := connect(t, a, b, Control)
	na, nb := ca.Authorizer.(*negotiator), cb.Authorizer.(*negotiator)
	want, _ := EncodeNormalCapability(runtimeCapability)
	if na.session != c.Info().Session || na.peer.Node != uid(3) || !bytes.Equal(na.got, want) {
		t.Fatalf("dialer bound %+v %x", na.peer, na.session)
	}
	if nb.session != d.Info().Session || nb.peer.Node != uid(2) || nb.peer.Incarnation != uid(12) {
		t.Fatalf("acceptor bound %+v %x", nb.peer, nb.session)
	}
	refusing := normalConfig(t, 3, 3)
	refusing.Authorizer.(*negotiator).err = errors.New("refused")
	r := endpoint(t, refusing)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	addr, _ := r.Address()
	if c, err := endpoint(t, normalConfig(t, 2, 3)).Dial(ctx, uid(3), addr, Control); err == nil {
		_ = c.Close()
		t.Fatal("a session the acceptor's Negotiator refused was established")
	}
}

func TestNormalSessionRefusesMismatch(t *testing.T) {
	for _, test := range []struct {
		name string
		a, b Config
	}{
		{"normal dials default", normalConfig(t, 2, 3), config(t, 3)},
		{"default dials normal", config(t, 2), normalConfig(t, 3, 3)},
		{"representation-only dialer", normalConfig(t, 2, 1), normalConfig(t, 3, 3)},
		{"representation-only acceptor", normalConfig(t, 2, 3), normalConfig(t, 3, 1)},
	} {
		t.Run(test.name, func(t *testing.T) {
			a, b := endpoint(t, test.a), endpoint(t, test.b)
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			addr, _ := b.Address()
			if c, err := a.Dial(ctx, uid(3), addr, Control); err == nil {
				_ = c.Close()
				t.Fatal("mismatched capability negotiated a session")
			}
		})
	}
}

func TestNormalEndpointNeedsNegotiator(t *testing.T) {
	cfg := config(t, 2)
	cfg.Normal = true
	if _, err := New(cfg); err == nil {
		t.Fatal("normal endpoint without a Negotiator")
	}
	cfg.Authorizer = nil
	if _, err := New(cfg); err == nil {
		t.Fatal("normal endpoint without an Authorizer")
	}
}

// sessionControl encodes one control body on c's session, from c's side.
func sessionControl(t *testing.T, c *Conn, payload any) []byte {
	t.Helper()
	return envelope(t, c, payload, func(*Frame) {})
}

// envelope is sessionControl with the frame's identities mutated first; the
// control header follows the mutated frame, so the codec accepts it.
func envelope(t *testing.T, c *Conn, payload any, mutate func(*Frame)) []byte {
	t.Helper()
	info, local := c.Info(), c.endpoint.cfg.Identity
	f := Frame{Kind: NormalControl, Class: info.Class, Session: info.Session, Connection: info.Connection, Source: local.Node, SourceIncarnation: local.Incarnation, Destination: info.Peer, DestinationIncarnation: info.Incarnation, Correlation: uid(16), Binding: uid(20)}
	mutate(&f)
	header := record.ControlHeader{Authority: record.Hash{1}, Closure: uid(20), Sender: record.Launch{Node: f.Source, Incarnation: f.SourceIncarnation}, Receiver: record.Launch{Node: f.Destination, Incarnation: f.DestinationIncarnation}, Session: f.Session}
	body, err := record.EncodeControl(record.NormalControl{Header: header, Payload: payload})
	if err != nil {
		t.Fatal(err)
	}
	f.Body = body
	wire, err := EncodeNormalFrame(f, MaxMessage, runtimeCapability)
	if err != nil {
		t.Fatal(err)
	}
	return wire
}

func receiveWire(t *testing.T, c *Conn) []byte {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	f, err := c.Receive(ctx)
	if err != nil {
		t.Fatal(err)
	}
	wire, err := EncodeNormalFrame(f, MaxMessage, runtimeCapability)
	if err != nil {
		t.Fatal(err)
	}
	return wire
}

// A default Endpoint whose Authorizer is a Negotiator (as normalnode's
// authz.Authorizer is) accepts no 3.0 control greeting: a peer that forces
// one is refused, and the acceptor's Negotiator is never called (review
// round 1 of task 135; pins acceptHandshake's Config.Normal guard).
func TestDefaultAcceptorRefusesForcedNormalGreeting(t *testing.T) {
	acc := normalConfig(t, 3, 3)
	acc.Normal = false
	a := endpoint(t, normalConfig(t, 2, 3))
	b, err := New(acc)
	if err != nil {
		t.Fatal(err)
	}
	if err := b.Listen(context.Background()); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	addr, _ := b.Address()
	if c, err := a.Dial(ctx, uid(3), addr, Control); err == nil {
		_ = c.Close()
		t.Fatal("a default acceptor took a forced 3.0 control greeting")
	}
	_ = b.Close() // drains the acceptor's handshake worker before the check
	if n := acc.Authorizer.(*negotiator); n.got != nil || n.session.Valid() {
		t.Fatalf("the default acceptor's Negotiator was called: %x", n.got)
	}
}

// A live or bulk connection on a normal Endpoint fails its handshake when
// its control session is gone or replaced before it adopts the session's
// 3.0 protocol, instead of staying 1.0 (review round 1 of task 135). A
// default Endpoint adopts nothing and needs nothing.
func TestAdoptSessionProtocolFailsClosed(t *testing.T) {
	e := endpoint(t, normalConfig(t, 2, 3))
	c := &Conn{class: Live, peer: uid(3), session: uid(40)}
	if err := e.adoptSessionProtocol(c); err == nil {
		t.Fatal("adopted without a control session")
	}
	e.mu.Lock()
	e.sessions[uid(3)] = &session{id: uid(41), normal: &runtimeCapability}
	e.mu.Unlock()
	if err := e.adoptSessionProtocol(c); err == nil || c.normal.Load() != nil {
		t.Fatal("adopted a replaced control session's protocol")
	}
	e.mu.Lock()
	e.sessions[uid(3)] = &session{id: uid(40), normal: &runtimeCapability}
	e.mu.Unlock()
	if err := e.adoptSessionProtocol(c); err != nil || c.normal.Load() == nil {
		t.Fatalf("current session not adopted: %v", err)
	}
	control := &Conn{class: Control, peer: uid(3), session: uid(40)}
	if err := e.adoptSessionProtocol(control); err != nil {
		t.Fatal("a control connection adopts nothing:", err)
	}
	plain := endpoint(t, config(t, 2))
	if err := plain.adoptSessionProtocol(&Conn{class: Live, peer: uid(3), session: uid(40)}); err != nil {
		t.Fatal("a default endpoint failed adoption:", err)
	}
}
