package exit

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"sync"
	"testing"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/emergency/registry"
	"git.buetow.org/homelabfs/internal/fsapi"
	em "git.buetow.org/homelabfs/internal/journal/emergency"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/authz"
)

// The fixtures build one 2.1 registry: cluster 01, run 02, registry 0a,
// members R = {44, 55, 66}, origins S = R + W 77, one closure 99 of volume
// 11, emergency generation 23 (normal generation 22). The designated node
// 44 serves in launch 44/79/7a (A); the recovery-only peer 55/58/59 (B) was
// admitted by an EM15 grant. The exit pair is (A, B); 66 and 77 are barred.

const (
	nodeA = 0x44
	nodeB = 0x55
	nodeC = 0x66
	nodeW = 0x77
)

func id(b byte) em.UUID {
	var u em.UUID
	for i := range u {
		u[i] = b
	}
	return u
}

func rid(b byte) record.UUID { return record.UUID(id(b)) }

func fid(b byte) fsapi.UUID { return fsapi.UUID(id(b)) }

func hash(b byte) [32]byte {
	var h [32]byte
	for i := range h {
		h[i] = b
	}
	return h
}

var volume = id(0x11)

func members() []em.UUID { return []em.UUID{id(nodeA), id(nodeB), id(nodeC)} }
func origins() []em.UUID { return []em.UUID{id(nodeA), id(nodeB), id(nodeC), id(nodeW)} }

func closureKey() em.ClosureKey {
	return em.ClosureKey{Closure: id(0x99), Version: 1, Volumes: []em.UUID{volume}}
}

// secondClosure is closure 9b of volume 12, the extra closure of the
// two-closure world.
func secondClosure() em.ClosureKey {
	return em.ClosureKey{Closure: id(0x9b), Version: 1, Volumes: []em.UUID{id(0x12)}}
}

func scopeOf(ks []em.ClosureKey) em.Scope { return em.Scope{Closures: slices.Clone(ks)} }

func volumesOf(ks []em.ClosureKey) []em.UUID {
	var out []em.UUID
	for _, k := range ks {
		out = append(out, k.Volumes...)
	}
	slices.SortFunc(out, compareUUID)
	return out
}

func budgetOf(ks []em.ClosureKey) em.Budget {
	b := em.Budget{
		TotalBytes:   uint64(1000 * len(volumesOf(ks))),
		ReserveBytes: 10, QueueBytes: 10, GraphBytes: 10, ArchiveBytes: 10, StagingBytes: 10,
		Deadline: em.Time{Seconds: 1700000900},
	}
	for _, v := range volumesOf(ks) {
		b.PerVolume = append(b.PerVolume, em.VolumeBudget{Volume: v, Ceiling: 500, StopAt: 400, Reserve: 50})
	}
	return b
}

func coordination() em.Coordination {
	return em.Coordination{Lineage: id(0x0c), Predecessors: []em.UUID{id(0x0b)}, ConfigurationSHA256: hash(0xcf)}
}

func launch(node, inc, l byte) em.NodeLaunch {
	return em.NodeLaunch{Node: id(node), Incarnation: id(inc), Launch: id(l)}
}

var (
	launchA = launch(nodeA, 0x79, 0x7a)
	launchB = launch(nodeB, 0x58, 0x59)
)

func genesis(ks []em.ClosureKey) em.Control {
	return em.Control{Registry: id(0x0a), Cluster: id(1), Run: id(2), Revision: 1,
		Transition: id(0x30), Generation: id(0x22), Designated: id(nodeA), Phase: em.PhaseEnrolled,
		Scope: scopeOf(ks), Coordination: coordination(), Budget: budgetOf(ks)}
}

func guard() registry.Guard { return registry.Guard{Revision: 3, SHA256: hash(0x9a)} }

// Normal3 predecessor history of a volume (epoch 7).

func stream3(v em.UUID, origin byte) record.OriginStream {
	return record.OriginStream{Cluster: rid(1), Volume: record.UUID(v), Generation: rid(0x22),
		Configuration: rid(0x33), Epoch: 7, Origin: rid(origin), Journal: rid(origin + 1)}
}

func nref(v em.UUID, l record.Launch, seq uint64, kind uint16) record.NormalRef {
	h := sha256.Sum256(fmt.Appendf(nil, "%x/%x/%d/%d", v, l.Node, seq, kind))
	return record.NormalRef{Stream: stream3(v, l.Node[0]), Sequence: seq, Creator: l, Kind: kind, SHA256: record.Hash(h)}
}

func cut3(v em.UUID) em.Cut {
	seq := record.Launch{Node: rid(nodeA), Incarnation: rid(0x46)}
	return em.Cut{Tag: em.CutNormal3, Selected: record.SelectedRef{
		Slot:        record.OrderedSlot{Authority: record.Hash(hash(0xa1)), Sequencer: seq, Serial: 2},
		Certificate: nref(v, seq, 9, record.NormalSelectionKind),
	}}
}

// history3 is the normal3 predecessor history of volume v.
func history3(v em.UUID) em.History3 {
	last := nref(v, record.Launch{Node: rid(nodeW), Incarnation: rid(0x78)}, 10, record.NormalChoiceKind)
	return em.History3{Volume: v, Selected: cut3(v), Sources: []record.SourceCut{
		{Stream: stream3(v, nodeW), Anchor: 1, Through: 10, Last: &last}}}
}

// ePos is a position of volume 11's emergency stream; ePosOf of volume v's.
func ePos(seq uint64) em.Position { return ePosOf(volume, seq) }

func ePosOf(v em.UUID, seq uint64) em.Position {
	return em.Position{Volume: v, Generation: id(0x23), Configuration: id(0x34), Epoch: 8, Sequence: seq}
}

// fakePolicy is the coordination policy observation the registry reads.
type fakePolicy struct {
	mu  sync.Mutex
	obs em.PolicyObservation
}

func (p *fakePolicy) ObservePolicy(context.Context) (em.PolicyObservation, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.obs, nil
}

func (p *fakePolicy) emergency() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.obs.Mode = em.PolicyModeEmergency
	p.obs.ModificationRevision++
}

type acceptApprovals struct{}

func (acceptApprovals) VerifyApproval(em.Approval, em.Plan) error { return nil }

func clusterConfig() cluster.Config { return clusterConfigOf(volumesOf([]em.ClosureKey{closureKey()})) }

func clusterConfigOf(vols []em.UUID) cluster.Config {
	c := cluster.Config{Cluster: fid(1), Revision: 1, Nodes: []cluster.Node{
		{ID: fid(nodeA), Admission: cluster.Admitted, Addresses: []netip.Addr{netip.MustParseAddr("127.0.0.2")}},
		{ID: fid(nodeB), Admission: cluster.Admitted, Addresses: []netip.Addr{netip.MustParseAddr("127.0.0.3")}},
		{ID: fid(nodeC), Admission: cluster.Admitted, Addresses: []netip.Addr{netip.MustParseAddr("127.0.0.4")}},
	}}
	for _, v := range vols {
		c.Volumes = append(c.Volumes, cluster.Volume{ID: fsapi.UUID(v), History: cluster.History{Generation: fid(6), Configuration: fid(7), Epoch: 1, CoordinatorTerm: 1},
			Members: []cluster.Member{{Node: fid(nodeA), Role: cluster.Primary}, {Node: fid(nodeB), Role: cluster.Sync}, {Node: fid(nodeC), Role: cluster.Async}}})
	}
	return c
}

// errCrash is an injected crash of the controller host.
var errCrash = errors.New("exit test: injected crash")

// crasher fails the target-th crash point once; point counts every point.
// A CAS point (the guard read right before a registry CAS) with loseCAS set
// instead lets the CAS write its record and frontier and fails replacing
// CURRENT, as a crash after the durable frontier would.
type crasher struct {
	mu      sync.Mutex
	n       int
	target  int
	loseCAS bool
	host    *registry.MemStore
	hitCAS  bool
}

func (c *crasher) point() error { return c.at(false) }

func (c *crasher) at(cas bool) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.n++
	if c.n != c.target {
		return nil
	}
	c.hitCAS = cas
	if cas && c.loseCAS {
		c.host.FailPointerAfter(registry.CurrentName, 0)
		return nil
	}
	return errCrash
}

func (c *crasher) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.n
}

type crashGuards struct{ w *world }

func (g crashGuards) Guard(context.Context) (registry.Guard, error) {
	if err := g.w.crash.at(true); err != nil {
		return registry.Guard{}, err
	}
	return guard(), nil
}

// fakeIntent is the step-1 reservation/deny-default and the freeze.
type fakeIntent struct {
	w                  *world
	mu                 sync.Mutex
	reserved, frozen   map[em.UUID]bool
	reserveErr, frzErr error
}

func (f *fakeIntent) Reserve(_ context.Context, exit em.UUID, _ em.Scope) error {
	if err := f.w.crash.point(); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.reserveErr != nil {
		return f.reserveErr
	}
	f.reserved[exit] = true
	return nil
}

func (f *fakeIntent) Freeze(_ context.Context, exit em.UUID, _ em.Scope) error {
	if err := f.w.crash.point(); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.frzErr != nil {
		return f.frzErr
	}
	f.frozen[exit] = true
	return nil
}

// checkpointAtF is the kind-10 checkpoint of closure k (one volume) at F
// (checkpoint c1 for closure 99).
func checkpointAtF(k em.ClosureKey, control em.ObjectRef) em.Checkpoint {
	v, cid := k.Volumes[0], id(k.Closure[0]+0x28)
	return em.Checkpoint{
		Checkpoint: cid, Cluster: id(1), Generation: id(0x23), Closure: k,
		Authorities: []em.AuthorityRef{eAuthority(v)},
		Committed:   []em.Position{ePosOf(v, 5)}, Applied: []em.Position{ePosOf(v, 5)},
		Visibility: em.Visibility{Affinity: em.AffinityRef{Closure: k.Closure, ManifestVersion: 1, ManifestSHA256: hash(0xcc)}, Generation: 1},
		Catalogs:   []em.File{{Role: em.FileCatalog, Home: v, ID: cid, Length: 2048, SHA256: hash(0xd2)}},
		Control:    control, Namespaces: []em.Namespace{{Registry: id(0x0a), Serial: 1}},
	}
}

func eAuthority(v em.UUID) em.AuthorityRef {
	return em.AuthorityRef{Tag: em.AuthorityEmergency, VolumeID: v,
		Emergency: em.ObjectRef{Kind: em.KindEmergencyAuthority, Length: 637, SHA256: hash(0xe1)}}
}

type fakeCutter struct {
	w   *world
	err error
	mut func(*Capture) // applied to every capture while set
}

func (f *fakeCutter) Capture(_ context.Context, _ em.UUID, _ em.Plan, k em.ClosureKey) (Capture, error) {
	if err := f.w.crash.point(); err != nil {
		return Capture{}, err
	}
	if f.err != nil {
		return Capture{}, f.err
	}
	ck := checkpointAtF(k, f.w.activeRef)
	b, err := em.EncodeCheckpointObject(ck, minor)
	if err != nil {
		return Capture{}, err
	}
	cp := Capture{Closure: k, Cut: slices.Clone(ck.Committed), Authorities: ck.Authorities, Checkpoint: b}
	if f.mut != nil {
		f.mut(&cp)
	}
	return cp, nil
}

// pairNet dispatches Pair calls to the participants by node, with crash
// points before each call and after it (a lost reply), and per-node
// one-shot faults and answer mutators.
type pairNet struct {
	w      *world
	mu     sync.Mutex
	nodes  map[em.UUID]*Participant
	down   map[em.UUID]bool
	mutate map[em.UUID]func(*em.PairReceipt)
	instMu map[em.UUID]func(*InstallAnswer)
	reqMu  map[em.UUID]func(*InstallRequest) // applied before delivery
	// failCommit fails every Commit while set.
	failCommit bool
}

func (n *pairNet) node(to em.NodeLaunch) (*Participant, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.down[to.Node] {
		return nil, fmt.Errorf("node %x unreachable", to.Node[:1])
	}
	return n.nodes[to.Node], nil
}

func (n *pairNet) call(to em.NodeLaunch, f func(*Participant) error) error {
	if err := n.w.crash.point(); err != nil {
		return err
	}
	p, err := n.node(to)
	if err != nil {
		return err
	}
	if err := f(p); err != nil {
		return err
	}
	return n.w.crash.point()
}

func (n *pairNet) Hold(ctx context.Context, r HoldRequest) (em.PairReceipt, error) {
	var rc em.PairReceipt
	err := n.call(r.To, func(p *Participant) (err error) { rc, err = p.Hold(ctx, r); return err })
	if m := n.mutate[r.To.Node]; m != nil && err == nil {
		m(&rc)
	}
	return rc, err
}

func (n *pairNet) Install(ctx context.Context, r InstallRequest) (InstallAnswer, error) {
	if m := n.reqMu[r.To.Node]; m != nil {
		m(&r)
	}
	var a InstallAnswer
	err := n.call(r.To, func(p *Participant) (err error) { a, err = p.Install(ctx, r); return err })
	if m := n.instMu[r.To.Node]; m != nil && err == nil {
		m(&a)
	}
	return a, err
}

func (n *pairNet) Commit(ctx context.Context, r CommitRequest) error {
	if n.failCommit {
		return fmt.Errorf("node %x unreachable", r.To.Node[:1])
	}
	return n.call(r.To, func(p *Participant) error { return p.Commit(ctx, r) })
}

func (n *pairNet) Release(ctx context.Context, to em.NodeLaunch, exit em.UUID) error {
	return n.call(to, func(p *Participant) error { return p.Release(ctx, to, exit) })
}

// crashLineage adds crash points around a Lineage.
type crashLineage struct {
	w *world
	l Lineage
}

func (c crashLineage) Rebuild(ctx context.Context, r RebuildRequest) (Rebuilt, error) {
	if err := c.w.crash.point(); err != nil {
		return Rebuilt{}, err
	}
	out, err := c.l.Rebuild(ctx, r)
	if err != nil {
		return out, err
	}
	return out, c.w.crash.point()
}

func (c crashLineage) Activate(ctx context.Context, r ActivateRequest) error {
	if err := c.w.crash.point(); err != nil {
		return err
	}
	if err := c.l.Activate(ctx, r); err != nil {
		return err
	}
	return c.w.crash.point()
}

func (c crashLineage) Check(ctx context.Context, r ActivateRequest) error {
	if err := c.w.crash.point(); err != nil {
		return err
	}
	return c.l.Check(ctx, r)
}

// seeder and truster are the successor A's fresh sequencer and verifier.
type seeder struct{ calls int }

func (s *seeder) SeedReplacedA([]record.NormalAuthority, []record.SourceCoverage) error {
	s.calls++
	return nil
}

type truster struct{}

func (truster) Trust(record.SelectedRef) error { return nil }

// oracle is the gate-release oracle: every ServingReady must find the
// registry at EXIT_COMMITTED and both pair nodes holding EXIT_COMMITTED.
type oracle struct {
	w          *world
	mu         sync.Mutex
	ready      []em.NodeLaunch
	violations []string
}

func (o *oracle) observe(l em.NodeLaunch) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.ready = append(o.ready, l)
	cur, _, err := o.w.reg.Current()
	if err != nil || cur.Phase != em.PhaseExitCommitted {
		o.violations = append(o.violations, fmt.Sprintf("ServingReady of %x before the EXIT_COMMITTED record (%v)", l.Node[:1], err))
	}
	for _, node := range []em.UUID{id(nodeA), id(nodeB)} {
		s, err := o.w.stores[node].Load(context.Background())
		if err != nil || s.Committed == nil {
			o.violations = append(o.violations, fmt.Sprintf("ServingReady of %x before node %x holds EXIT_COMMITTED", l.Node[:1], node[:1]))
		}
	}
}

func (o *oracle) check(t *testing.T) {
	t.Helper()
	o.mu.Lock()
	defer o.mu.Unlock()
	for _, v := range o.violations {
		t.Error(v)
	}
}

func (o *oracle) readyCount() int {
	o.mu.Lock()
	defer o.mu.Unlock()
	return len(o.ready)
}

// world is one simulated cluster at EMERGENCY_ACTIVE with B admitted.
type world struct {
	t           *testing.T
	host, audit *registry.MemStore
	key         ed25519.PrivateKey
	policy      *fakePolicy
	reg         *registry.Registry
	steps       *MemStepStore
	lineage     *MemLineage
	intent      *fakeIntent
	cutter      *fakeCutter
	net         *pairNet
	crash       *crasher
	oracle      *oracle
	stores      map[em.UUID]*MemNodeStore
	authz       map[em.UUID]*authz.Authorizer
	seed        *seeder
	activeRef   em.ObjectRef // the EMERGENCY_ACTIVE record after the admit
	now         em.Time
	closures    []em.ClosureKey // the scope, sorted by closure
}

func newWorld(t *testing.T) *world { return newWorldOf(t, closureKey()) }

// newWorldOf is the world whose scope is closures ks (sorted by closure).
func newWorldOf(t *testing.T, ks ...em.ClosureKey) *world {
	t.Helper()
	seed := sha256.Sum256([]byte("homelabfs exit test key"))
	w := &world{t: t, host: registry.NewMemStore(), audit: registry.NewMemStore(), key: ed25519.NewKeyFromSeed(seed[:]),
		policy: &fakePolicy{obs: em.PolicyObservation{RegistryRevision: 5, ModificationRevision: 41,
			PolicySHA256: hash(0xbe), Source: em.ObservationLinearizable, Mode: em.PolicyModeNormal}},
		steps: NewMemStepStore(), stores: map[em.UUID]*MemNodeStore{},
		authz: map[em.UUID]*authz.Authorizer{}, seed: &seeder{}, now: em.Time{Seconds: 1700000100}, closures: ks}
	w.oracle = &oracle{w: w}
	w.crash = &crasher{host: w.host}
	w.intent = &fakeIntent{w: w, reserved: map[em.UUID]bool{}, frozen: map[em.UUID]bool{}}
	w.cutter = &fakeCutter{w: w}
	w.net = &pairNet{w: w, nodes: map[em.UUID]*Participant{}, down: map[em.UUID]bool{},
		mutate: map[em.UUID]func(*em.PairReceipt){}, instMu: map[em.UUID]func(*InstallAnswer){},
		reqMu: map[em.UUID]func(*InstallRequest){}}
	lin, err := NewMemLineage(MemLineageConfig{Lineage: id(0x0d), Registry: clusterConfigOf(volumesOf(ks))})
	if err != nil {
		t.Fatal(err)
	}
	w.lineage = lin
	reg, err := registry.Enroll(t.Context(), w.regConfig(), genesis(ks), registry.Guard{Revision: 1, SHA256: hash(0x9a)})
	if err != nil {
		t.Fatal(err)
	}
	w.reg = reg
	w.activate()
	w.admit()
	for _, l := range []em.NodeLaunch{launchA, launchB} {
		w.stores[l.Node] = &MemNodeStore{}
		w.startNode(l)
	}
	return w
}

func (w *world) regConfig() registry.Config {
	return registry.Config{
		Enrollment: registry.Enrollment{Registry: id(0x0a), Cluster: id(1), Run: id(2), Minor: em.Minor21,
			KeyID: id(0x5e), PublicKey: w.key.Public().(ed25519.PublicKey)},
		HostBoot: id(0x63), Host: w.host, Audit: w.audit, Signer: w.key,
		Approvals: acceptApprovals{}, Policy: w.policy,
	}
}

// startNode (re)starts a pair node's participant in launch l over its
// durable store, with a fresh authorizer (RAM state is lost on restart).
func (w *world) startNode(l em.NodeLaunch) *Participant {
	w.t.Helper()
	az, err := authz.New(rlaunch(l))
	if err != nil {
		w.t.Fatal(err)
	}
	w.authz[l.Node] = az
	p, err := NewParticipant(ParticipantConfig{Self: l, Store: w.stores[l.Node], Authz: az, Sequencer: w.seed,
		Verifier: truster{}, Ready: w.oracle.observe})
	if err != nil {
		w.t.Fatal(err)
	}
	w.net.mu.Lock()
	w.net.nodes[l.Node] = p
	w.net.mu.Unlock()
	return p
}

func (w *world) participant(node byte) *Participant {
	w.net.mu.Lock()
	defer w.net.mu.Unlock()
	return w.net.nodes[id(node)]
}

func (w *world) config() Config {
	return Config{Registry: w.reg, Objects: w.host, RegistryID: id(0x0a), Guards: crashGuards{w},
		Reserver: w.intent, Freezer: w.intent, Cutter: w.cutter, Pair: w.net,
		Lineage: crashLineage{w, w.lineage}, Steps: w.steps, Now: func() em.Time { return w.now }}
}

func (w *world) controller() *Controller {
	w.t.Helper()
	c, err := New(w.config())
	if err != nil {
		w.t.Fatal(err)
	}
	return c
}

// reopenRegistry reloads the registry from its stores (a host restart).
func (w *world) reopenRegistry() {
	w.t.Helper()
	reg, err := registry.Open(w.t.Context(), w.regConfig())
	if err != nil {
		w.t.Fatal(err)
	}
	w.reg = reg
}

func (w *world) current() (em.Control, em.ObjectRef) {
	w.t.Helper()
	c, ref, err := w.reg.Current()
	if errors.Is(err, registry.ErrPending) {
		if err := w.reg.Reconcile(w.t.Context()); err != nil {
			w.t.Fatal(err)
		}
		c, ref, err = w.reg.Current()
	}
	if err != nil {
		w.t.Fatal(err)
	}
	return c, ref
}

func mustRef(t *testing.T, b []byte) em.ObjectRef {
	t.Helper()
	r, err := registry.ObjectRefOf(b)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// planSpec selects one 2.1 Plan of the fixture cluster.
type planSpec struct {
	transition byte
	action     em.Action
	generation byte // the plan's generation (default 23)
	peer       *em.NodeLaunch
	proposed   []em.NodeLaunch
	mut        func(*em.Plan)
}

// plan builds the plan extending the current record, and its approval.
func (w *world) plan(s planSpec) (planObj, approvalObj []byte) {
	w.t.Helper()
	_, cur := w.current()
	if s.generation == 0 {
		s.generation = 0x23
	}
	var preds []em.PredecessorAuthority
	var hist []em.History3
	for _, v := range volumesOf(w.closures) {
		preds = append(preds, em.PredecessorAuthority{Volume: v, Authority: em.AuthorityRef{Tag: em.AuthorityNormal3,
			VolumeID: v, Normal3: em.NormalObjectRef{Kind: em.NormalObjectAuthority, Length: 404, SHA256: hash(0xa9)}}})
		hist = append(hist, history3(v))
	}
	obs, _ := w.policy.ObservePolicy(w.t.Context())
	p := em.Plan{
		Cluster: id(1), Run: id(2), Transition: id(s.transition), Action: s.action,
		ExpectedControl: cur, Generation: id(s.generation), Designated: id(nodeA), Scope: scopeOf(w.closures),
		Predecessors3: hist,
		Members:       members(), Origins: origins(),
		PolicySHA256: hash(0xb1), EnrollmentSHA256: hash(0xb2), VerifierSHA256: hash(0xb3),
		ProposedLaunches: s.proposed, FencePredecessors: preds,
		Peer: s.peer, Coordination: coordination(), Observed: obs, Budget: budgetOf(w.closures), RequiredFeatures: em.PlanFeatures21,
	}
	if s.mut != nil {
		s.mut(&p)
	}
	pb, err := em.EncodePlanObject(p, em.Minor21)
	if err != nil {
		w.t.Fatal(err)
	}
	a := em.Approval{Registry: id(0x0a), Cluster: id(1), Transition: p.Transition, Plan: mustRef(w.t, pb), Action: s.action,
		Approver: em.Principal{Realm: id(0x70), Subject: []byte("recovery-admin")}, AdminHost: id(0x71),
		AdminBoot: id(0x72), UID: 1001, Connection: id(0x73), PolicySHA256: hash(0xb1), Nonce: id(s.transition),
		NotBefore: em.Time{Seconds: 1700000000}, NotAfter: em.Time{Seconds: 1700000600}, AuditOrdinal: 1,
		KeyID: id(0x5e)}
	ab, err := em.EncodeApprovalObject(a)
	if err != nil {
		w.t.Fatal(err)
	}
	return pb, ab
}

func (w *world) cas(p registry.Proposal) {
	w.t.Helper()
	if _, err := w.reg.CAS(w.t.Context(), p); err != nil {
		w.t.Fatalf("CAS to phase %d revision %d: %v", p.Next.Phase, p.Next.Revision, err)
	}
}

// activate drives the registry from ENROLLED to EMERGENCY_ACTIVE with A as
// the designated current launch (the EM12 phases, without their evidence).
func (w *world) activate() {
	w.t.Helper()
	c, ref := w.current()
	pb, ab := w.plan(planSpec{transition: 0x03, action: em.ActionActivate, proposed: []em.NodeLaunch{launchA}})
	pref, aref := mustRef(w.t, pb), mustRef(w.t, ab)
	next := c
	next.Revision, next.Previous = c.Revision+1, &ref
	next.Transition, next.Generation = id(0x03), id(0x23)
	next.Phase, next.Plan, next.Approval, next.NamespaceSerial = em.PhaseIntent, &pref, &aref, 1
	w.cas(registry.Proposal{Expected: ref, Next: next, Guard: guard(), Objects: [][]byte{pb, ab}})
	w.policy.emergency()
	for ph := em.PhaseExcluding; ph <= em.PhaseEmergencyActive; ph++ {
		c, ref := w.current()
		next := c
		next.Revision, next.Previous, next.Phase = c.Revision+1, &ref, ph
		if ph == em.PhaseEmergencyActive {
			cur := launchA
			next.Current = &cur
		}
		w.cas(registry.Proposal{Expected: ref, Next: next, Guard: guard()})
	}
}

// admit publishes the EM15 recovery-only grant of B.
func (w *world) admit() {
	w.t.Helper()
	c, ref := w.current()
	peer := launchB
	pb, ab := w.plan(planSpec{transition: 0x04, action: em.ActionAdmit, peer: &peer, proposed: []em.NodeLaunch{launchA}})
	pref, aref := mustRef(w.t, pb), mustRef(w.t, ab)
	g := em.Grant{Registry: id(0x0a), Cluster: id(1), Generation: id(0x23), Grant: id(0x6a), Predecessor: ref,
		Plan: pref, Approval: aref, Role: em.GrantRecoveryOnly, Launch: launchB, Scope: scopeOf(w.closures), Source: id(nodeA),
		Capabilities: em.CapRecoveryReceive | em.CapRecoveryReport, SessionRevision: 1, Staging: id(0x5c), Budget: budgetOf(w.closures)}
	gb, err := em.EncodeGrantObject(g, em.Minor21)
	if err != nil {
		w.t.Fatal(err)
	}
	next := c
	next.Revision, next.Previous, next.Transition, next.Plan, next.Approval = c.Revision+1, &ref, id(0x04), &pref, &aref
	next.Grants = []em.ObjectRef{mustRef(w.t, gb)}
	w.cas(registry.Proposal{Expected: ref, Next: next, Guard: guard(), Objects: [][]byte{pb, ab, gb}})
	_, w.activeRef = w.current()
}

// exitRequest is the exit plan (transition 05) of the pair (A, B).
func (w *world) exitRequest(mut ...func(*em.Plan)) Request {
	w.t.Helper()
	peer := launchB
	s := planSpec{transition: 0x05, action: em.ActionExit, peer: &peer, proposed: []em.NodeLaunch{launchA, launchB}}
	if len(mut) > 0 {
		s.mut = mut[0]
	}
	pb, ab := w.plan(s)
	return Request{Plan: pb, Approval: ab}
}

// start starts the exit and fails the test on error.
func (w *world) start(c *Controller) {
	w.t.Helper()
	if err := c.Start(w.t.Context(), w.exitRequest()); err != nil {
		w.t.Fatalf("start: %v", err)
	}
}

func (w *world) phase() em.Phase {
	c, _ := w.current()
	return c.Phase
}

func wantErr(t *testing.T, err, target error) {
	t.Helper()
	if !errors.Is(err, target) {
		t.Fatalf("error %v, want %v", err, target)
	}
}

// gatesClosed: no ServingReady anywhere, and the oracle saw no violation.
func (w *world) gatesClosed() {
	w.t.Helper()
	if n := w.oracle.readyCount(); n != 0 {
		w.t.Fatalf("%d ServingReady while the exit is incomplete", n)
	}
	for _, node := range []byte{nodeA, nodeB} {
		if p := w.participant(node); p.Serving() {
			w.t.Fatalf("node %x serving while the exit is incomplete", node)
		}
	}
	w.oracle.check(w.t)
}
