package delivery_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/replication/authz"
	"git.buetow.org/homelabfs/internal/replication/delivery"
	"git.buetow.org/homelabfs/internal/replication/receiver"
	"git.buetow.org/homelabfs/internal/sim"
	"git.buetow.org/homelabfs/internal/storage"
	"git.buetow.org/homelabfs/internal/transport"
	"git.buetow.org/homelabfs/internal/vfs"
)

// This file runs the sender over the real transport.Endpoint, the R03 normal
// authorizer and the R15 receiver inside internal/sim. Every packet is a named
// scheduler step taken by the scenario; nothing runs on its own. The wire
// carries DATA (one exact original frame, Bulk) from the sender and PROGRESS
// (the receiver's exact durable checkpoint frame, Control) back. A "need" is
// the receiver pushing PROGRESS for a stream (Replication-protocol.md D5). The
// transport 1.0 kind set has a NEED kind, but the normal 3.0 seam does not
// carry it: authz refuses every kind outside NormalControl, Data, Accepted,
// Progress and StatusReply. So the fixture triggers that push on the replica
// side.

const simSeed = 16

// swapAuth lets a sim.Node keep one transport.Authorizer across restarts while
// each lifetime gets a fresh authz.Authorizer bound to its own incarnation.
type swapAuth struct {
	mu sync.Mutex
	a  *authz.Authorizer
}

func (s *swapAuth) get() *authz.Authorizer  { s.mu.Lock(); defer s.mu.Unlock(); return s.a }
func (s *swapAuth) set(a *authz.Authorizer) { s.mu.Lock(); s.a = a; s.mu.Unlock() }

func (s *swapAuth) Check(id cluster.Identity, f transport.Frame, d transport.Direction) error {
	if a := s.get(); a != nil {
		return a.Check(id, f, d)
	}
	return errors.New("no authorizer")
}

func (s *swapAuth) Advertise() ([]byte, error) { return s.get().Advertise() }

func (s *swapAuth) Negotiate(peer cluster.Identity, session fsapi.UUID, d []byte) error {
	return s.get().Negotiate(peer, session, d)
}

type actor struct {
	name    string
	id      record.UUID
	addr    netip.AddrPort
	node    *sim.Node
	auth    *swapAuth
	gen     int
	running bool
	rt      *sim.Runtime
	disk    storage.Filesystem
	rcv     *receiver.Receiver
	clock   time.Time
}

func (a *actor) launch() record.Launch {
	return record.Launch{Node: a.id, Incarnation: sim.UUID(simSeed, fmt.Sprintf("%s/incarnation/%d", a.id, a.gen))}
}

type simCluster struct {
	t         *testing.T
	ctx       context.Context
	sched     *sim.Scheduler
	net       *sim.Network
	reg       *cluster.Registry
	actors    map[string]*actor
	authority record.NormalAuthority
	conns     uint64 // mirrors the network's controlled connection IDs
	// cut partitions O<->C right before the cut-th DATA to C (0: never);
	// cutActive is set while that partition is in force.
	cut, toC  int
	cutActive bool
}

func simVolume() record.NormalVolume {
	return record.NormalVolume{Volume: sim.UUID(simSeed, "volume"), Generation: sim.UUID(simSeed, "generation"), Configuration: sim.UUID(simSeed, "configuration"), Epoch: 1}
}

func (c *simCluster) stream(a *actor) record.OriginStream {
	v := simVolume()
	return record.OriginStream{Cluster: c.reg.Cluster(), Volume: v.Volume, Generation: v.Generation, Configuration: v.Configuration, Epoch: v.Epoch, Origin: a.id, Journal: sim.UUID(simSeed, "journal/"+a.name)}
}

func newSimCluster(t *testing.T) *simCluster {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	t.Cleanup(cancel)
	sched, err := sim.NewScheduler(sim.Limits{Steps: 200000, Pending: 4096, Bytes: 32 << 20})
	if err != nil {
		t.Fatal(err)
	}
	network, err := sim.NewNetwork(sched, simSeed)
	if err != nil {
		t.Fatal(err)
	}
	c := &simCluster{t: t, ctx: ctx, sched: sched, net: network, actors: map[string]*actor{}}
	cfg := cluster.Config{Cluster: sim.UUID(simSeed, "cluster"), Revision: 1}
	for i, name := range []string{"A", "B", "C", "O"} {
		a := &actor{name: name, id: sim.UUID(simSeed, "node/"+name), addr: netip.AddrPortFrom(netip.AddrFrom4([4]byte{192, 0, 2, byte(i + 1)}), 10000), auth: &swapAuth{}, clock: time.Unix(1000, 0)}
		c.actors[name] = a
		cfg.Nodes = append(cfg.Nodes, cluster.Node{ID: a.id, Admission: cluster.Admitted, Addresses: []netip.Addr{a.addr.Addr()}})
	}
	if c.reg, err = cluster.New(cfg); err != nil {
		t.Fatal(err)
	}
	for _, a := range c.actors {
		a.node, err = sim.NewNode(sim.NodeConfig{Seed: simSeed, Registry: c.reg, Node: a.id, Address: a.addr, Network: network, Scheduler: sched, Authorizer: a.auth})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = a.node.Close() })
	}
	c.authority = c.buildAuthority()
	return c
}

func sortedIDs(ids ...record.UUID) []record.UUID {
	slices.SortFunc(ids, func(a, b record.UUID) int { return bytes.Compare(a[:], b[:]) })
	return ids
}

// buildAuthority: A sequences, B is the owner partner, R = {A, B, C} and the
// outside origin O is admitted to S but holds no replica.
func (c *simCluster) buildAuthority() record.NormalAuthority {
	a, b, cc, o := c.actors["A"], c.actors["B"], c.actors["C"], c.actors["O"]
	v := simVolume()
	v.Replicas = sortedIDs(a.id, b.id, cc.id)
	a.gen, b.gen = 1, 1 // A and B are bound by the authority to lifetime 1
	return record.NormalAuthority{
		Cluster: c.reg.Cluster(), Registry: sim.UUID(simSeed, "registry"), RegistryRevision: 1,
		RecoveryGeneration: sim.UUID(simSeed, "recovery"), Closure: sim.UUID(simSeed, "closure"), ManifestVersion: 1,
		Admitted: sortedIDs(a.id, b.id, cc.id, o.id), Volumes: []record.NormalVolume{v},
		Sequencer: a.launch(), OwnerPartner: b.launch(), FenceLineage: []record.Hash{sha256.Sum256([]byte("fence"))},
	}
}

// boundByAuthority reports whether a node's lifetime comes from the authority.
func (c *simCluster) boundByAuthority(a *actor) bool {
	return a.id == c.authority.Sequencer.Node || a.id == c.authority.OwnerPartner.Node
}

// start brings up a's next lifetime: a fresh authorizer for the new
// incarnation, the explicit expectation install on every running peer
// (authorizer and Endpoint), and for replicas a receiver re-derived from disk.
func (c *simCluster) start(a *actor) {
	c.t.Helper()
	if !c.boundByAuthority(a) || a.gen == 0 {
		a.gen++
	}
	if c.boundByAuthority(a) && a.gen != 1 {
		c.t.Fatal("restarting A or B needs an authority transition")
	}
	auth, err := authz.New(a.launch())
	if err != nil {
		c.t.Fatal(err)
	}
	if err := auth.Install(c.authority); err != nil {
		c.t.Fatal(err)
	}
	for _, p := range c.actors {
		if p != a && p.running && !c.boundByAuthority(p) {
			must(c.t, auth.ExpectIncarnation(p.launch()))
		}
	}
	a.auth.set(auth)
	must(c.t, a.node.Restart(c.ctx))
	must(c.t, a.node.Call(c.ctx, "capture lifetime", func(_ context.Context, rt *sim.Runtime) error {
		a.rt = rt
		var err error
		a.disk, err = rt.Disk("journal")
		return err
	}))
	a.running = true
	for _, p := range c.actors {
		if p == a || !p.running {
			continue
		}
		if !c.boundByAuthority(a) {
			must(c.t, p.auth.get().ExpectIncarnation(a.launch()))
		}
		must(c.t, p.rt.Endpoint.ExpectIncarnation(a.id, a.launch().Incarnation))
	}
	if slices.Contains(c.authority.Volumes[0].Replicas, a.id) {
		c.openReceiver(a)
	}
}

func (c *simCluster) crash(a *actor) {
	c.t.Helper()
	must(c.t, a.node.Crash())
	a.running, a.rt, a.disk, a.rcv = false, nil, nil, nil
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func (c *simCluster) openReceiver(a *actor) {
	c.t.Helper()
	own := c.stream(a)
	mkdirs(c.t, a.disk, segment.OriginDirectory(own))
	src := openSource(c.t, a.disk, own)
	rcv, err := receiver.Open(c.ctx, receiver.Config{
		Backend: a.disk, Self: a.launch(), Authority: c.authority, Volume: simVolume().Volume,
		Own: src, OwnStream: own, Interval: time.Second,
		Now: func() time.Time { a.clock = a.clock.Add(time.Hour); return a.clock },
	})
	if err != nil {
		c.t.Fatal(err)
	}
	a.rcv = rcv
}

func (c *simCluster) partition(on bool) {
	c.t.Helper()
	link := sim.Link{Retry: time.Millisecond, Attempts: 100}
	if on {
		link = sim.Link{Partition: true, Retry: time.Millisecond, Attempts: 1}
	}
	o, r := c.actors["O"].addr.Addr(), c.actors["C"].addr.Addr()
	must(c.t, c.net.SetLink(o, r, link))
	must(c.t, c.net.SetLink(r, o, link))
}

func (c *simCluster) partitioned(from, to *actor) bool {
	return (from.name == "O" && to.name == "C" || from.name == "C" && to.name == "O") && c.cutActive
}

// simPeer is one negotiated, READY normal session from O to a replica.
type simPeer struct {
	c                *simCluster
	from, to         *actor
	ctrlFrom, ctrlTo *transport.Conn
	bulkFrom, bulkTo *transport.Conn
	ctrlID, bulkID   uint64
	ctrlWrites       [2]uint64
	bulkWrites       [2]uint64
	session          fsapi.UUID
	broken           bool
	corr             uint64
}

// step delivers one named packet of the scenario.
func (c *simCluster) step(conn uint64, side int, n uint64) {
	c.t.Helper()
	must(c.t, c.sched.Step(c.ctx, fmt.Sprintf("conn/%d/%d/write/%d", conn, side, n)))
}

type dialed struct {
	conn *transport.Conn
	err  error
}

// dial runs one real handshake with explicit packet steps. Across a partition
// the dialer's first HELLO is dropped and Dial fails.
func (c *simCluster) dial(from, to *actor, class transport.Class) (*transport.Conn, *transport.Conn, uint64, error) {
	c.t.Helper()
	c.conns++
	id := c.conns
	result := make(chan dialed, 1)
	go func() {
		conn, err := from.rt.Endpoint.Dial(c.ctx, to.id, to.addr, class)
		result <- dialed{conn, err}
	}()
	if c.partitioned(from, to) {
		c.step(id, 0, 1)
		if d := <-result; d.err == nil {
			c.t.Fatal("dial across a partition succeeded")
		}
		return nil, nil, id, errors.New("partitioned")
	}
	for _, k := range []struct {
		side int
		n    uint64
	}{{0, 1}, {1, 1}, {1, 2}, {0, 2}, {1, 3}} {
		c.step(id, k.side, k.n)
	}
	d := <-result
	if d.err != nil {
		c.t.Fatal(d.err)
	}
	accepted, err := to.rt.Endpoint.Accept(c.ctx)
	if err != nil {
		c.t.Fatal(err)
	}
	return d.conn, accepted, id, nil
}

// connect opens Control and Bulk, negotiates HFSNCAP on both Endpoints and
// declares both manifests READY, as the R11 session wiring will.
func (c *simCluster) connect(from, to *actor) (*simPeer, error) {
	p := &simPeer{c: c, from: from, to: to, ctrlWrites: [2]uint64{2, 3}, bulkWrites: [2]uint64{2, 3}}
	var err error
	if p.ctrlFrom, p.ctrlTo, p.ctrlID, err = c.dial(from, to, transport.Control); err != nil {
		return nil, err
	}
	if p.bulkFrom, p.bulkTo, p.bulkID, err = c.dial(from, to, transport.Bulk); err != nil {
		return nil, err
	}
	p.session = p.ctrlFrom.Info().Session
	for _, side := range []struct {
		local, peer *actor
		conn        *transport.Conn
	}{{from, to, p.ctrlFrom}, {to, from, p.ctrlTo}} {
		d, err := side.peer.rt.Endpoint.AdvertiseNormal()
		must(c.t, err)
		must(c.t, side.local.rt.Endpoint.NegotiateNormal(side.conn, d))
		a := side.local.auth.get()
		must(c.t, a.Declare(p.session, a.Permitted(side.local.launch()), a.Permitted(side.peer.launch())))
		must(c.t, a.MarkReady(p.session))
	}
	return p, nil
}

// send queues one message and delivers its single write packet.
func (p *simPeer) send(conn *transport.Conn, id uint64, writes *[2]uint64, side int, kind transport.Kind, body []byte) error {
	p.corr++
	sent := make(chan error, 1)
	go func() {
		sent <- conn.Send(p.c.ctx, kind, p.session, sim.UUID(simSeed, fmt.Sprintf("corr/%d/%d", id, p.corr)), body)
	}()
	writes[side]++
	p.c.step(id, side, writes[side])
	return <-sent
}

// push sends the replica's latest durable checkpoint for s as PROGRESS.
func (p *simPeer) push(s record.OriginStream) (delivery.Progress, error) {
	r := p.to.rcv
	if _, err := r.Need(p.c.ctx, s); err != nil {
		return delivery.Progress{}, err
	}
	must(p.c.t, r.Flush(p.c.ctx))
	need, err := r.Need(p.c.ctx, s)
	must(p.c.t, err)
	if err := p.send(p.ctrlTo, p.ctrlID, &p.ctrlWrites, 1, transport.Progress, need.Checkpoint); err != nil {
		return delivery.Progress{}, p.fail(err)
	}
	f, err := p.ctrlFrom.Receive(p.c.ctx)
	if err != nil {
		return delivery.Progress{}, p.fail(err)
	}
	return delivery.Progress{Checkpoint: f.Body}, nil
}

func (p *simPeer) fail(err error) error { p.broken = true; return err }

func (p *simPeer) Deliver(_ context.Context, frame []byte) (delivery.Progress, error) {
	if p.broken {
		return delivery.Progress{}, errors.New("session closed")
	}
	if p.to.name == "C" {
		p.c.toC++
		if p.c.toC == p.c.cut {
			p.c.cutActive = true
			p.c.partition(true)
		}
	}
	if err := p.send(p.bulkFrom, p.bulkID, &p.bulkWrites, 0, transport.Data, frame); err != nil {
		return delivery.Progress{}, p.fail(err)
	}
	f, err := p.bulkTo.Receive(p.c.ctx)
	if err != nil {
		return delivery.Progress{}, p.fail(err)
	}
	rep, err := p.to.rcv.Ingest(p.c.ctx, f.Source, f.Body)
	if err != nil {
		return delivery.Progress{}, p.fail(err)
	}
	return p.push(rep.Stream)
}

func (p *simPeer) Need(_ context.Context, s record.OriginStream) (delivery.Progress, error) {
	if p.broken {
		return delivery.Progress{}, errors.New("session closed")
	}
	return p.push(s)
}

func (p *simPeer) Close() error {
	p.broken = true
	for _, side := range []struct {
		a    *actor
		conn *transport.Conn
	}{{p.from, p.ctrlFrom}, {p.to, p.ctrlTo}} {
		if side.a.running {
			_ = side.conn.Close()
			side.a.auth.get().Drop(p.session)
		}
	}
	return nil
}

// sender builds a fresh O sender over O's durable stream: nothing but the
// journal and what the replicas report.
func (c *simCluster) sender(o *actor) (*delivery.Sender, *segment.OriginSource) {
	c.t.Helper()
	src := openSource(c.t, o.disk, c.stream(o))
	var replicas []record.Launch
	for _, n := range []string{"A", "B", "C"} {
		replicas = append(replicas, c.actors[n].launch())
	}
	s, err := delivery.NewSender(delivery.SenderConfig{
		Self: o.launch(), Volume: simVolume().Volume, Replicas: replicas,
		Held: []delivery.Held{{Stream: c.stream(o), Source: src}},
		Dial: func(_ context.Context, l record.Launch) (delivery.Peer, error) {
			for _, a := range c.actors {
				if a.id == l.Node && a.running && a.launch() == l {
					return c.connect(o, a)
				}
			}
			return nil, errors.New("replica lifetime not running")
		},
		Credits: catchUpBudget(c.t),
	})
	if err != nil {
		c.t.Fatal(err)
	}
	return s, src
}

// copyFrames reads a replica's verified replica-v3/ copy of s.
func (c *simCluster) copyFrames(a *actor, s record.OriginStream) [][]byte {
	c.t.Helper()
	src, err := segment.OpenRollingOriginSource(c.ctx, copyBackend{a.disk}, s, segment.OriginLimits{})
	must(c.t, err)
	cur, err := src.Cursor(c.ctx, nil)
	must(c.t, err)
	var out [][]byte
	for {
		b, _, err := cur.Next(c.ctx)
		if errors.Is(err, io.EOF) {
			return out
		}
		must(c.t, err)
		out = append(out, b)
	}
}

// copyBackend opens the replica-v3/ tree with the origin-v3/ path layout.
type copyBackend struct{ segment.Backend }

func (b copyBackend) rewrite(n string) string {
	if n == "origin-v3" || strings.HasPrefix(n, "origin-v3/") {
		return "replica-v3" + strings.TrimPrefix(n, "origin-v3")
	}
	return n
}

func (b copyBackend) Open(ctx context.Context, n string, flag int, perm fs.FileMode) (vfs.File, error) {
	return b.Backend.Open(ctx, b.rewrite(n), flag, perm)
}
func (b copyBackend) Stat(ctx context.Context, n string) (vfs.Info, error) {
	return b.Backend.Stat(ctx, b.rewrite(n))
}
func (b copyBackend) OpenDir(ctx context.Context, n string) (vfs.Dir, error) {
	return b.Backend.OpenDir(ctx, b.rewrite(n))
}
func (b copyBackend) SyncDir(ctx context.Context, n string) error {
	return b.Backend.SyncDir(ctx, b.rewrite(n))
}

// TestSimPartitionRestartConverges is the R16 acceptance scenario: the replica
// C is partitioned from the outside origin O in the middle of a catch-up, O
// keeps writing, then both O (the sender) and C crash and restart under new
// incarnations. The restarted sender holds no queue: it recomputes from O's
// journal and the replicas' checkpoints, and the run ends with every O frame
// byte-exact in every replica copy and the lag vector at zero.
func TestSimPartitionRestartConverges(t *testing.T) {
	c := newSimCluster(t)
	for _, n := range []string{"A", "B", "C", "O"} {
		c.start(c.actors[n])
	}
	o, r := c.actors["O"], c.actors["C"]
	mkdirs(t, o.disk, segment.OriginDirectory(c.stream(o)))
	s, src := c.sender(o)
	log := &originLog{t: t, stream: c.stream(o), launch: o.launch(), src: src}
	c.partitionMidStream(s, log)

	// Crash the sender and the replica, heal, restart both.
	must(t, s.Close())
	c.crash(o)
	c.crash(r)
	c.cutActive = false
	c.partition(false)
	c.start(r)
	c.start(o)
	s, _ = c.sender(o)
	var rep delivery.PassReport
	for i := 0; i < 4 && !rep.Converged(); i++ {
		rep = pass(t, s)
	}
	if !rep.Converged() || len(rep.Obligations) != 0 || len(rep.Lag) != 3 {
		t.Fatalf("not converged after restart: obligations %+v lag %+v", rep.Obligations, rep.Lag)
	}
	assertSimLag(t, rep, map[string]uint64{"A": 10, "B": 10, "C": 10}, c, 10)
	if l := lagOf(t, rep, r.id); l.Replica != r.launch() || l.Holder != r.launch() {
		t.Fatalf("C discharged by another lifetime: %+v", l)
	}
	c.assertCopies(o, log.frames)
}

// partitionMidStream cuts C off on the 4th DATA of the first catch-up, then
// lets O write more while every pass fails to reach C.
func (c *simCluster) partitionMidStream(s *delivery.Sender, log *originLog) {
	t := c.t
	t.Helper()
	r := c.actors["C"]
	log.append(6)
	c.cut = 4
	rep := pass(t, s)
	if !slices.Contains(rep.Disconnected, r.launch()) {
		t.Fatalf("partition not observed: %+v", rep.Disconnected)
	}
	assertSimLag(t, rep, map[string]uint64{"A": 6, "B": 6, "C": 3}, c, 6)
	log.append(4)
	rep = pass(t, s)
	if !slices.Contains(rep.Disconnected, r.launch()) {
		t.Fatalf("dial across the partition reported success: %+v", rep)
	}
	assertSimLag(t, rep, map[string]uint64{"A": 10, "B": 10, "C": 3}, c, 10)
}

// assertCopies checks every replica's verified copy of o's stream holds
// exactly the creator's frames.
func (c *simCluster) assertCopies(o *actor, frames [][]byte) {
	c.t.Helper()
	for _, n := range []string{"A", "B", "C"} {
		got := c.copyFrames(c.actors[n], c.stream(o))
		if len(got) != len(frames) {
			c.t.Fatalf("%s copy holds %d frames, want %d", n, len(got), len(frames))
		}
		for i := range got {
			if !bytes.Equal(got[i], frames[i]) {
				c.t.Fatalf("%s copy frame %d differs from O's bytes", n, i+1)
			}
		}
	}
}

// assertSimLag checks each replica's discharged prefix; a replica at the owed
// tail must be CURRENT with zero frames and bytes behind, any other BEHIND.
func assertSimLag(t *testing.T, rep delivery.PassReport, through map[string]uint64, c *simCluster, tail uint64) {
	t.Helper()
	for name, want := range through {
		l := lagOf(t, rep, c.actors[name].id)
		if l.OwedTail != tail || l.Through != want {
			t.Fatalf("%s lag %+v, want through %d of %d", name, l, want, tail)
		}
		zero := l.State == delivery.StateCurrent && l.FramesBehind == 0 && l.BytesBehind == 0
		if (want == tail) != zero || (want != tail && l.State != delivery.StateBehind) {
			t.Fatalf("%s lag state %+v", name, l)
		}
	}
}
