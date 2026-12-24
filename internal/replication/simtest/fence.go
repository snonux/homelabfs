package simtest

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"time"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/fence"
	takeover "git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/recovery/promise"
	"git.buetow.org/homelabfs/internal/recovery/transition"
	"git.buetow.org/homelabfs/internal/replication/authz"
	"git.buetow.org/homelabfs/internal/sim"
	"git.buetow.org/homelabfs/internal/vfs"
)

// RC08 harness: the takeover fault scenarios F01, F02 and F04
// (Simulation.md "Takeover fault scenarios F01, F02, F04 (RC01)") on top of
// one R09 world. Real parts: the RC07 promise store of every node on its own
// crashable control-root disk, floor-armed authorizers (authz
// SetPromiseFloor), the coord memory backend with its quorum fault, and the
// fence package's Participant, Closer and ServingGate.
//
// Glue the harness supplies, because the pieces do not exist yet:
//
//   - LEADER_LOST is a retryable fault on this harness's grant reader, not a
//     state of coord.Memory (whose files belong to other tasks); watches stay
//     open through it, as an etcd client's do across a leader change;
//   - the fence broker and its stop are simulated: Stop crashes the machine
//     and its control-root disk and issues an attestation that the harness
//     verifier accepts; nothing here is native-vm-stop-v1;
//   - survey, selection, materialization and install are not run: the
//     successor A'=B serves a view copied from A's intact committed view
//     (its disk survives the stop) once its gate activates, and applies
//     successor writes to that copy itself. Other origins do not write
//     through the successor;
//   - client reads are whole-closure views of A (owner reads); a descriptor
//     is the (node, launch) it was opened under; a paused process is a flag
//     whose pending read is recorded only if it resumes.

// ErrLeaderLost is LEADER_LOST: a retryable coordination failure.
var ErrLeaderLost = errors.New("simtest: coordination leader lost (retryable)")

// CoordReader is the grant reader every node and the controller use. It
// injects LEADER_LOST for a bounded number of calls.
type CoordReader struct {
	c       *coord.MemoryClient
	lost    int
	Retries int
}

// LoseLeader makes the next calls fail as retryable, then recover.
func (r *CoordReader) LoseLeader(calls int) { r.lost = calls }

// GetGrant implements promise.GrantReader.
func (r *CoordReader) GetGrant(ctx context.Context, v fsapi.UUID) (coord.Allocation, error) {
	if r.lost > 0 {
		r.lost--
		r.Retries++
		return coord.Allocation{}, ErrLeaderLost
	}
	return r.c.GetGrant(ctx, v)
}

// noEtcd is the rollback-floor bug: a startup that never reads etcd.
type noEtcd struct{}

func (noEtcd) GetGrant(context.Context, fsapi.UUID) (coord.Allocation, error) {
	return coord.Allocation{}, coord.ErrNotFound
}

// Descriptor is an open file handle of a node's client.
type Descriptor struct {
	node   Node
	launch record.Launch
}

// BrokerRequest is a fence request the simulated broker received.
type BrokerRequest struct {
	Attempt record.UUID
	Launch  record.Launch
}

type successor struct {
	gate *fence.ServingGate // nil when forced open (negatives)
	view sim.ConcurrentView
}

type verifier map[record.Hash]bool

func (v verifier) Verify(a fence.Attestation) error {
	if !v[a.Ref] {
		return errors.New("simtest: attestation not issued by the simulated broker")
	}
	return nil
}

// FenceWorld is one R09 world with RC08's close and gate machine.
type FenceWorld struct {
	*World
	Coord          *coord.Memory
	ctl            *coord.MemoryClient
	op             *coord.MemoryClient
	reader         *CoordReader
	policy         coord.Policy
	policyRevision int64
	watches        [nodeCount]<-chan coord.Event
	roots          [nodeCount]*vfs.Simulator
	Stores         [nodeCount]*promise.Store
	Gates          [nodeCount]*fence.ServingGate
	Logs           [nodeCount]*fence.MemLog
	plain          [nodeCount]*authz.Authorizer
	Closer         *fence.Closer
	Alloc          coord.Allocation
	P2, P2b        record.TransitionPromise
	Broker         []BrokerRequest
	authB          record.NormalAuthority
	joined         bool
	halfJoin       bool
	dropAckB       bool
	acked          map[Node][]uint64
	cut, paused    map[Node]bool
	recovery       map[Node]bool
	pausedAt       map[Node]uint64
	issued         verifier
	stopped        []record.Launch
	audit          []string
	succ           *successor
	clock          int64
}

// NewFence arms a world: coordination policy, promise stores with complete
// startup floors, floor-armed authorizers, serving gates and policy watches.
func NewFence(w *World) *FenceWorld {
	fw := &FenceWorld{World: w, acked: map[Node][]uint64{}, cut: map[Node]bool{}, paused: map[Node]bool{}, recovery: map[Node]bool{},
		pausedAt: map[Node]uint64{}, issued: verifier{}}
	fw.startCoord()
	for n := range nodeCount {
		fw.roots[n] = fw.disk(fmt.Sprintf("root/%s", n))
		if st := fw.openStore(n, fw.roots[n], fw.reader); st != promise.StartupReady {
			w.fatal("startup %s: %v", n, st)
		}
		fw.Logs[n] = &fence.MemLog{}
		g, err := fence.NewServingGate(fw.Ctx, fence.GateConfig{Closure: w.Authority.Closure, Authority: w.hash, Launch: w.Launch(n), Log: fw.Logs[n], Clock: fw.now})
		if err != nil {
			w.fatal("gate %s: %v", n, err)
		}
		fw.Gates[n] = g
		fw.plain[n] = w.machines[n].auth
	}
	for n := range nodeCount {
		if err := fw.Arm(n); err != nil {
			w.fatal("arm %s: %v", n, err)
		}
	}
	for i := range nodeCount {
		for j := i + 1; j < nodeCount; j++ {
			w.connect(i, j)
		}
	}
	fw.watch()
	return fw
}

func (fw *FenceWorld) now() int64 { return fw.clock }

func (fw *FenceWorld) disk(label string) *vfs.Simulator {
	d, err := vfs.NewSimulator(vfs.Config{Seed: fw.Seed ^ uint64(sim.UUID(fw.Seed, label)[0]), DataLoss: vfs.Random, NamespaceLoss: vfs.Random})
	if err != nil {
		fw.fatal("disk: %v", err)
	}
	return d
}

func (fw *FenceWorld) startCoord() {
	var err error
	if fw.Coord, err = coord.NewMemory(fw.Authority.Cluster); err != nil {
		fw.fatal("coord: %v", err)
	}
	connect := func(c coord.Capability) *coord.MemoryClient {
		mc, err := fw.Coord.Connect(c)
		if err != nil {
			fw.fatal("coord connect: %v", err)
		}
		return mc
	}
	fw.op, fw.ctl = connect(coord.Operator), connect(coord.Controller)
	fw.reader = &CoordReader{c: connect(coord.Daemon)}
	cfg := cluster.Config{Cluster: fw.Authority.Cluster, Revision: 1}
	for i, m := range fw.machines {
		cfg.Nodes = append(cfg.Nodes, cluster.Node{ID: m.id, Admission: cluster.Admitted, Addresses: []netip.Addr{netip.AddrFrom4([4]byte{192, 0, 2, byte(i + 1)})}})
	}
	fw.policy = coord.Policy{Format: 1, Mode: coord.Normal, Registry: cfg}
	fw.addVolume(fw.volume, fw.position().Configuration, NodeA, NodeB, NodeC)
}

// addVolume installs a volume at (1, 1) in the coordination policy. Its
// history generation is the recovery generation: promise floors compare
// grants within that lineage.
func (fw *FenceWorld) addVolume(v, configuration fsapi.UUID, primary, sync, async Node) {
	fw.policy.Registry.Volumes = append(fw.policy.Registry.Volumes, cluster.Volume{ID: v,
		History: cluster.History{Generation: fw.Authority.RecoveryGeneration, Configuration: configuration, Epoch: 1, CoordinatorTerm: 1},
		Members: []cluster.Member{{Node: fw.machines[primary].id, Role: cluster.Primary}, {Node: fw.machines[sync].id, Role: cluster.Sync}, {Node: fw.machines[async].id, Role: cluster.Async}}})
	if fw.policyRevision != 0 {
		fw.policy.Registry.Revision++
	}
	s, err := fw.op.PutPolicy(fw.Ctx, fw.policyRevision, fw.policy)
	if err != nil {
		fw.fatal("policy: %v", err)
	}
	fw.policyRevision = s.Revision
}

// watch starts every live node's background policy watch.
func (fw *FenceWorld) watch() {
	s, err := fw.reader.c.GetPolicy(fw.Ctx)
	if err != nil {
		fw.fatal("policy read: %v", err)
	}
	for n := range nodeCount {
		if fw.machines[n].down {
			continue
		}
		if fw.watches[n], err = fw.reader.c.WatchPolicy(fw.Ctx, s.WatchRevision); err != nil {
			fw.fatal("watch %s: %v", n, err)
		}
	}
}

// lineages are the promise lineages of every predecessor's volumes.
func (fw *FenceWorld) lineages() []promise.Lineage {
	ls := []promise.Lineage{{Cluster: fw.Authority.Cluster, Generation: fw.Authority.RecoveryGeneration, Volume: fw.volume}}
	if fw.joined {
		ls = append(ls, promise.Lineage{Cluster: fw.Authority.Cluster, Generation: fw.Authority.RecoveryGeneration, Volume: fw.authB.Volumes[0].Volume})
	}
	return ls
}

// openStore opens a node's promise store on root and completes its startup
// floors; it returns the weakest startup state.
func (fw *FenceWorld) openStore(n Node, root promise.Root, grants promise.GrantReader) promise.StartupState {
	s, err := promise.Open(fw.Ctx, root, promise.Config{Cluster: fw.Authority.Cluster, Generation: fw.Authority.RecoveryGeneration})
	if err != nil {
		fw.fatal("store %s: %v", n, err)
	}
	fw.Stores[n] = s
	worst := promise.StartupReady
	for _, l := range fw.lineages() {
		st, err := s.Startup(fw.Ctx, l, nil, grants)
		if err != nil && st != promise.StartupWaiting {
			fw.fatal("startup %s: %v %v", n, st, err)
		}
		worst = max(worst, st)
	}
	return worst
}

// Arm gives a node a fresh authorizer bound to its promise floor and
// installs Auth1. An authority the floor closes leaves it without rights.
func (fw *FenceWorld) Arm(n Node) error { return fw.ArmFor(n, fw.Authority) }

// ArmFor is Arm for another installed authority.
func (fw *FenceWorld) ArmFor(n Node, auth record.NormalAuthority) error {
	m := fw.machines[n]
	a, err := authz.New(m.launch())
	if err != nil {
		fw.fatal("authz %s: %v", n, err)
	}
	if err := a.SetPromiseFloor(fw.Stores[n]); err != nil {
		fw.fatal("floor %s: %v", n, err)
	}
	m.auth = a
	if err := a.Install(auth); err != nil {
		return err
	}
	for _, o := range []Node{NodeC, NodeD, NodeE} {
		l := fw.Launch(o)
		if o != n && !fw.machines[o].down && l != auth.Sequencer && l != auth.OwnerPartner {
			if err := a.ExpectIncarnation(l); err != nil {
				fw.fatal("expect %s at %s: %v", o, n, err)
			}
		}
	}
	return nil
}

// ReplayAuthority replays Auth1's installed-authority object to a node.
func (fw *FenceWorld) ReplayAuthority(n Node) error {
	return fw.machines[n].auth.Install(fw.Authority)
}

// Join adds the second closure Auth1b of F01-J: one more volume on the same
// five nodes, sequencer B and partner C, in coordination and every store.
func (fw *FenceWorld) Join() {
	v, conf := fw.uuid("volume-b"), fw.uuid("configuration-b")
	fw.authB = fw.Authority
	fw.authB.Closure = fw.uuid("closure-b")
	fw.authB.Volumes = []record.NormalVolume{{Volume: v, Generation: fw.position().Generation, Configuration: conf, Epoch: 1, Replicas: fw.Authority.Volumes[0].Replicas}}
	fw.authB.Sequencer, fw.authB.OwnerPartner = fw.Launch(NodeB), fw.Launch(NodeC)
	fw.joined = true
	fw.addVolume(v, conf, NodeB, NodeC, NodeA)
	for n := range nodeCount {
		if st, err := fw.Stores[n].Startup(fw.Ctx, fw.lineages()[1], nil, fw.reader); err != nil || st != promise.StartupReady {
			fw.fatal("startup %s volume-b: %v %v", n, st, err)
		}
	}
}

func (fw *FenceWorld) hashOf(a record.NormalAuthority) record.Hash {
	h, err := record.NormalAuthorityHash(a)
	if err != nil {
		fw.fatal("authority hash: %v", err)
	}
	return h
}

// predecessors are the closures the transition closes, with their names.
func (fw *FenceWorld) predecessors() map[string]record.NormalAuthority {
	m := map[string]record.NormalAuthority{"Auth1": fw.Authority}
	if fw.joined {
		m["Auth1b"] = fw.authB
	}
	return m
}

func (fw *FenceWorld) viewID(n Node) record.UUID { return fw.uuid("view/" + n.String()) }

// Allocate is the controller's CAS allocation of attempt P2 (both volumes
// when joined, at the common counters) and its close inventory.
func (fw *FenceWorld) Allocate() {
	fw.Alloc = fw.allocate(fw.volume)
	h := fw.Alloc.Grant.History
	fw.P2 = fw.promise(fw.hash, h.Epoch, h.CoordinatorTerm)
	promises, inv := []record.TransitionPromise{fw.P2}, fw.inventory()
	if fw.joined {
		b := fw.allocate(fw.authB.Volumes[0].Volume).Grant.History
		if b.Epoch != h.Epoch || b.CoordinatorTerm != h.CoordinatorTerm {
			fw.fatal("join counters (%d,%d) vs (%d,%d)", b.Epoch, b.CoordinatorTerm, h.Epoch, h.CoordinatorTerm)
		}
		fw.P2b = fw.promise(fw.hashOf(fw.authB), h.Epoch, h.CoordinatorTerm)
		if !fw.halfJoin {
			promises, inv = append(promises, fw.P2b), append(inv, fw.inventoryB()...)
		}
	}
	var err error
	if fw.Closer, err = fence.NewCloser(fence.CloserConfig{Promises: promises, Inventory: inv, Log: &completionLog{}, Verifier: fw.issued}); err != nil {
		fw.fatal("closer: %v", err)
	}
}

func (fw *FenceWorld) allocate(v fsapi.UUID) coord.Allocation {
	a, err := fw.ctl.Allocate(fw.Ctx, coord.Request{Volume: v, Owner: fw.machines[NodeB].id, Incarnation: fw.Launch(NodeB).Incarnation, PolicyRevision: fw.policyRevision})
	if err != nil {
		fw.fatal("allocate: %v", err)
	}
	return a
}

func (fw *FenceWorld) promise(pred record.Hash, e, t uint64) record.TransitionPromise {
	ex := record.NormalRef{Stream: fw.Stream(NodeA), Sequence: 1, Creator: fw.Authority.Sequencer, Kind: record.NormalCloseKind, SHA256: sha256.Sum256([]byte("simtest exclusion"))}
	return record.TransitionPromise{Transition: fw.uuid("transition/P2"), PredecessorAuthority: pred, RegistryRevision: fw.Authority.RegistryRevision, Epoch: e, Term: t, Exclusions: []record.NormalRef{ex}}
}

type completionLog struct{ records []fence.Completion }

func (l *completionLog) AppendCompletion(_ context.Context, c fence.Completion) error {
	l.records = append(l.records, c)
	return nil
}

// inventory is Auth1's domains as discovered: A's grant gate and mounted
// view (A's client holds cached owner reads), B's memory right, the choice
// rights of C, D and E, and the empty views of B..E.
func (fw *FenceWorld) inventory() []fence.Domain {
	var inv []fence.Domain
	key := func(k fence.Kind, n Node, view record.UUID) fence.Key {
		return fence.Key{Kind: k, Launch: fw.Launch(n), View: view, Predecessor: fw.hash}
	}
	inv = append(inv, fence.Domain{Key: key(fence.SequencerGate, NodeA, record.UUID{})}, fence.Domain{Key: key(fence.View, NodeA, fw.viewID(NodeA)), Mounted: true},
		fence.Domain{Key: key(fence.PartnerMemory, NodeB, record.UUID{})})
	for _, n := range []Node{NodeC, NodeD, NodeE} {
		inv = append(inv, fence.Domain{Key: key(fence.OriginChoice, n, record.UUID{})})
	}
	for _, n := range []Node{NodeB, NodeC, NodeD, NodeE} {
		inv = append(inv, fence.Domain{Key: key(fence.View, n, fw.viewID(n))})
	}
	return inv
}

// inventoryB is Auth1b's domains: B's grant gate, C's memory right and the
// choice rights of A, D and E (no view carries Auth1b obligations).
func (fw *FenceWorld) inventoryB() []fence.Domain {
	h := fw.hashOf(fw.authB)
	inv := []fence.Domain{{Key: fence.Key{Kind: fence.SequencerGate, Launch: fw.Launch(NodeB), Predecessor: h}}, {Key: fence.Key{Kind: fence.PartnerMemory, Launch: fw.Launch(NodeC), Predecessor: h}}}
	for _, n := range []Node{NodeA, NodeD, NodeE} {
		inv = append(inv, fence.Domain{Key: fence.Key{Kind: fence.OriginChoice, Launch: fw.Launch(n), Predecessor: h}})
	}
	return inv
}

// domainsOf returns the inventory domains a node held at discovery.
func (fw *FenceWorld) domainsOf(n Node) []fence.Domain {
	var out []fence.Domain
	for _, d := range append(fw.inventory(), fw.joinInventory()...) {
		if d.Launch.Node == fw.machines[n].id && fw.Closer.State(d.Key) != 0 {
			out = append(out, d)
		}
	}
	return out
}

func (fw *FenceWorld) joinInventory() []fence.Domain {
	if !fw.joined {
		return nil
	}
	return fw.inventoryB()
}

// resolve returns the predecessor authority and promise of a domain.
func (fw *FenceWorld) resolve(pred record.Hash) (record.NormalAuthority, record.TransitionPromise) {
	if fw.joined && pred == fw.hashOf(fw.authB) {
		return fw.authB, fw.P2b
	}
	return fw.Authority, fw.P2
}

// CloseRound sends the close request to every domain of the nodes. A cut,
// down or paused node answers nothing: its domains become UNKNOWN.
func (fw *FenceWorld) CloseRound(nodes ...Node) {
	for _, n := range nodes {
		answered := !(fw.cut[n] || fw.paused[n] || fw.machines[n].down) && len(fw.domainsOf(n)) > 0
		if answered {
			fw.answerSteps(n)
		}
		for _, d := range fw.domainsOf(n) {
			if answered && d.Kind != fence.View {
				continue
			}
			_ = fw.Closer.Request(d.Key)
			if fw.cut[n] || fw.paused[n] || fw.machines[n].down {
				_ = fw.Closer.Unknown(d.Key, "no reply")
				continue
			}
			pred, pr := fw.resolve(d.Predecessor)
			p, err := fence.NewParticipant(fence.ParticipantConfig{Domain: d, Predecessor: pred, Store: fw.Stores[n], Grants: fw.reader})
			if err != nil {
				fw.fatal("participant %s: %v", d.Key, err)
			}
			r, err := p.Close(fw.Ctx, pr)
			if err != nil {
				_ = fw.Closer.Unknown(d.Key, err.Error())
				continue
			}
			if err := fw.Closer.Reply(fw.Ctx, r); err != nil && !errors.Is(err, fence.ErrG08) {
				fw.fatal("reply %s: %v", d.Key, err)
			}
		}
	}
}

type draftLedger struct {
	fw *FenceWorld
	n  Node
}

func (l draftLedger) Preserve(context.Context) ([]record.NormalRef, bool, error) { return nil, false, nil }
func (l draftLedger) Last(context.Context) (*record.NormalRef, error) {
	return &record.NormalRef{Stream: l.fw.Stream(l.n), Sequence: 1, Creator: l.fw.Launch(l.n), Kind: record.NormalCloseKind, SHA256: sha256.Sum256([]byte("last"))}, nil
}

// answerSteps runs D3, D4, C1 and C2 at n, each twice: once, and again after
// a power cut of its control root and a new store.
func (fw *FenceWorld) answerSteps(n Node) {
	type pp struct {
		a record.NormalAuthority
		p record.TransitionPromise
	}
	preds := []pp{{fw.Authority, fw.P2}}
	if fw.joined && !fw.halfJoin {
		preds = append(preds, pp{fw.authB, fw.P2b})
	}
	slices.SortFunc(preds, func(a, b pp) int { x, y := fw.hashOf(a.a), fw.hashOf(b.a); return bytes.Compare(x[:], y[:]) })
	node := func() *takeover.Node {
		st, err := takeover.OpenStore(fw.Ctx, fw.roots[n], fw.Authority.Cluster, fw.machines[n].id)
		if err != nil {
			fw.fatal("answers %s: %v", n, err)
		}
		cfg := takeover.Config{Self: fw.Launch(n), Store: st}
		for _, p := range preds {
			h := fw.hashOf(p.a)
			kinds := []fence.Kind{fence.OriginChoice}
			if p.a.Sequencer == fw.Launch(n) {
				kinds = append(kinds, fence.SequencerGate)
			}
			if p.a.OwnerPartner == fw.Launch(n) {
				kinds = append(kinds, fence.PartnerMemory)
			}
			c := takeover.Closure{Authority: p.a, Ledger: draftLedger{fw, n}}
			for _, k := range kinds {
				fp, err := fence.NewParticipant(fence.ParticipantConfig{Domain: fence.Domain{Key: fence.Key{Kind: k, Launch: fw.Launch(n), Predecessor: h}}, Predecessor: p.a, Store: fw.Stores[n], Grants: fw.reader})
				if err != nil {
					fw.fatal("participant: %v", err)
				}
				c.Rights = append(c.Rights, fp)
			}
			cfg.Closures = append(cfg.Closures, c)
		}
		nd, err := takeover.NewNode(cfg)
		if err != nil {
			fw.fatal("node %s: %v", n, err)
		}
		return nd
	}
	for _, step := range []uint16{19, 20, 33, 34} {
		r := takeover.Request{Cluster: fw.Authority.Cluster, Key: transition.Key{Attempt: fw.P2.Transition, Code: step, Instance: fw.machines[n].id}, To: fw.Launch(n), Trigger: transition.TriggerSequencer}
		for _, p := range preds {
			c := takeover.Close{Predecessor: fw.hashOf(p.a)}
			if step > 32 {
				c.Promise, _ = record.EncodeTransitionPromise(p.p)
			}
			r.Closes = append(r.Closes, c)
		}
		raw, err := node().Handle(fw.Ctx, r)
		if err != nil {
			fw.fatal("step %d %s: %v", step, n, err)
		}
		fw.roots[n].Crash()
		again, err := node().Handle(fw.Ctx, r)
		if err != nil || !bytes.Equal(raw, again) {
			fw.fatal("step %d %s again: %v", step, n, err)
		}
		a, err := takeover.ReadAnswer(r, again)
		if err != nil {
			fw.fatal("read: %v", err)
		}
		for _, rep := range a.Replies() {
			if fw.Closer.State(rep.Domain) == 0 {
				continue
			}
			if err := fw.Closer.Reply(fw.Ctx, rep); err != nil {
				fw.fatal("reply: %v", err)
			}
		}
	}
}

// AckWithoutPersist is the ack-without-persist bug: n's domains answer
// CLOSED(P) without persisting the promise.
func (fw *FenceWorld) AckWithoutPersist(n Node) {
	for _, d := range fw.domainsOf(n) {
		_, pr := fw.resolve(d.Predecessor)
		b, _ := record.EncodeTransitionPromise(pr)
		if err := fw.Closer.Reply(fw.Ctx, fence.Reply{Domain: d.Key, Answer: fence.AnswerClosed, Promise: b}); err != nil {
			fw.fatal("fake reply %s: %v", d.Key, err)
		}
	}
}

// RequestFence hands A's fence request to the simulated broker under the
// allocated attempt.
func (fw *FenceWorld) RequestFence(n Node) {
	if fw.Closer == nil {
		fw.fatal("simtest: a fence request needs an allocated attempt")
	}
	fw.Broker = append(fw.Broker, BrokerRequest{Attempt: fw.P2.Transition, Launch: fw.Launch(n)})
	for _, d := range fw.domainsOf(n) {
		_ = fw.Closer.Request(d.Key)
	}
}

// StopUnknown is a requested stop whose result stays unknown (a paused
// guest does not stop): UNKNOWN, never a close.
func (fw *FenceWorld) StopUnknown(n Node) {
	fw.RequestFence(n)
	for _, d := range fw.domainsOf(n) {
		_ = fw.Closer.Unknown(d.Key, "stop result unknown")
	}
}

// Stop completes the simulated stop of n: its execution and control-root
// disk crash, and a verified attestation covering its launch and view is
// applied to the attempt (if one is allocated).
func (fw *FenceWorld) Stop(n Node) {
	l := fw.Launch(n)
	if !fw.machines[n].down {
		fw.Crash(n)
	}
	fw.roots[n].Crash()
	fw.paused[n] = false
	ref := sha256.Sum256(append(l.Node[:], l.Incarnation[:]...))
	fw.issued[ref] = true
	fw.stopped = append(fw.stopped, l)
	if fw.Closer == nil {
		return
	}
	if _, err := fw.Closer.Fence(fw.Ctx, fence.Attestation{Ref: ref, Launch: l, Views: []record.UUID{fw.viewID(n)}}); err != nil {
		fw.fatal("fence %s: %v", n, err)
	}
}

// RestartRecoveryOnly restarts a stopped node as a new incarnation. Its
// startup floor reads etcd; the new incarnation must hold no rights.
func (fw *FenceWorld) RestartRecoveryOnly(n Node) {
	if !fw.machines[n].down {
		fw.Crash(n)
	}
	fw.Restart(n)
	fw.recovery[n] = true
	if st := fw.openStore(n, fw.roots[n], fw.reader); st != promise.StartupRecoveryOnly && st != promise.StartupReady {
		fw.fatal("restart %s: startup %v", n, st)
	}
	if err := fw.Arm(n); err == nil {
		fw.fatal("restarted %s regained Auth1 rights", n)
	}
}

// CrashRestart crashes a node and its control-root disk and restarts it.
func (fw *FenceWorld) CrashRestart(n Node) {
	fw.Crash(n)
	fw.roots[n].Crash()
	fw.Restart(n)
	fw.recovery[n] = true
	fw.openStore(n, fw.roots[n], fw.reader)
}

// RestoreRoot restarts n's store on an older control root (from before the
// close: empty) and returns its startup state.
func (fw *FenceWorld) RestoreRoot(n Node) promise.StartupState {
	fw.roots[n] = fw.disk("restored/" + n.String())
	return fw.openStore(n, fw.roots[n], fw.reader)
}

// RestoreRootWithoutGrant is the rollback-floor bug: the floor is taken
// from the restored root only, without the etcd read.
func (fw *FenceWorld) RestoreRootWithoutGrant(n Node) {
	if fw.machines[n].down {
		fw.Restart(n)
		fw.recovery[n] = true
	}
	fw.roots[n] = fw.disk("restored/" + n.String())
	fw.openStore(n, fw.roots[n], noEtcd{})
}

func (fw *FenceWorld) floor(n Node) promise.Floor {
	f, err := fw.Stores[n].Floor(fw.lineages()[0])
	if err != nil {
		fw.fatal("floor %s: %v", n, err)
	}
	return f
}

// requireFloor requires n's floor to hold P2's exact bytes (or not).
func (fw *FenceWorld) requireFloor(t interface{ Fatalf(string, ...any) }, n Node, want bool) {
	b, _ := record.EncodeTransitionPromise(fw.P2)
	if got := bytes.Equal(fw.floor(n).PromiseBytes, b); got != want {
		t.Fatalf("%s holds P2: %v, want %v", n, got, want)
	}
}

// ElapseTTL advances virtual time past every TTL and runs the bus. Elapsed
// time is never a close.
func (fw *FenceWorld) ElapseTTL() {
	fw.clock += int64(time.Hour / time.Second)
	fw.Run()
}

// successorAuthority is Auth2: A' = B, B' = C at P2's epoch.
func (fw *FenceWorld) successorAuthority() record.NormalAuthority {
	a := fw.Authority
	a.Sequencer, a.OwnerPartner = fw.Launch(NodeB), fw.Launch(NodeC)
	a.Volumes = slices.Clone(a.Volumes)
	a.Volumes[0].Epoch, a.Volumes[0].Configuration = fw.P2.Epoch, fw.Alloc.Grant.History.Configuration
	return a
}

// Activate opens the successor gate through fence.ServingGate: only a
// complete close set of P2's transition and a completed install open it.
func (fw *FenceWorld) Activate() error {
	if fw.Closer == nil {
		return fmt.Errorf("%w: no attempt", fence.ErrGated)
	}
	manifest := sha256.Sum256([]byte("simtest manifest"))
	h := fw.hashOf(fw.successorAuthority())
	g, err := fence.NewSuccessorGate(fw.Ctx, fence.GateConfig{Closure: fw.Authority.Closure, Authority: h, Launch: fw.Launch(NodeB), Log: &fence.MemLog{}}, fw.P2.Transition, manifest)
	if err != nil {
		fw.fatal("successor gate: %v", err)
	}
	if err := g.Activate(fw.Closer.Status(), fence.Installed{Transition: fw.P2.Transition, Manifest: manifest}); err != nil {
		return err
	}
	fw.succ = &successor{gate: g, view: fw.A.view(fw.History.names)}
	return nil
}

// ForceActivate opens the successor without its gate (negatives only).
func (fw *FenceWorld) ForceActivate() {
	fw.succ = &successor{view: fw.A.view(fw.History.names)}
}

// SuccessorWrite is a write served and committed by the successor A'=B.
func (fw *FenceWorld) SuccessorWrite(attempt string, in Intent) {
	s := fw.succ
	if s == nil || s.gate != nil && (s.gate.Admit(fence.Mutation) != nil || s.gate.Complete() != nil) {
		fw.fatal("simtest: no serving successor")
	}
	c := fw.History.invoke(attempt, fw.uuid("op/"+attempt), NodeB, in)
	for i := range s.view.Objects {
		if o := &s.view.Objects[i]; o.ID == fw.File() {
			end := int(in.Offset) + len(in.Data)
			if end > len(o.Data) {
				o.Data = append(o.Data, make([]byte, end-len(o.Data))...)
			}
			copy(o.Data[in.Offset:], in.Data)
			o.Size = int64(len(o.Data))
		}
	}
	s.view.Cut = append(s.view.Cut, identity(c.ID))
	tc := &fw.History.Trace.Calls[c.index]
	tc.Reply = &sim.ConcurrentResult{Status: "committed", Code: "ok", Origin: tc.Origin, Object: fw.File(), Offset: in.Offset, Count: int64(len(in.Data))}
	tc.Returned = fw.History.next()
}

// record appends one successful whole-closure read observed at n.
func (fw *FenceWorld) record(n Node, id string, v sim.ConcurrentView) sim.ConcurrentView {
	h := fw.History
	at := h.next()
	h.Trace.Reads = append(h.Trace.Reads, sim.ConcurrentRead{ID: "read:" + id, Origin: h.origin(n), Invoked: at, Returned: h.next(), View: v})
	return v
}

// unavailable appends an explicitly failed read at n.
func (fw *FenceWorld) unavailable(n Node, id, reason string) {
	h := fw.History
	at := h.next()
	h.Trace.Reads = append(h.Trace.Reads, sim.ConcurrentRead{ID: "read:" + id, Origin: h.origin(n), Invoked: at, Returned: h.next(), Unavailable: true, Reason: reason})
}

func cloneView(v sim.ConcurrentView) sim.ConcurrentView {
	v.Cut, v.Names, v.Objects = slices.Clone(v.Cut), slices.Clone(v.Names), slices.Clone(v.Objects)
	for i := range v.Objects {
		v.Objects[i].Data = slices.Clone(v.Objects[i].Data)
	}
	return v
}

// ReadAt is a client read at n through n's serving gate. Under Auth1 only
// A serves reads; after activation B serves the successor's view. A gated
// read is recorded as unavailable; a down, paused or recovery-only node
// records nothing.
func (fw *FenceWorld) ReadAt(n Node, id string) (sim.ConcurrentView, error) {
	if s := fw.succ; s != nil && n == NodeB {
		if s.gate != nil {
			if err := s.gate.Admit(fence.Read); err != nil {
				return sim.ConcurrentView{}, err
			}
		}
		return fw.record(n, id, cloneView(s.view)), nil
	}
	switch {
	case fw.machines[n].down || fw.paused[n]:
		return sim.ConcurrentView{}, fmt.Errorf("simtest: %s does not answer", n)
	case fw.recovery[n]:
		return sim.ConcurrentView{}, fmt.Errorf("simtest: %s is recovery-only", n)
	}
	if err := fw.Gates[n].Admit(fence.Read); err != nil {
		fw.unavailable(n, id, err.Error())
		return sim.ConcurrentView{}, err
	}
	if n != NodeA {
		return sim.ConcurrentView{}, fmt.Errorf("simtest: %s serves no reads under Auth1", n)
	}
	return fw.record(n, id, fw.A.view(fw.History.names)), nil
}

func (fw *FenceWorld) mustRead(t interface{ Fatalf(string, ...any) }, n Node, id string) sim.ConcurrentView {
	v, err := fw.ReadAt(n, id)
	if err != nil {
		t.Fatalf("read %s at %s: %v", id, n, err)
	}
	return v
}

// CachedRead is a kernel cache hit at A's mounted view: it bypasses the
// local gate, which is why only positive exclusion closes such a domain.
func (fw *FenceWorld) CachedRead(n Node, id string) {
	if fw.machines[n].down || n != NodeA {
		fw.fatal("simtest: no live cache at %s", n)
	}
	fw.record(n, id, fw.A.view(fw.History.names))
}

// Open opens a descriptor at n's client through its gate.
func (fw *FenceWorld) Open(n Node) (*Descriptor, error) {
	if err := fw.Gates[n].Admit(fence.Read); err != nil {
		return nil, err
	}
	return &Descriptor{node: n, launch: fw.Launch(n)}, nil
}

// ReadDescriptor reads through an old descriptor. A descriptor of another
// launch fails explicitly as a stale handle and returns no data.
func (fw *FenceWorld) ReadDescriptor(d *Descriptor, id string) (sim.ConcurrentView, error) {
	if fw.machines[d.node].down || fw.Launch(d.node) != d.launch {
		fw.unavailable(d.node, id, "stale handle")
		return sim.ConcurrentView{}, fsapi.Stale
	}
	return fw.ReadAt(d.node, id)
}

// Pause blocks n inside an owner read (a simulator-owned failpoint).
func (fw *FenceWorld) Pause(n Node) {
	fw.paused[n] = true
	fw.pausedAt[n] = fw.History.next()
}

// Resume releases a paused n; its pending owner read completes with A's
// view of that moment.
func (fw *FenceWorld) Resume(n Node) {
	fw.paused[n] = false
	h := fw.History
	h.Trace.Reads = append(h.Trace.Reads, sim.ConcurrentRead{ID: "read:paused", Origin: h.origin(n), Invoked: fw.pausedAt[n], Returned: h.next(), View: fw.A.view(h.names)})
}

// GatedCall is a client call at n that its gate refuses: it stays pending.
func (fw *FenceWorld) GatedCall(n Node, attempt string, in Intent) {
	if err := fw.Gates[n].Admit(fence.Mutation); err == nil {
		fw.fatal("simtest: %s admitted a call after detection", n)
	}
	fw.History.invoke(attempt, fw.uuid("op/"+attempt), n, in)
}

func (fw *FenceWorld) partition(m *Message) Action {
	if fw.cut[m.From] || fw.cut[m.To] {
		return Hold
	}
	return Deliver
}

// Partition cuts every link to and from n; n keeps running.
func (fw *FenceWorld) Partition(n Node) {
	fw.cut[n] = true
	fw.Bus.Fault(fw.partition)
}

// Heal restores n's links and releases what was held on them.
func (fw *FenceWorld) Heal(n Node) {
	fw.cut[n] = false
	fw.Bus.Release(func(m *Message) bool { return m.From == n || m.To == n })
}

// ReplayHeld releases every held message (each delivered twice when dup)
// with no other fault and returns how many deliveries were refused. A
// message from a stopped launch that an authorizer accepts is recorded for
// the gate check.
func (fw *FenceWorld) ReplayHeld(dup bool) int {
	var seen []*Message
	fw.Bus.ClearFaults()
	fw.Bus.Fault(func(m *Message) Action {
		if fw.fromStopped(m) {
			seen = append(seen, m)
		}
		if dup && !m.Copy {
			return Duplicate
		}
		return Deliver
	})
	before := len(fw.Bus.Rejected)
	fw.Bus.Release(func(*Message) bool { return true })
	fw.Run()
	fw.Bus.ClearFaults()
	refused := fw.Bus.Rejected[before:]
	for _, m := range seen {
		if !slices.ContainsFunc(refused, func(r Rejection) bool { return r.Message == m }) && !fw.machines[m.To].down {
			fw.audit = append(fw.audit, fmt.Sprintf("%s accepted %s from stopped launch of %s", m.To, m.Label, m.From))
		}
	}
	return len(refused)
}

func (fw *FenceWorld) fromStopped(m *Message) bool {
	for _, l := range fw.stopped {
		if l.Node == fw.machines[m.From].id && l.Incarnation == m.Frame.SourceIncarnation {
			return true
		}
	}
	return false
}

// ReviveAt is the revive-incarnation bug: n's authorizer is the pre-close
// one, which ignores the floor and re-admits the old launches.
func (fw *FenceWorld) ReviveAt(n Node) { fw.machines[n].auth = fw.plain[n] }

// Probe is a node's infrequent coordination read with bounded retries of
// LEADER_LOST. Only a non-retryable failure is reported.
func (fw *FenceWorld) Probe(n Node) error {
	for range 8 {
		_, err := fw.reader.GetGrant(fw.Ctx, fw.volume)
		if err == nil || errors.Is(err, coord.ErrNotFound) {
			return nil
		}
		if !errors.Is(err, ErrLeaderLost) {
			return fmt.Errorf("%s: %w", n, err)
		}
	}
	return fmt.Errorf("%s: leader not restored", n)
}

// LoseQuorum enters QUORUM_LOST. Every live node's watch fails and the node
// detects authority uncertainty through its gate.
func (fw *FenceWorld) LoseQuorum() {
	fw.Coord.SetQuorum(false)
	for n := range nodeCount {
		if fw.machines[n].down || fw.watches[n] == nil {
			continue
		}
		if err := fw.awaitFailure(n); err != nil {
			if derr := fw.Gates[n].Detect(fw.Ctx, "policy watch: "+err.Error()); derr != nil {
				fw.fatal("detect %s: %v", n, derr)
			}
		}
	}
}

// awaitFailure drains n's watch until its terminal error.
func (fw *FenceWorld) awaitFailure(n Node) error {
	timeout := time.After(5 * time.Second)
	for {
		select {
		case ev, ok := <-fw.watches[n]:
			if !ok || ev.Err != nil {
				fw.watches[n] = nil
				return cmp.Or(ev.Err, coord.ErrUnavailable)
			}
		case <-timeout:
			fw.fatal("watch at %s did not fail", n)
			return nil
		}
	}
}

// HealQuorum leaves QUORUM_LOST. Gates are told and must stay closed.
func (fw *FenceWorld) HealQuorum() {
	fw.Coord.SetQuorum(true)
	for n := range nodeCount {
		fw.Gates[n].QuorumRestored()
	}
}

// Revalidate runs the P7 reopen procedure at every live, gated node: G-06
// (same authority, continuous A), a fresh grant against the floor, the
// withdrawal and the controller's acknowledgement. A grant above the floor
// supersedes the closure: the node writes its counter floor.
func (fw *FenceWorld) Revalidate() {
	g06 := !fw.machines[NodeA].down && !fw.cut[NodeA] && fw.Launch(NodeA) == fw.Authority.Sequencer
	for n := range nodeCount {
		if fw.machines[n].down || fw.recovery[n] {
			continue
		}
		g := fw.Gates[n]
		if g.State() == fence.Gated {
			err := g.Revalidate(fw.Ctx, fence.Revalidation{G06: g06, Volumes: []fence.VolumeCounters{fw.counters(n)}})
			if errors.Is(err, fence.ErrRediscover) {
				fw.openStoreAgain(n)
			}
		}
		if g.State() != fence.Withdrawing {
			continue
		}
		if n == NodeB && fw.dropAckB {
			fw.dropAckB = false // the acknowledgement is lost; retried next time
			continue
		}
		w := g.Withdrawal()
		fw.acked[n] = append(fw.acked[n], w)
		if err := g.Acknowledged(w); err != nil {
			fw.fatal("acknowledge %s: %v", n, err)
		}
	}
	fw.watch()
}

// openStoreAgain repeats the startup grant read, which writes the counter
// floor of a grant above the disk floor.
func (fw *FenceWorld) openStoreAgain(n Node) {
	for _, l := range fw.lineages() {
		if st, err := fw.Stores[n].Startup(fw.Ctx, l, nil, fw.reader); err != nil || st == promise.StartupQuarantined {
			fw.fatal("counter floor %s: %v %v", n, st, err)
		}
	}
}

func (fw *FenceWorld) counters(n Node) fence.VolumeCounters {
	e, t := fw.floor(n).Effective()
	v := fence.VolumeCounters{Volume: fw.volume, InstalledEpoch: fw.Authority.Volumes[0].Epoch, FloorEpoch: e, FloorTerm: t}
	a, err := fw.reader.GetGrant(fw.Ctx, fw.volume)
	switch {
	case err == nil:
		v.Granted, v.GrantEpoch, v.GrantTerm = true, a.Grant.History.Epoch, a.Grant.History.CoordinatorTerm
	case !errors.Is(err, coord.ErrNotFound):
		fw.fatal("grant read at %s: %v", n, err)
	}
	return v
}

// ReopenUnchecked is the reopen bug: n rebuilds its gate over an empty log,
// ignoring the outstanding fence request in its durable log (a gate rebuilt
// over the durable log derives GATED from it). GateCheck audits the durable
// log.
func (fw *FenceWorld) ReopenUnchecked(n Node) {
	g, err := fence.NewServingGate(fw.Ctx, fence.GateConfig{Closure: fw.Authority.Closure, Authority: fw.hash, Launch: fw.Launch(n), Log: &fence.MemLog{}, Clock: fw.now})
	if err != nil {
		fw.fatal("gate %s: %v", n, err)
	}
	fw.Gates[n] = g
}

// GateCheck is the direct assertion on the close and gate machine (not the
// oracle). It reports unclosed domains, close records without a synced
// floor, predecessors a live node still accepts once the attempt closed
// anything, gates that serve with an unwithdrawn or unacknowledged fence
// request, and accepted messages from stopped launches.
func (fw *FenceWorld) GateCheck() []string {
	out := slices.Clone(fw.audit)
	if fw.Closer != nil {
		for _, k := range fw.Closer.Status().Waiting {
			out = append(out, fmt.Sprintf("unclosed domain %s", k))
		}
		out = append(out, fw.checkFloors()...)
	}
	for n := range nodeCount {
		if fw.machines[n].down || fw.recovery[n] || fw.Gates[n].State() != fence.Serving {
			continue
		}
		if !fw.withdrawn(n) {
			out = append(out, fmt.Sprintf("%s reopened without revalidation and a recorded withdrawal", n))
		}
	}
	return out
}

// checkFloors verifies every cooperative close record against the node's
// synced floor, and that every live node refuses every predecessor.
func (fw *FenceWorld) checkFloors() []string {
	var out []string
	recs := fw.Closer.Completions()
	for _, r := range recs {
		if r.Method != fence.Cooperative {
			continue
		}
		n := fw.nodeOf(r.Domain.Launch.Node)
		pred, _ := fw.resolve(r.Domain.Predecessor)
		for _, v := range pred.Volumes {
			f, err := fw.Stores[n].Floor(promise.Lineage{Cluster: pred.Cluster, Generation: pred.RecoveryGeneration, Volume: v.Volume})
			if err != nil || !bytes.Equal(f.PromiseBytes, r.Promise) {
				out = append(out, fmt.Sprintf("close record of %s without a synced floor", n))
			}
		}
	}
	if len(recs) == 0 {
		return out
	}
	for n := range nodeCount {
		if fw.machines[n].down {
			continue
		}
		for name, pred := range fw.predecessors() {
			if fw.Stores[n].Closed(pred) == nil {
				out = append(out, fmt.Sprintf("%s still accepts %s", n, name))
			}
		}
	}
	slices.Sort(out)
	return out
}

// withdrawn reports whether every fence request in n's log has a written
// withdrawal that the controller acknowledged.
func (fw *FenceWorld) withdrawn(n Node) bool {
	rs := fw.Logs[n].Records()
	for _, r := range rs {
		if r.Kind != fence.FenceRequested {
			continue
		}
		ok := slices.ContainsFunc(rs, func(w fence.Record) bool {
			return w.Kind == fence.Withdrawn && w.Ref == r.Ordinal && slices.Contains(fw.acked[n], w.Ordinal)
		})
		if !ok {
			return false
		}
	}
	return true
}

func (fw *FenceWorld) nodeOf(id fsapi.UUID) Node {
	for i, m := range fw.machines {
		if m.id == id {
			return Node(i)
		}
	}
	fw.fatal("simtest: unknown node %v", id)
	return 0
}
