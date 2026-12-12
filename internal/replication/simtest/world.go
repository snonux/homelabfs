package simtest

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"net/netip"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/authz"
	"git.buetow.org/homelabfs/internal/sim"
	"git.buetow.org/homelabfs/internal/transport"
)

// Node indexes the five machines of one world. C is a replica (in R); D and
// E are admitted origins outside R.
type Node int

const (
	NodeA Node = iota // sequencer A, memory recipient for remote origins
	NodeB             // owner partner B, memory recipient for O = A
	NodeC             // origin O1, replica in R
	NodeD             // origin O2, outside R
	NodeE             // origin O3, outside R
	nodeCount
)

var nodeNames = [nodeCount]string{"A", "B", "C", "D", "E"}

func (n Node) String() string { return nodeNames[n] }

// machine is one sim.Node and its current lifetime.
type machine struct {
	name    string
	id      fsapi.UUID
	node    *sim.Node
	runtime *sim.Runtime
	auth    *authz.Authorizer
	down    bool
}

func (m *machine) launch() record.Launch {
	return record.Launch{Node: m.runtime.Identity.Node, Incarnation: m.runtime.Identity.Incarnation}
}

func (m *machine) identity() cluster.Identity { return m.runtime.Identity }

// World is one closure: five machines, the installed authority, the bus and
// the external history.
type World struct {
	T         testing.TB
	Ctx       context.Context
	Seed      uint64
	sched     *sim.Scheduler
	network   *sim.Network
	registry  *cluster.Registry
	machines  [nodeCount]*machine
	Authority record.NormalAuthority
	hash      record.Hash
	volume    fsapi.UUID
	A         *Sequencer
	B         *Partner
	O         map[Node]*OriginNode
	Bus       *Bus
	History   *History
}

// New builds and starts a world for one seed. The baseline is a root
// directory and one file "f" holding "abcd" (Replication-protocol.md trace 1).
func New(t testing.TB, seed uint64) *World {
	t.Helper()
	w := &World{T: t, Ctx: t.Context(), Seed: seed, volume: sim.UUID(seed, "volume"), O: map[Node]*OriginNode{}}
	w.startMachines()
	w.installAuthority()
	w.Bus = newBus(w)
	w.History = newHistory(w)
	w.A = newSequencer(w)
	w.B = newPartner(w)
	for _, n := range []Node{NodeC, NodeD, NodeE} {
		w.O[n] = newOriginNode(w, n)
	}
	return w
}

func (w *World) fatal(format string, args ...any) {
	w.T.Helper()
	w.T.Fatalf(format, args...)
}

func (w *World) startMachines() {
	var err error
	if w.sched, err = sim.NewScheduler(sim.Limits{Steps: 100000, Pending: 256, Bytes: 4 << 20}); err != nil {
		w.fatal("scheduler: %v", err)
	}
	if w.network, err = sim.NewNetwork(w.sched, w.Seed); err != nil {
		w.fatal("network: %v", err)
	}
	cfg := cluster.Config{Cluster: sim.UUID(w.Seed, "cluster"), Revision: 1}
	for i := range nodeCount {
		cfg.Nodes = append(cfg.Nodes, cluster.Node{ID: sim.UUID(w.Seed, "node/"+nodeNames[i]), Admission: cluster.Admitted, Addresses: []netip.Addr{netip.AddrFrom4([4]byte{192, 0, 2, byte(i + 1)})}})
	}
	if w.registry, err = cluster.New(cfg); err != nil {
		w.fatal("registry: %v", err)
	}
	for i, member := range cfg.Nodes {
		m := &machine{name: nodeNames[i], id: member.ID}
		factory := func(_ context.Context, r *sim.Runtime) (io.Closer, error) { m.runtime = r; return nopCloser{}, nil }
		m.node, err = sim.NewNode(sim.NodeConfig{Seed: w.Seed, Registry: w.registry, Node: member.ID, Address: netip.AddrPortFrom(member.Addresses[0], 10000),
			Network: w.network, Scheduler: w.sched, Factory: factory, Authorizer: denyTransport{}})
		if err != nil {
			w.fatal("node %s: %v", m.name, err)
		}
		if err := m.node.Restart(w.Ctx); err != nil {
			w.fatal("start %s: %v", m.name, err)
		}
		w.machines[i] = m
		w.T.Cleanup(func() {
			if !m.down {
				_ = m.node.Close()
			}
		})
	}
}

// installAuthority builds the installed NormalAuthority from the live
// incarnations of A and B and installs it in every machine's authorizer.
func (w *World) installAuthority() {
	ids := make([]fsapi.UUID, nodeCount)
	for i, m := range w.machines {
		ids[i] = m.id
	}
	replicas := sortedIDs(ids[:NodeD])
	ids = sortedIDs(ids)
	w.Authority = record.NormalAuthority{Cluster: w.registry.Cluster(), Registry: sim.UUID(w.Seed, "registry"), RegistryRevision: 1, RecoveryGeneration: sim.UUID(w.Seed, "recovery"),
		Closure: sim.UUID(w.Seed, "closure"), ManifestVersion: 1, Admitted: ids,
		Volumes:   []record.NormalVolume{{Volume: w.volume, Generation: w.position().Generation, Configuration: w.position().Configuration, Epoch: 1, Replicas: replicas}},
		Sequencer: w.machines[NodeA].launch(), OwnerPartner: w.machines[NodeB].launch(), FenceLineage: []record.Hash{sha256.Sum256([]byte("simtest exclusion"))}}
	var err error
	if w.hash, err = record.NormalAuthorityHash(w.Authority); err != nil {
		w.fatal("authority: %v", err)
	}
	for i := range nodeCount {
		w.authorize(Node(i))
	}
	for i := range nodeCount {
		for j := i + 1; j < nodeCount; j++ {
			w.connect(Node(i), Node(j))
		}
	}
}

// authorize installs a fresh authorizer for a machine's current lifetime and
// the expected incarnations of every other live origin (R11 node wiring).
func (w *World) authorize(n Node) {
	m := w.machines[n]
	var err error
	if m.auth, err = authz.New(m.launch()); err != nil {
		w.fatal("authz %s: %v", m.name, err)
	}
	if err := m.auth.Install(w.Authority); err != nil {
		w.fatal("install %s: %v", m.name, err)
	}
	for _, o := range []Node{NodeC, NodeD, NodeE} {
		if o != n && !w.machines[o].down {
			if err := m.auth.ExpectIncarnation(w.machines[o].launch()); err != nil {
				w.fatal("expect %s at %s: %v", w.machines[o].name, m.name, err)
			}
		}
	}
}

// Session names the (single, symmetric) session between two lifetimes.
func (w *World) Session(a, b Node) fsapi.UUID {
	if a > b {
		a, b = b, a
	}
	la, lb := w.machines[a].launch(), w.machines[b].launch()
	return sim.UUID(w.Seed, fmt.Sprintf("session/%s/%s/%s/%s", la.Node, la.Incarnation, lb.Node, lb.Incarnation))
}

// connect negotiates, declares and readies the session between two live
// lifetimes on both authorizers.
func (w *World) connect(a, b Node) {
	session := w.Session(a, b)
	for _, pair := range [][2]Node{{a, b}, {b, a}} {
		local, peer := w.machines[pair[0]], w.machines[pair[1]]
		descriptor, err := peer.auth.Advertise()
		if err != nil {
			w.fatal("advertise: %v", err)
		}
		if err := local.auth.Negotiate(peer.identity(), session, descriptor); err != nil {
			w.fatal("negotiate %s->%s: %v", local.name, peer.name, err)
		}
		if err := local.auth.Declare(session, local.auth.Permitted(local.launch()), local.auth.Permitted(peer.launch())); err != nil {
			w.fatal("declare %s->%s: %v", local.name, peer.name, err)
		}
		if err := local.auth.MarkReady(session); err != nil {
			w.fatal("ready %s->%s: %v", local.name, peer.name, err)
		}
	}
}

// Launch returns a machine's current lifetime.
func (w *World) Launch(n Node) record.Launch { return w.machines[n].launch() }

// Stream returns the origin stream of a node for the closure's volume
// history. A node keeps one journal identity across restarts here; restart
// reconciliation (R19) decides that for real nodes.
func (w *World) Stream(n Node) record.OriginStream {
	p := w.position()
	return record.OriginStream{Cluster: w.Authority.Cluster, Volume: w.volume, Generation: p.Generation, Configuration: p.Configuration, Epoch: 1,
		Origin: w.machines[n].id, Journal: sim.UUID(w.Seed, "journal/"+nodeNames[n])}
}

func (w *World) position() fsapi.Position {
	return fsapi.Position{Volume: w.volume, Generation: sim.UUID(w.Seed, "generation"), Configuration: sim.UUID(w.Seed, "configuration"), Epoch: 1}
}

func (w *World) node(l record.Launch) (Node, bool) {
	for i, m := range w.machines {
		if !m.down && m.launch() == l {
			return Node(i), true
		}
	}
	return 0, false
}

// sortedIDs returns a sorted copy: authority sets are canonical sorted sets.
func sortedIDs(ids []fsapi.UUID) []fsapi.UUID {
	out := slices.Clone(ids)
	slices.SortFunc(out, func(a, b fsapi.UUID) int { return bytes.Compare(a[:], b[:]) })
	return out
}

type nopCloser struct{}

func (nopCloser) Close() error { return nil }

// denyTransport keeps the sim endpoints closed: the harness bus, not the
// socket transport, carries normal traffic (no wire schema exists yet).
type denyTransport struct{}

func (denyTransport) Check(cluster.Identity, transport.Frame, transport.Direction) error {
	return fmt.Errorf("simtest: socket transport unused")
}
