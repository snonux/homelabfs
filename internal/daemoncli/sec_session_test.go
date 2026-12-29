package daemoncli

// SEC01, SEC02, SEC04 and SEC07 in the daemon as it is wired (task pr3; docs/Security.md, "SEC coverage map"):
// three daemons, one of which is an admitted node whose connections the test can also write on.

import (
	"context"
	"encoding/binary"
	"io/fs"
	"log/slog"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/secevent"
	"git.buetow.org/homelabfs/internal/transport"
)

// secOptions keep a session for a minute, so that only a refusal ends one.
var secOptions = serveOptions{timeout: time.Minute, tick: 20 * time.Millisecond, maxBackoff: 100 * time.Millisecond, etcdTimeout: time.Second}

// forger is the network of a daemon whose established connections the test writes on, past every
// check that the daemon makes of what it sends itself.
type forger struct {
	transport.TCP
	mu    sync.Mutex
	conns []*forgedConn
}

type forgedConn struct {
	net.Conn
	mu       sync.Mutex // one whole frame at a time
	envelope [transport.HeaderSize]byte
}

func (f *forger) keep(c net.Conn) net.Conn {
	out := &forgedConn{Conn: c}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.conns = append(f.conns, out)
	return out
}

func (f *forger) Dial(ctx context.Context, from, to netip.AddrPort) (net.Conn, error) {
	c, err := f.TCP.Dial(ctx, from, to)
	if err != nil {
		return nil, err
	}
	return f.keep(c), nil
}

func (f *forger) Listen(ctx context.Context, at netip.AddrPort) (net.Listener, error) {
	l, err := f.TCP.Listen(ctx, at)
	return forgedListener{l, f}, err
}

type forgedListener struct {
	net.Listener
	f *forger
}

func (l forgedListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return l.f.keep(c), nil
}

// Write keeps the envelope of the greeting that names the session.
func (c *forgedConn) Write(b []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(b) >= len(c.envelope) && transport.Kind(binary.BigEndian.Uint16(b[12:])) == transport.HelloOK {
		copy(c.envelope[:], b)
	}
	return c.Conn.Write(b)
}

// on is the connection of class in session, and a frame of it without kind and content.
func (f *forger) on(t *testing.T, session fsapi.UUID, class transport.Class) (*forgedConn, transport.Frame) {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, c := range f.conns {
		c.mu.Lock()
		e := c.envelope
		c.mu.Unlock()
		out := transport.Frame{Class: transport.Class(e[14]), Correlation: uuidN(80), Binding: uuidN(81)}
		for i, id := range []*fsapi.UUID{&out.Session, &out.Connection, &out.Source, &out.SourceIncarnation, &out.Destination, &out.DestinationIncarnation} {
			copy(id[:], e[16+16*i:])
		}
		if out.Session == session && out.Class == class {
			return c, out
		}
	}
	t.Fatalf("no connection of class %d in the session %v", class, session)
	return nil, transport.Frame{}
}

// startForging is startOne with a network of the test's.
func (s *serveCluster) startForging(m int, opts serveOptions) *forger {
	t, f := s.t, &forger{}
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	c, err := loadConfig(ctx, configName(s.configs[m]))
	if err != nil {
		t.Fatal(err)
	}
	s.cancels[m], s.logs[m] = cancel, &syncBuffer{}
	serve := newReplicationServe(c, slog.New(slog.NewJSONHandler(s.logs[m], nil)), opts)
	local, err := serve.localAddress(ctx, cluster.JSONFile{Path: c.AllOriginCluster}, c.NodeID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := serve.prepareReplication(ctx, c); err != nil {
		t.Fatal(serve.closeJournal(err))
	}
	node, _ := fsapi.ParseUUID(c.NodeID)
	serve.node, err = normalnode.Start(ctx, normalnode.Config{ControlDir: c.ControlDir, Node: node, Loader: cluster.JSONFile{Path: c.AllOriginCluster},
		Transport: transport.Config{Local: local, Network: f, Limits: transport.Limits{Message: 1 << 20, Queue: 64, Bytes: 4 << 20, Operations: 64},
			MaxConnections: serveConnections(c), Timeout: opts.timeout, Normal: true}, Replication: serve.replication(c)})
	if err != nil {
		t.Fatal(serve.closeJournal(err))
	}
	done := make(chan error, 1)
	s.serves[m], s.done[m] = serve, done
	go func() { done <- serve.run(ctx) }()
	return f
}

// secured starts three daemons that are READY: A with its security log, B with the forger, and C.
func secured(t *testing.T) (*serveCluster, record.NormalAuthority, *forger) {
	t.Helper()
	s := newServeCluster(t)
	s.setKeys(0, func(c *Config) { c.AllOriginSecurityLog = true })
	t.Cleanup(s.stop)
	s.startOne(0, secOptions)
	f := s.startForging(1, secOptions)
	s.startOne(2, secOptions)
	auth := s.install(0, 1)
	s.await("three daemons READY", s.allReady)
	return s, auth, f
}

func (s *serveCluster) launch(m int) record.Launch {
	id := s.serves[m].node.Identity()
	return record.Launch{Node: id.Node, Incarnation: id.Incarnation}
}

// session is the one that daemon m has with daemon peer.
func (s *serveCluster) session(m, peer int) fsapi.UUID {
	id, _ := s.serves[m].node.Replication().SessionWith(s.launch(peer).Node)
	return id
}

// refusals is how many events of reason daemon m counted for the node of daemon peer.
func (s *serveCluster) refusals(m, peer int, reason secevent.Reason) uint64 {
	l := s.serves[m].security
	l.mu.Lock()
	defer l.mu.Unlock()
	if c := l.counts[securityLine{reason: reason, peer: s.launch(peer).Node, uid: -1}]; c != nil {
		return c.total
	}
	return 0
}

// journalBytes is everything under daemon m's journal root.
func (s *serveCluster) journalBytes(m int) string {
	s.t.Helper()
	var out strings.Builder
	root := filepath.Join(s.configs[m].ControlDir, "normal-journal")
	if err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return err
		}
		b, err := os.ReadFile(p)
		out.WriteString(p)
		out.Write(b)
		return err
	}); err != nil {
		s.t.Fatal(err)
	}
	return out.String()
}

// SEC01: the daemon listens on its registry address and on no other of the machine.
func TestSEC01ListensOnItsAddressAlone(t *testing.T) {
	s := newServeCluster(t)
	serve := startSolo(t, s, 0, defaultServeOptions, func(*Config) {})
	at, err := serve.node.Transport().Address()
	if err != nil {
		t.Fatal(err)
	}
	for _, host := range []string{at.Addr().String(), "127.0.0.1", serveAddress(1), "::1"} {
		c, err := net.DialTimeout("tcp", net.JoinHostPort(host, strconv.Itoa(int(at.Port()))), 5*time.Second)
		if err == nil {
			_ = c.Close()
		}
		if (err == nil) != (host == serveAddress(0)) {
			t.Errorf("%s: %v", host, err)
		}
	}
}

// SEC02, SEC07: B is admitted, has its session with A and is READY. Each claim on that session that is not B's
// to make, and each frame that is none, ends the session, is in A's log under B's name and leaves nothing in
// A's journals. C's session goes on all the time, and B gets a new one.
func TestSEC02FalseClaimsOnAnOpenSession(t *testing.T) {
	s, auth, f := secured(t)
	hash, err := record.NormalAuthorityHash(auth)
	if err != nil {
		t.Fatal(err)
	}
	a, b, c := s.launch(0), s.launch(1), s.launch(2)
	v := auth.Volumes[0]
	stream := record.OriginStream{Cluster: auth.Cluster, Volume: v.Volume, Generation: v.Generation, Configuration: v.Configuration, Epoch: v.Epoch, Origin: b.Node, Journal: uuidN(86)}
	control := func(authority record.Hash, payload any) func(transport.Frame) transport.Frame {
		return func(f transport.Frame) transport.Frame {
			body, err := record.EncodeControl(record.NormalControl{Header: record.ControlHeader{Authority: authority, Closure: auth.Closure, Sender: b, Receiver: a, Session: f.Session}, Payload: payload})
			if err != nil {
				t.Fatal(err)
			}
			f.Kind, f.Body = transport.NormalControl, body
			return f
		}
	}
	opened := func(edit func(*record.OriginStream)) func(transport.Frame) transport.Frame {
		return func(f transport.Frame) transport.Frame {
			k := stream
			edit(&k)
			body, err := record.EncodeNormal(record.NormalRecord{Stream: k, Sequence: 1, Operation: uuidN(82), Creator: b, Payload: record.OriginOpen{Segment: uuidN(83), MaximumBytes: 1 << 20}})
			if err != nil {
				t.Fatal(err)
			}
			f.Kind, f.Body = transport.Data, body
			return f
		}
	}
	send := func(frame func(transport.Frame) transport.Frame, edit func([]byte) []byte) {
		t.Helper()
		conn, envelope := f.on(t, s.session(1, 0), transport.Live)
		wire, err := transport.EncodeNormalFrame(frame(envelope), 1<<20, transport.NormalCapability{Journal: 3, Protocol: 3, Control: 3, Recovery: 3, Features: 15})
		if err != nil {
			t.Fatal(err)
		}
		if edit != nil {
			wire = edit(wire)
		}
		conn.mu.Lock()
		defer conn.mu.Unlock()
		if _, err := conn.Conn.Write(wire); err != nil {
			t.Fatal(err)
		}
	}
	put := func(at int, id fsapi.UUID) func([]byte) []byte {
		return func(b []byte) []byte { copy(b[at:], id[:]); return b }
	}
	cancel := record.Cancel{Operation: uuidN(82)}
	same := control(hash, cancel)
	before, withC := s.journalBytes(0), s.session(0, 2)

	for _, claim := range []struct {
		name   string
		frame  func(transport.Frame) transport.Frame
		edit   func([]byte) []byte
		reason secevent.Reason
	}{
		{"it is node C", same, put(48, c.Node), secevent.TransportStreamDenied},
		{"another lifetime", same, put(64, uuidN(84)), secevent.TransportStreamDenied},
		{"another session", same, put(16, uuidN(84)), secevent.TransportStreamDenied},
		{"for node C", same, put(80, c.Node), secevent.TransportStreamDenied},
		{"no frame", same, func(b []byte) []byte { copy(b[4:], "JUNK"); return b }, secevent.TransportStreamDenied},
		{"a frame of 4 GiB", same, func(b []byte) []byte { binary.BigEndian.PutUint32(b, 1<<32-1); return b }, secevent.TransportStreamDenied},
		{"a second greeting", same, func(b []byte) []byte { binary.BigEndian.PutUint16(b[12:], uint16(transport.Hello)); return b }, secevent.TransportStreamDenied},
		{"another authority", control(record.Hash{9}, cancel), nil, secevent.AuthzFrameDenied},
		{"it is the sequencer", control(hash, record.RequestReply{Operation: uuidN(82), State: 1}), nil, secevent.AuthzFrameDenied},
		{"another volume", opened(func(k *record.OriginStream) { k.Volume = uuidN(84) }), nil, secevent.AuthzFrameDenied},
		{"a higher epoch", opened(func(k *record.OriginStream) { k.Epoch++ }), nil, secevent.AuthzFrameDenied},
		{"another generation", opened(func(k *record.OriginStream) { k.Generation = uuidN(84) }), nil, secevent.AuthzFrameDenied},
		{"another configuration", opened(func(k *record.OriginStream) { k.Configuration = uuidN(84) }), nil, secevent.AuthzFrameDenied},
		{"another cluster", opened(func(k *record.OriginStream) { k.Cluster = uuidN(84) }), nil, secevent.AuthzFrameDenied},
	} {
		old, told := s.session(0, 1), s.refusals(0, 1, claim.reason)
		send(claim.frame, claim.edit)
		s.await(claim.name+": A ends the session and tells it", func() bool {
			return s.session(0, 1) != old && s.refusals(0, 1, claim.reason) == told+1
		})
		s.await(claim.name+": B is READY again", func() bool {
			return s.session(0, 1) != fsapi.UUID{} && s.session(0, 1) == s.session(1, 0) && s.allReady()
		})
	}
	if s.session(0, 2) != withC {
		t.Fatal("C lost its session")
	}
	if s.journalBytes(0) != before {
		t.Fatal("a refused frame is in A's journals")
	}
	// The same two messages without a false claim are no refusal: it was the claim each time.
	told := [2]uint64{s.refusals(0, 1, secevent.TransportStreamDenied), s.refusals(0, 1, secevent.AuthzFrameDenied)}
	for _, frame := range []func(transport.Frame) transport.Frame{same, opened(func(*record.OriginStream) {})} {
		s.await("B is READY", func() bool { return s.session(1, 0) != fsapi.UUID{} && s.allReady() })
		send(frame, nil)
		time.Sleep(200 * time.Millisecond)
	}
	if now := [2]uint64{s.refusals(0, 1, secevent.TransportStreamDenied), s.refusals(0, 1, secevent.AuthzFrameDenied)}; now != told {
		t.Fatalf("A refuses what B may say: %v, before %v", now, told)
	}
}

// asB dials A from B's address with B's stolen registry, as claim and in the given state of that registry.
func (s *serveCluster) asB(t *testing.T, claim cluster.Identity, revision uint64) error {
	t.Helper()
	registry := func(m int) cluster.Node {
		id, _ := fsapi.ParseUUID(s.configs[m].NodeID)
		return cluster.Node{ID: id, Admission: cluster.Admitted, Addresses: []netip.Addr{netip.MustParseAddr(serveAddress(m))}}
	}
	mine := registry(1)
	mine.ID = claim.Node
	r, err := cluster.New(cluster.Config{Cluster: claim.Cluster, Revision: revision, Nodes: []cluster.Node{registry(0), mine}})
	if err != nil {
		t.Fatal(err)
	}
	offer, err := s.serves[0].node.Transport().AdvertiseNormal()
	if err != nil {
		t.Fatal(err)
	}
	e, err := transport.New(transport.Config{Registry: r, Identity: claim, Local: netip.AddrPortFrom(mine.Addresses[0], 0), Network: transport.TCP{}, Limits: transport.Limits{Message: 1 << 20, Queue: 8, Bytes: 4 << 20, Operations: 8},
		MaxConnections: 2, Timeout: 5 * time.Second, Authorizer: agreeable{offer}, Normal: true})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = e.Close() }()
	to, err := s.serves[0].node.Transport().Address()
	if err != nil {
		t.Fatal(err)
	}
	_, err = e.Dial(t.Context(), s.launch(0).Node, to, transport.Control)
	return err
}

// agreeable offers what it was given and takes everything: only the other side refuses.
type agreeable struct{ offer []byte }

func (a agreeable) Advertise() ([]byte, error)                                       { return a.offer, nil }
func (agreeable) Negotiate(cluster.Identity, fsapi.UUID, []byte) error               { return nil }
func (agreeable) Check(cluster.Identity, transport.Frame, transport.Direction) error { return nil }

// SEC02, SEC04, SEC10: who sends from B's address gets a session as B in its present lifetime alone. Another node's
// UUID, a lifetime from before a restart or a rollback, another cluster and another state of the registry are
// refused. B's own session does not notice.
func TestSEC02FalseGreetingsFromANodesAddress(t *testing.T) {
	s, _, _ := secured(t)
	b, id := s.launch(1), s.serves[1].node.Identity()
	other := func(edit func(*cluster.Identity)) cluster.Identity { c := id; edit(&c); return c }
	refused := func(what string, claim cluster.Identity, revision uint64) {
		t.Helper()
		told := s.refusals(0, 1, secevent.TransportHandshakeRefused)
		if err := s.asB(t, claim, revision); err == nil {
			t.Errorf("%s: a session", what)
		}
		s.await(what+" is told", func() bool { return s.refusals(0, 1, secevent.TransportHandshakeRefused) == told+1 })
	}
	own := s.session(0, 1)
	refused("C's identity", other(func(c *cluster.Identity) { c.Node, c.Incarnation = s.launch(2).Node, s.launch(2).Incarnation }), 1)
	refused("a UUID of nobody", other(func(c *cluster.Identity) { c.Node = uuidN(85) }), 1)
	refused("an earlier lifetime", other(func(c *cluster.Identity) { c.Incarnation = uuidN(85) }), 1)
	if err := s.asB(t, id, 1); err == nil { // no refusal of a claim, so it is not told
		t.Error("a second session of B beside its own")
	}
	if s.session(0, 1) != own || !s.allReady() {
		t.Fatal("B's own session was touched")
	}
	s.stopOne(1)
	s.await("B is gone", func() bool { return s.session(0, 1) == fsapi.UUID{} })
	refused("an earlier lifetime while B is away", other(func(c *cluster.Identity) { c.Incarnation = uuidN(85) }), 1)
	refused("another cluster", other(func(c *cluster.Identity) { c.Cluster = uuidN(85) }), 1)
	refused("a later registry", id, 2)
	if err := s.asB(t, id, 1); err != nil {
		t.Fatalf("%v itself is refused: %v", b, err)
	}
}

// SEC07: strangers who open connections without end, and hold them, take no place of a node. Meanwhile A's
// sessions go on, and one that is lost comes back.
func TestSEC07StrangersKeepNoNodeOut(t *testing.T) {
	s, _, f := secured(t)
	to, err := s.serves[0].node.Transport().Address()
	if err != nil {
		t.Fatal(err)
	}
	withB, withC := s.session(0, 1), s.session(0, 2)
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	var flood sync.WaitGroup
	defer func() { stop(); flood.Wait() }()
	var mu sync.Mutex
	hungUp := 0
	for i := range 16 {
		flood.Go(func() {
			d := net.Dialer{LocalAddr: &net.TCPAddr{IP: net.IPv4(127, 0, 2, byte(1+i))}, Timeout: 5 * time.Second}
			for ctx.Err() == nil {
				c, err := d.DialContext(ctx, "tcp4", to.String())
				if err != nil {
					continue
				}
				_ = c.SetReadDeadline(time.Now().Add(20 * time.Second))
				if _, err := c.Read(make([]byte, 1)); err != nil && !os.IsTimeout(err) {
					mu.Lock()
					hungUp++
					mu.Unlock()
				}
				_ = c.Close()
			}
		})
	}
	turned := func(n int) func() bool {
		return func() bool { mu.Lock(); defer mu.Unlock(); return hungUp >= n }
	}
	s.await("300 strangers are turned away", turned(300))
	if s.session(0, 1) != withB || s.session(0, 2) != withC || !s.allReady() {
		t.Fatal("the flood ended a session")
	}
	conn, _ := f.on(t, s.session(1, 0), transport.Control)
	_ = conn.Close()
	s.await("B is back in the flood", func() bool {
		now := s.session(0, 1)
		return now != withB && now != fsapi.UUID{} && s.allReady()
	})
	mu.Lock()
	n := hungUp
	mu.Unlock()
	s.await("the flood goes on", turned(n+50))
	if s.session(0, 2) != withC {
		t.Fatal("C lost its session")
	}
}

// SEC04: the operator takes B out of A's cluster file, and A starts again. B, with its address, its UUID and the
// lifetime that A's authority still names, gets no session any more and is told in the log by its address; while it is
// admitted it gets one. A node that waits for its admission is no better off.
func TestSEC04RemovedNodeGetsNoSession(t *testing.T) {
	for _, admission := range []string{"admitted", "removed", "pending"} {
		s := newServeCluster(t)
		s.setKeys(0, func(c *Config) { c.AllOriginSecurityLog = true })
		t.Cleanup(s.stop)
		raw := string(s.clusterJSON(serveAddress))
		of := strings.Index(raw, s.configs[1].NodeID)
		raw = raw[:of] + strings.Replace(raw[of:], `"admitted"`, `"`+admission+`"`, 1)
		if err := os.WriteFile(s.configs[0].AllOriginCluster, []byte(raw), 0o600); err != nil {
			t.Fatal(err)
		}
		s.startOne(0, secOptions)
		soloAuthority(t, s, 0)
		s.await("A has its authority", func() bool { return s.serves[0].node.Replication().Installed() })
		b, err := fsapi.ParseUUID(s.configs[1].NodeID)
		if err != nil {
			t.Fatal(err)
		}
		err = s.asB(t, cluster.Identity{Cluster: uuidN(1), Node: b, Incarnation: uuidN(41)}, 1)
		s.stopOne(0)
		told := strings.Contains(s.logs[0].String(), "reason=transport-source-refused") && strings.Contains(s.logs[0].String(), "source="+serveAddress(1))
		if in := admission == "admitted"; (err == nil) != in || told == in {
			t.Fatalf("%s: %v, told %v\n%s", admission, err, told, s.logs[0].String())
		}
	}
}
