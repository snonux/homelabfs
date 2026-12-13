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

// Node names the five roles of one closure. A and B are the sequencer and
// the owner partner, C is a replica (in R); D and E are admitted origins
// outside R. A Rotation maps each role to the physical machine playing it.
type Node int

const (
	NodeA Node = iota // sequencer A, memory recipient for remote origins
	NodeB             // owner partner B, memory recipient for O = A
	NodeC             // origin O1, replica in R
	NodeD             // origin O2, outside R
	NodeE             // origin O3, outside R
	nodeCount
)

// nodeNames name the roles and, at the same index, the physical machines:
// at rotation 0 the machine named "A" plays role A.
var nodeNames = [nodeCount]string{"A", "B", "C", "D", "E"}

func (n Node) String() string { return nodeNames[n] }

// Rotation maps each role of one closure to the index of the physical
// machine of the host that plays it (SN02).
type Rotation [nodeCount]int

// Rotations is the number of distinct rotations of A, B and C over the
// three replica machines.
const Rotations = 3

// Rotate returns rotation k: A, B and C cycle over machines 0, 1 and 2 (so
// rotation k puts A on machine k); D and E stay on machines 3 and 4.
// Rotate(0) is the identity, the historical layout.
func Rotate(k int) Rotation {
	k = (k%Rotations + Rotations) % Rotations
	return Rotation{k, (k + 1) % Rotations, (k + 2) % Rotations, int(NodeD), int(NodeE)}
}

// hostMachine is one physical sim.Node and its current lifetime, shared by
// every closure of the host: a crash or restart hits all of them.
type hostMachine struct {
	name    string
	id      fsapi.UUID
	node    *sim.Node
	runtime *sim.Runtime
	down    bool
}

func (m *hostMachine) launch() record.Launch {
	return record.Launch{Node: m.runtime.Identity.Node, Incarnation: m.runtime.Identity.Incarnation}
}

func (m *hostMachine) identity() cluster.Identity { return m.runtime.Identity }

// machine is one closure's view of a physical machine: the shared lifetime
// and the closure's own normal-role authorizer for it.
type machine struct {
	*hostMachine
	auth *authz.Authorizer
}

// Host is the physical layer several closures share: one scheduler and
// network, five sim.Nodes with their crashable disks, and one bus whose
// seeded link choice interleaves every closure's traffic.
type Host struct {
	T        testing.TB
	Ctx      context.Context
	Seed     uint64
	sched    *sim.Scheduler
	network  *sim.Network
	registry *cluster.Registry
	machines [nodeCount]*hostMachine
	wire     *wire
	closures []*World
}

// World is one closure: the installed authority over the five roles, each
// played by a host machine, the closure's view of the shared bus and the
// external history.
type World struct {
	T         testing.TB
	Ctx       context.Context
	Seed      uint64
	host      *Host
	index     int
	Rotation  Rotation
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

// New builds and starts a world for one seed at rotation 0. The baseline is
// a root directory and one file "f" holding "abcd" (Replication-protocol.md
// trace 1).
func New(t testing.TB, seed uint64) *World {
	t.Helper()
	return NewRotated(t, seed, Rotate(0))
}

// NewRotated builds a one-closure world whose roles rot places on the
// host's machines.
func NewRotated(t testing.TB, seed uint64, rot Rotation) *World {
	t.Helper()
	return NewHost(t, seed).Closure(rot)
}

// NewHost starts the five machines and the shared bus of one seed.
func NewHost(t testing.TB, seed uint64) *Host {
	t.Helper()
	h := &Host{T: t, Ctx: t.Context(), Seed: seed}
	h.startMachines()
	h.wire = newWire(seed)
	return h
}

// Closure adds one closure to the host: its own volume, authority, roles
// placed by rot, A, B, origins and history. The first closure's identities
// are the historical single-world ones; later closures derive theirs under
// their own index. Every closure's machines are the host's.
func (h *Host) Closure(rot Rotation) *World {
	h.T.Helper()
	if !validRotation(rot) {
		h.T.Fatalf("simtest: rotation %v is not a permutation of the machines", rot)
	}
	w := &World{T: h.T, Ctx: h.Ctx, Seed: h.Seed, host: h, index: len(h.closures), Rotation: rot, O: map[Node]*OriginNode{}}
	w.volume = w.uuid("volume")
	for r := range nodeCount {
		w.machines[r] = &machine{hostMachine: h.machines[rot[r]]}
	}
	h.closures = append(h.closures, w)
	w.installAuthority()
	w.Bus = &Bus{w: w, wire: h.wire}
	w.History = newHistory(w)
	w.A = newSequencer(w)
	w.B = newPartner(w)
	for _, n := range []Node{NodeC, NodeD, NodeE} {
		w.O[n] = newOriginNode(w, n)
	}
	return w
}

func validRotation(rot Rotation) bool {
	var seen [nodeCount]bool
	for _, i := range rot {
		if i < 0 || i >= int(nodeCount) || seen[i] {
			return false
		}
		seen[i] = true
	}
	return true
}

// Launch returns the current lifetime of physical machine i.
func (h *Host) Launch(i int) record.Launch { return h.machines[i].launch() }

// Closures returns the host's closures in creation order.
func (h *Host) Closures() []*World { return slices.Clone(h.closures) }

func (w *World) fatal(format string, args ...any) {
	w.T.Helper()
	w.T.Fatalf(format, args...)
}

func (h *Host) startMachines() {
	var err error
	if h.sched, err = sim.NewScheduler(sim.Limits{Steps: 100000, Pending: 256, Bytes: 4 << 20}); err != nil {
		h.T.Fatalf("scheduler: %v", err)
	}
	if h.network, err = sim.NewNetwork(h.sched, h.Seed); err != nil {
		h.T.Fatalf("network: %v", err)
	}
	cfg := cluster.Config{Cluster: sim.UUID(h.Seed, "cluster"), Revision: 1}
	for i := range nodeCount {
		cfg.Nodes = append(cfg.Nodes, cluster.Node{ID: sim.UUID(h.Seed, "node/"+nodeNames[i]), Admission: cluster.Admitted, Addresses: []netip.Addr{netip.AddrFrom4([4]byte{192, 0, 2, byte(i + 1)})}})
	}
	if h.registry, err = cluster.New(cfg); err != nil {
		h.T.Fatalf("registry: %v", err)
	}
	for i, member := range cfg.Nodes {
		h.machines[i] = h.startMachine(nodeNames[i], member)
	}
}

func (h *Host) startMachine(name string, member cluster.Node) *hostMachine {
	m := &hostMachine{name: name, id: member.ID}
	factory := func(_ context.Context, r *sim.Runtime) (io.Closer, error) { m.runtime = r; return nopCloser{}, nil }
	var err error
	m.node, err = sim.NewNode(sim.NodeConfig{Seed: h.Seed, Registry: h.registry, Node: member.ID, Address: netip.AddrPortFrom(member.Addresses[0], 10000),
		Network: h.network, Scheduler: h.sched, Factory: factory, Authorizer: denyTransport{}})
	if err != nil {
		h.T.Fatalf("node %s: %v", m.name, err)
	}
	if err := m.node.Restart(h.Ctx); err != nil {
		h.T.Fatalf("start %s: %v", m.name, err)
	}
	h.T.Cleanup(func() {
		if !m.down {
			_ = m.node.Close()
		}
	})
	return m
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
	w.Authority = record.NormalAuthority{Cluster: w.host.registry.Cluster(), Registry: w.uuid("registry"), RegistryRevision: 1, RecoveryGeneration: w.uuid("recovery"),
		Closure: w.uuid("closure"), ManifestVersion: 1, Admitted: ids,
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
	return w.uuid(fmt.Sprintf("session/%s/%s/%s/%s", la.Node, la.Incarnation, lb.Node, lb.Incarnation))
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
		Origin: w.machines[n].id, Journal: w.uuid("journal/" + w.machines[n].name)}
}

func (w *World) position() fsapi.Position {
	return fsapi.Position{Volume: w.volume, Generation: w.uuid("generation"), Configuration: w.uuid("configuration"), Epoch: 1}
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
