package daemoncli

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/netip"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/transport"
	"git.buetow.org/homelabfs/internal/vfs"
)

// nothingAuthorized is the Authorizer of a node without an authority.
type nothingAuthorized struct{}

func (nothingAuthorized) Check(cluster.Identity, transport.Frame, transport.Direction) error {
	return errors.New("no authority")
}
func (nothingAuthorized) Advertise() ([]byte, error) { return nil, errors.New("no authority") }
func (nothingAuthorized) Negotiate(cluster.Identity, fsapi.UUID, []byte) error {
	return errors.New("no authority")
}

// newAsker is a transport of node m of s, as the controller of a takeover on that node has it.
func newAsker(t *testing.T, s *serveCluster, m int, launch fsapi.UUID) *transport.Endpoint {
	t.Helper()
	return newAskerOn(t, s, m, launch, transport.TCP{})
}

func newAskerOn(t *testing.T, s *serveCluster, m int, launch fsapi.UUID, network transport.Network) *transport.Endpoint {
	t.Helper()
	node, err := fsapi.ParseUUID(s.configs[m].NodeID)
	if err != nil {
		t.Fatal(err)
	}
	registry, err := cluster.Load(t.Context(), cluster.JSONFile{Path: s.configs[m].AllOriginCluster})
	if err != nil {
		t.Fatal(err)
	}
	peer, err := transport.New(transport.Config{Registry: registry, Identity: cluster.Identity{Cluster: registry.Cluster(), Node: node, Incarnation: launch},
		Local: netip.AddrPortFrom(netip.MustParseAddr(serveAddress(m)), 0), Network: network, Limits: transport.Limits{Message: 1 << 20, Queue: 64, Bytes: 4 << 20, Operations: 64},
		MaxConnections: 4, Timeout: time.Minute, Authorizer: nothingAuthorized{}, Normal: true, Takeover: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = peer.Close() })
	return peer
}

// openSession opens a takeover session of peer with serve.
func openSession(ctx context.Context, t *testing.T, peer *transport.Endpoint, serve *replicationServe) (*transport.TakeoverSession, error) {
	t.Helper()
	addr, err := serve.node.Transport().Address()
	if err != nil {
		t.Fatal(err)
	}
	return peer.DialTakeover(ctx, serve.node.Identity().Node, addr)
}

// wiretap keeps the last connection that was dialled, to write on it past every check of the sender.
type wiretap struct {
	transport.TCP
	last net.Conn
}

func (w *wiretap) Dial(ctx context.Context, from, to netip.AddrPort) (net.Conn, error) {
	c, err := w.TCP.Dial(ctx, from, to)
	w.last = c
	return c, err
}

// What the transport of a daemon with the key refuses is in the log of the daemon, by the name of the node that
// sent it, at the latest when the daemon ends.
func TestTheDaemonTellsWhatItRefuses(t *testing.T) {
	s := newServeCluster(t)
	s.logs[0] = &syncBuffer{}
	serve, stop := runSolo(t, s, 0, takeoverOptions(), takeoverKeys(t, newEtcdPKI(t), closedEndpoint(t)))
	wire := &wiretap{}
	session, err := openSession(t.Context(), t, newAskerOn(t, s, 1, uuidN(77), wire), serve)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := wire.last.Write(bytes.Repeat([]byte("junk"), 1024)); err != nil {
		t.Fatal(err)
	}
	<-session.Done()
	if err := stop(); err != nil {
		t.Fatal(err)
	}
	if said := s.logs[0].String(); !strings.Contains(said, "reason=transport-stream-denied peer="+s.configs[1].NodeID+" new=1 total=1") {
		t.Fatal(said)
	}
}

// stepAsk is one about an authority that serve does not know.
func stepAsk(serve *replicationServe, name byte) record.StepAsk {
	id := serve.node.Identity()
	return record.StepAsk{Ask: uuidN(name), Attempt: uuidN(2), Step: participant.StepGate, To: record.Launch{Node: id.Node, Incarnation: id.Incarnation}, Trigger: 1, Closes: []record.StepClose{{Predecessor: record.Hash{1}}}}
}

// askOn sends ask of the launch me on session, and returns its reply once that is one to this very ask.
func askOn(ctx context.Context, session *transport.TakeoverSession, me record.Launch, closure fsapi.UUID, ask record.StepAsk) (any, error) {
	authority := ask.Closes[0].Predecessor
	if err := session.Send(ctx, authority, closure, ask); err != nil {
		return nil, err
	}
	reply, err := session.Receive(ctx)
	if err != nil {
		return nil, err
	}
	i := session.Info()
	sent := record.NormalControl{Header: record.ControlHeader{Authority: authority, Closure: closure, Session: i.Session, Sender: me, Receiver: record.Launch{Node: i.Peer, Incarnation: i.Incarnation}}, Payload: ask}
	return reply.Payload, record.CheckStepReply(sent, reply)
}

// A held daemon answers the asks of a takeover session with the key, and only with it has it such a session. Who
// asks cannot be read here, as nobody listens as etcd: the reply says to wait and no more, and nothing is done.
func TestTakeoverSessionWithADaemon(t *testing.T) {
	s := newServeCluster(t)
	s.logs[0] = &syncBuffer{}
	opts := takeoverOptions()
	opts.timeout, opts.grants = time.Minute, nil // the real client for etcd
	serve, stop := runSolo(t, s, 0, opts, takeoverKeys(t, newEtcdPKI(t), closedEndpoint(t)))
	peer := newAsker(t, s, 1, uuidN(77)) // no authority and no pin names it
	session, err := openSession(t.Context(), t, peer, serve)
	if err != nil {
		t.Fatal(err)
	}
	node, err := fsapi.ParseUUID(s.configs[1].NodeID)
	if err != nil {
		t.Fatal(err)
	}
	me := record.Launch{Node: node, Incarnation: uuidN(77)}
	if i, id := session.Info(), serve.node.Identity(); i.Peer != id.Node || i.Incarnation != id.Incarnation {
		t.Fatalf("%+v", i)
	}
	for name := byte(1); name <= 2; name++ { // one session takes several
		reply, err := askOn(t.Context(), session, me, uuidN(3), stepAsk(serve, name))
		if said, ok := reply.(record.StepRefusal); err != nil || !ok || said.Name() != "NOT_YET(not-shown)" {
			t.Fatalf("%+v, %v", reply, err)
		}
	}
	if len(serve.node.BlockedAttempts()) != 0 || serve.node.Replication().Installed() {
		t.Fatal("the ask did something")
	}
	if err := stop(); err != nil {
		t.Fatal(err)
	}
	if said := s.logs[0].String(); strings.Count(said, "an ask is refused") != 1 || strings.Contains(said, "security:") {
		t.Fatal(said) // the same refusal once a minute
	}
}

// What the transport takes and no controller sends ends the session, and the daemon says so: here an ask that
// came again while the first one waits for etcd, which takes a connection and says nothing.
func TestTheDaemonEndsABadSession(t *testing.T) {
	etcd, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = etcd.Close() })
	s := newServeCluster(t)
	s.logs[0] = &syncBuffer{}
	opts := takeoverOptions()
	opts.timeout, opts.etcdTimeout, opts.grants = time.Minute, time.Minute, nil
	serve, stop := runSolo(t, s, 0, opts, takeoverKeys(t, newEtcdPKI(t), "https://"+etcd.Addr().String()))
	session, err := openSession(t.Context(), t, newAsker(t, s, 1, uuidN(77)), serve)
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := session.Send(t.Context(), record.Hash{1}, uuidN(3), stepAsk(serve, 1)); err != nil {
			t.Fatal(err)
		}
	}
	<-session.Done()
	s.serves[0] = serve
	s.await("the session is told", func() bool {
		return strings.Contains(s.logs[0].String(), "takeover session: participant: not a message of a controller")
	})
	if err := stop(); err != nil {
		t.Fatal(err)
	}
	if said := s.logs[0].String(); !strings.Contains(said, "reason=takeover-ask-refused peer="+s.configs[1].NodeID+" new=1 total=1") {
		t.Fatal(said)
	}
}

// Without the key nothing of all this is there: no session, nobody who waits for one, no log of refusals, no
// look at the emergency registry, and not a word about takeovers in the log.
func TestWithoutTheKeyNobodyReadsAsks(t *testing.T) {
	for _, on := range []bool{false, true} {
		s := newServeCluster(t)
		s.logs[0] = &syncBuffer{}
		f := gateFixture(t, s, 1)
		f.Enroll()
		takeover, policy := takeoverKeys(t, newEtcdPKI(t), closedEndpoint(t)), writePolicy(t, ew1Policy(), 0o600)
		opts := takeoverOptions()
		opts.assemble = func(_ Config, _ *vfs.OS, r *normalnode.ReplicationConfig) {
			if (r.Takeover != nil) != on {
				t.Errorf("key %v: %+v", on, r.Takeover)
			}
		}
		serve, stop := runSolo(t, s, 0, opts, func(c *Config) {
			takeover(c)
			emergencyControlKeys(policy, f.BindingFile)(c)
			c.AllOriginTakeover = on
		})
		s.serves[0] = serve
		waits := func() bool { return bytes.Contains(allGoroutines(), []byte("AcceptTakeover")) }
		if on {
			s.await("somebody waits for a session", waits)
		}
		_, err := openSession(t.Context(), t, newAsker(t, s, 1, uuidN(77)), serve)
		if (err == nil) != on || waits() != on || (serve.security != nil) != on {
			t.Fatalf("key %v: %v, waits %v, log %v", on, err, waits(), serve.security != nil)
		}
		if err := stop(); err != nil {
			t.Fatal(err)
		}
		if waits() {
			t.Fatal("somebody waits behind the end")
		}
		if said := s.logs[0].String(); !on && (strings.Contains(said, "takeover") || strings.Contains(said, "security")) {
			t.Fatal(said)
		}
	}
}

// stuckLog keeps whoever writes the line of a refusal until let is closed.
type stuckLog struct {
	slog.Handler
	inside, let chan struct{}
}

func (l stuckLog) Handle(ctx context.Context, r slog.Record) error {
	if strings.HasPrefix(r.Message, "takeover: an ask is refused") {
		l.inside <- struct{}{}
		<-l.let
	}
	return l.Handler.Handle(ctx, r)
}

// withKey is the configuration of daemon 0 of s with the key, as the daemon loads it.
func withKey(t *testing.T, s *serveCluster) Config {
	t.Helper()
	takeoverKeys(t, newEtcdPKI(t), closedEndpoint(t))(&s.configs[0])
	writeAllOrigin(t, configName(s.configs[0]), s.configs[0])
	c, err := loadConfig(t.Context(), configName(s.configs[0]))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// nothingClosed: the socket answers, the node is there, and so are the journals.
func nothingClosed(t *testing.T, s *serveCluster, serve *replicationServe) {
	t.Helper()
	if h := notInstalled(t, s.configs[0]); h == nil {
		t.Fatal("no status")
	}
	if _, err := serve.journal.Space(t.Context()); err != nil {
		t.Fatalf("the journals are closed: %v", err)
	}
}

// C85. The end comes while a session is served. Nothing is closed under it: the daemon waits for it and closes
// then, or if it does not come to its end, the process ends with everything as it is.
func TestTheEndWaitsForTheSessions(t *testing.T) {
	for _, comes := range []bool{true, false} {
		s := newServeCluster(t)
		opts := takeoverOptions()
		if comes {
			opts.timeout = time.Minute
		}
		c := withKey(t, s)
		log := stuckLog{slog.NewTextHandler(io.Discard, nil), make(chan struct{}, 1), make(chan struct{})}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		serve, err := startReplicationServe(ctx, c, slog.New(log), opts)
		if err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() { done <- serve.run(ctx) }()
		session, err := openSession(t.Context(), t, newAsker(t, s, 1, uuidN(77)), serve)
		if err != nil {
			t.Fatal(err)
		}
		if err := session.Send(t.Context(), record.Hash{1}, uuidN(3), stepAsk(serve, 1)); err != nil {
			t.Fatal(err)
		}
		<-log.inside
		cancel()
		<-session.Done() // the end has come to it
		if comes {
			select {
			case err := <-done:
				t.Fatalf("the end did not wait: %v", err)
			case <-time.After(200 * time.Millisecond):
			}
		} else if err := <-done; !errors.Is(err, errAsksHang) {
			t.Fatal(err)
		}
		nothingClosed(t, s, serve)
		close(log.let)
		if comes {
			err = <-done
		} else {
			err = serve.closeJournal(errors.Join(serve.admin.close(), serve.node.Close()))
		}
		if err != nil {
			t.Fatal(err)
		}
	}
}
