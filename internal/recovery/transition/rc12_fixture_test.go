package transition

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"sync"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// RC12 fixture: predecessor authority P (A=0x44, B=0x66), successor S with
// the replaced A'=0x66 and B'=0x88; W=0xaa is a fourth admitted origin.
var (
	nodeOldA  = fill[record.UUID](0x44)
	nodeA     = fill[record.UUID](0x66)
	nodeB     = fill[record.UUID](0x88)
	nodeW     = fill[record.UUID](0xaa)
	launchA   = record.Launch{Node: nodeA, Incarnation: fill[record.UUID](0x67)}
	launchB   = record.Launch{Node: nodeB, Incarnation: fill[record.UUID](0x89)}
	launchOld = record.Launch{Node: nodeOldA, Incarnation: fill[record.UUID](0x45)}
	launchW   = record.Launch{Node: nodeW, Incarnation: fill[record.UUID](0xab)}
	diskA     = fill[record.UUID](0x6d)
	diskB     = fill[record.UUID](0x8d)
)

func rc12Stream(node record.UUID) record.OriginStream {
	return record.OriginStream{Cluster: testCluster, Volume: volA, Generation: fill[record.UUID](0x22), Configuration: fill[record.UUID](0x33), Epoch: 7, Origin: node, Journal: fill[record.UUID](node[0] + 1)}
}

func rc12Authorities(t testing.TB) (pred, succ record.NormalAuthority, promise record.TransitionPromise) {
	t.Helper()
	pred = record.NormalAuthority{Cluster: testCluster, Registry: fill[record.UUID](0x02), RegistryRevision: 1, RecoveryGeneration: fill[record.UUID](0x03),
		Closure: fill[record.UUID](0x04), ManifestVersion: 1, Admitted: []record.UUID{nodeOldA, nodeA, nodeB, nodeW},
		Volumes:   []record.NormalVolume{{Volume: volA, Generation: fill[record.UUID](0x22), Configuration: fill[record.UUID](0x33), Epoch: 7, Replicas: []record.UUID{nodeOldA, nodeA, nodeB}}},
		Sequencer: launchOld, OwnerPartner: record.Launch{Node: nodeA, Incarnation: fill[record.UUID](0x60)}, FenceLineage: []record.Hash{sha256.Sum256([]byte("fence"))}}
	succ = pred
	succ.Volumes = []record.NormalVolume{pred.Volumes[0]}
	succ.Volumes[0].Epoch, succ.Volumes[0].Configuration = 8, fill[record.UUID](0x34)
	succ.RegistryRevision, succ.Sequencer, succ.OwnerPartner = 2, launchA, launchB
	ph, err := record.NormalAuthorityHash(pred)
	if err != nil {
		t.Fatal(err)
	}
	excl := record.NormalRef{Stream: rc12Stream(nodeOldA), Sequence: 9, Creator: launchOld, Kind: record.NormalCloseKind, SHA256: sha256.Sum256([]byte("excl"))}
	promise = record.TransitionPromise{Transition: testAttempt, PredecessorAuthority: ph, RegistryRevision: 2, Epoch: 8, Term: 3, Exclusions: []record.NormalRef{excl}}
	return pred, succ, promise
}

func rc12Header(t testing.TB) AttemptHeader {
	pred, _, _ := rc12Authorities(t)
	ph, _ := record.NormalAuthorityHash(pred)
	return AttemptHeader{Trigger: TriggerSequencer, Members: []record.UUID{volA, volB}, Predecessors: []record.Hash{ph}}
}

// nodes is the participant side of M1–V1: per-node durable answers that
// survive a controller crash. It implements MaterializeNodes, GraphSource,
// InstallNodes, Activator and SuccessorSource.
type nodes struct {
	mu        sync.Mutex
	t         *testing.T
	succ      Successor
	graph     Graph
	status    map[record.UUID]NodeStatus
	current   map[record.UUID]record.Launch // actual incarnation now running
	appliedOK bool                          // answer receipts with applied maxima only
	views     map[record.UUID]record.Hash
	receipts  map[Key]Receipt
	answers   map[Key]Answer
	frames    map[record.NormalRef][]byte
	held      map[record.UUID][]record.NormalRef // durable frames per node
	sends     map[Key]int
	activated *EtcdRead
	crashOnce map[Key]bool // persist, then fail once (participant-after-persist)
	forbidden func(Key) bool
	// parts answers I3 and V1 at the nodes it names (task 255: real
	// normalnode participants); every other request stays with the fixture.
	parts map[record.UUID]InstallNodes
}

// part returns the participant that answers k at node, if any.
func (n *nodes) part(k Key, node record.UUID) (InstallNodes, bool) {
	p, ok := n.parts[node]
	return p, ok && (k.Code == codeI3 || k.Code == codeV1)
}

func newNodes(t *testing.T) *nodes {
	pred, succ, promise := rc12Authorities(t)
	n := &nodes{t: t, status: map[record.UUID]NodeStatus{}, current: map[record.UUID]record.Launch{nodeA: launchA, nodeB: launchB},
		views: map[record.UUID]record.Hash{}, receipts: map[Key]Receipt{}, answers: map[Key]Answer{}, frames: map[record.NormalRef][]byte{},
		held: map[record.UUID][]record.NormalRef{}, sends: map[Key]int{}, crashOnce: map[Key]bool{}}
	n.graph = Graph{Refs: []record.NormalRef{promise.Exclusions[0]},
		Recovery: record.NormalRecovery{Authority: succ, Predecessors: []record.NormalAuthority{pred}, IssuedThrough: 3,
			Graph:   []record.RecoveryNode{{Frame: promise.Exclusions[0]}},
			Sources: []record.SourceCoverage{{Stream: rc12Stream(nodeW), Holder: launchW, Through: 9, Last: record.NormalRef{Stream: rc12Stream(nodeW), Sequence: 9, Creator: launchW, Kind: record.NormalResultKind}}}}}
	n.graph.Recovery.Graph = append(n.graph.Recovery.Graph, record.RecoveryNode{Frame: n.graph.Recovery.Sources[0].Last})
	n.succ = Successor{Authority: succ, Predecessors: []record.NormalAuthority{pred}, Promise: promise, Recovery: n.graph.Recovery,
		Reports: []record.NormalRef{}, Fences: []record.Hash{}, Expected: []record.Launch{{Node: nodeOldA, Incarnation: fill[record.UUID](0x46)}, launchW},
		Frontends: []record.UUID{nodeA}, OldFrontends: []record.UUID{fill[record.UUID](0xf0)}}
	n.status[nodeA] = NodeStatus{Launch: launchA, Disk: diskA, Ready: true}
	n.status[nodeB] = NodeStatus{Launch: launchB, Disk: diskB, Ready: true}
	return n
}

func (n *nodes) send(k Key) error {
	n.sends[k]++
	if n.forbidden != nil && n.forbidden(k) {
		n.t.Errorf("completed side effect repeated: code %d instance %v", k.Code, k.Instance)
	}
	if n.crashOnce[k] {
		delete(n.crashOnce, k)
		return errCrash
	}
	return nil
}

func (n *nodes) Status(_ context.Context, node record.UUID) (NodeStatus, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.status[node], nil
}

func (n *nodes) Graph(context.Context, record.UUID) (Graph, error) { return n.graph, nil }

func (n *nodes) Successor(context.Context, record.UUID) (Successor, error) { return n.succ, nil }

// append writes one frame durably at a node's own stream.
func (n *nodes) append(to record.Launch, payload any) record.NormalRef {
	seq := uint64(len(n.held[to.Node]) + 1)
	b, err := record.EncodeNormal(record.NormalRecord{Stream: rc12Stream(to.Node), Sequence: seq, Operation: fill[record.UUID](0x70), Creator: to, Payload: payload})
	if err != nil {
		n.t.Fatalf("participant encode: %v", err)
	}
	ref, _ := record.NormalReference(b)
	n.frames[ref], n.held[to.Node] = b, append(n.held[to.Node], ref)
	return ref
}

func (n *nodes) Write(_ context.Context, k Key, to record.Launch, g Graph) (Receipt, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if cur := n.current[to.Node]; cur != to {
		return Receipt{Holder: cur, Durable: g.Refs}, nil
	}
	if _, ok := n.receipts[k]; !ok {
		ref := n.append(to, g.Recovery)
		rc := Receipt{Holder: to, Recovery: &ref, Durable: append(append([]record.NormalRef{}, g.Refs...), ref)}
		if n.appliedOK {
			rc.Durable, rc.Applied = nil, 1<<40
		}
		n.receipts[k] = rc
	}
	if err := n.send(k); err != nil {
		return Receipt{}, err
	}
	return n.receipts[k], nil
}

func (n *nodes) Receipt(_ context.Context, k Key, _ record.Launch) (Receipt, bool, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	rc, ok := n.receipts[k]
	return rc, ok, nil
}

func (n *nodes) View(_ context.Context, k Key, to record.Launch) (record.Hash, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if err := n.send(k); err != nil {
		return record.Hash{}, err
	}
	if d, ok := n.views[to.Node]; ok {
		return d, nil
	}
	return sha256.Sum256([]byte("view at boundary")), nil
}

func (n *nodes) Send(ctx context.Context, k Key, to record.Launch, r InstallRequest) (Answer, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if p, ok := n.part(k, to.Node); ok {
		a, err := p.Send(ctx, k, to, r)
		if err != nil {
			return a, err
		}
		return a, n.send(k)
	}
	if _, ok := n.answers[k]; !ok {
		n.answers[k] = n.answer(to, r)
	}
	if err := n.send(k); err != nil {
		return Answer{}, err
	}
	return n.answers[k], nil
}

func (n *nodes) answer(to record.Launch, r InstallRequest) Answer {
	a := Answer{Launch: to}
	switch {
	case r.Manifest != nil:
		ref := n.append(to, *r.Manifest)
		a.Ref = &ref
	case r.Installation != nil:
		a.Digest, _ = InstallationDigest(*r.Installation) // an error leaves a zero digest, which never verifies
	case r.Frontend != nil:
		a.Digest, a.Attestation = frontendDigest(*r.Frontend, to), sha256.Sum256([]byte("exclusion attestation"))
	case r.Serve != nil:
		ref := *r.Serve
		a.Ref, a.Digest = &ref, serveDigest(ref, to)
	}
	return a
}

func (n *nodes) Answer(ctx context.Context, k Key, to record.Launch) (Answer, bool, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if p, ok := n.part(k, to.Node); ok {
		return p.Answer(ctx, k, to)
	}
	a, ok := n.answers[k]
	return a, ok, nil
}

func (n *nodes) Activate(_ context.Context, attempt record.UUID, owner record.Launch) (EtcdRead, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if err := n.send(Key{Attempt: attempt, Code: codeI4}); err != nil {
		return EtcdRead{}, err
	}
	if n.activated == nil {
		n.activated = &EtcdRead{Key: []byte("/hfs/activations/" + volA.String()), Revision: 7, Value: sha256.Sum256([]byte("activation")), Owner: owner}
	}
	return *n.activated, nil
}

func (n *nodes) Activation(context.Context, record.UUID) (EtcdRead, bool, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.activated == nil {
		return EtcdRead{}, false, nil
	}
	return *n.activated, true, nil
}

// reserving answers D2 with the transitions/<attempt> etcd item the manifest
// needs; every other step goes to the shared fake.
type reserving struct{ *fake }

func reservationEvidence(attempt record.UUID) Evidence {
	loc := binary.BigEndian.AppendUint64([]byte("/hfs/transitions/"+attempt.String()), 41)
	return Evidence{Class: ClassEtcd, Digest: sha256.Sum256([]byte("etcd attempt value")), Locator: loc}
}

func (r reserving) Perform(ctx context.Context, q Request) (Outcome, error) {
	out, err := r.fake.Perform(ctx, q)
	if q.Step.Code == codeD2 && err == nil && out.Hold == Running {
		out.Evidence = []Evidence{reservationEvidence(q.Attempt)}
	}
	return out, err
}

func (r reserving) Verify(ctx context.Context, q Request, ev []Evidence) (bool, error) {
	if q.Step.Code == codeD2 {
		return sameEvidence(ev, []Evidence{reservationEvidence(q.Attempt)}), nil
	}
	return r.fake.Verify(ctx, q, ev)
}

// rc12World runs the controller with the real Materialize and Install.
type rc12World struct {
	*world
	nodes *nodes
}

func newRC12World(t *testing.T) *rc12World {
	w := &rc12World{world: newWorld(t), nodes: newNodes(t)}
	w.nodes.forbidden = func(k Key) bool {
		w.fake.mu.Lock()
		defer w.fake.mu.Unlock()
		return w.fake.forbidden[key{attempt: k.Attempt, code: k.Code, instance: k.Instance}]
	}
	return w
}

func (w *rc12World) config(log *Log) Config {
	cfg := w.world.config(log)
	m, err := NewMaterialize(MaterializeConfig{Log: log, Nodes: w.nodes, Graphs: w.nodes, Candidates: []record.UUID{nodeA, nodeB}})
	if err != nil {
		w.t.Fatal(err)
	}
	in, err := NewInstall(InstallConfig{Log: log, Nodes: w.nodes, Activator: w.nodes, Successors: w.nodes})
	if err != nil {
		w.t.Fatal(err)
	}
	cfg.Discoverer, cfg.Materializer, cfg.Installer = reserving{w.fake}, m, in
	return cfg
}

func (w *rc12World) begin() *Controller {
	w.t.Helper()
	log, err := w.store.Create(context.Background(), testAttempt, launch1, rc12Header(w.t))
	if err != nil {
		w.t.Fatal(err)
	}
	c, err := New(w.config(log))
	if err != nil {
		w.t.Fatal(err)
	}
	return c
}

func (w *rc12World) crash() *Controller {
	w.t.Helper()
	old := w.world.crash() // marks forbidden keys and reloads
	c, err := New(w.config(old.cfg.Log))
	if err != nil {
		w.t.Fatal(err)
	}
	return c
}
