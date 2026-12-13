package admit

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"errors"
	"net/netip"
	"slices"
	"sync"
	"testing"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/emergency/gate"
	"git.buetow.org/homelabfs/internal/emergency/registry"
	"git.buetow.org/homelabfs/internal/fsapi"
	em "git.buetow.org/homelabfs/internal/journal/emergency"
)

// The fixtures build one 2.0 registry (as internal/emergency/registry's):
// cluster 01, run 02, registry 0a, members 44 (designated survivor, current
// launch 44/79/7a), 55 (the recovery-only peer, old launch 55/88/89, new
// launch 55/58/59) and 66 (always barred), one closure 99 of volume 11,
// emergency generation 23.

const (
	nodeA = 0x44
	nodeB = 0x55
	nodeC = 0x66
)

// volume is the one volume of closure 99. The baseline test replaces it
// with the simulated world's volume before it builds its fixture.
var volume = id(0x11)

func id(b byte) em.UUID {
	var u em.UUID
	for i := range u {
		u[i] = b
	}
	return u
}

func fid(b byte) fsapi.UUID { return fsapi.UUID(id(b)) }

func hash(b byte) [32]byte {
	var h [32]byte
	for i := range h {
		h[i] = b
	}
	return h
}

func members() []em.UUID { return []em.UUID{id(nodeA), id(nodeB), id(nodeC)} }

func closureKey() em.ClosureKey {
	return em.ClosureKey{Closure: id(0x99), Version: 1, Volumes: []em.UUID{volume}}
}

func scope() em.Scope { return em.Scope{Closures: []em.ClosureKey{closureKey()}} }

func budget() em.Budget {
	return em.Budget{
		TotalBytes:   1000,
		PerVolume:    []em.VolumeBudget{{Volume: volume, Ceiling: 500, StopAt: 400, Reserve: 50}},
		ReserveBytes: 10, QueueBytes: 10, GraphBytes: 10, ArchiveBytes: 10, StagingBytes: 10,
		Deadline: em.Time{Seconds: 1700000900},
	}
}

func coordination() em.Coordination {
	return em.Coordination{Lineage: id(0x0c), Predecessors: []em.UUID{id(0x0b)}, ConfigurationSHA256: hash(0xcf)}
}

func launch(node, inc, l byte) em.NodeLaunch {
	return em.NodeLaunch{Node: id(node), Incarnation: id(inc), Launch: id(l)}
}

var (
	survivor  = launch(nodeA, 0x79, 0x7a)
	oldPeer   = launch(nodeB, 0x88, 0x89)
	peerNew   = launch(nodeB, 0x58, 0x59)
	peerNewer = launch(nodeB, 0x5a, 0x5b)
)

func pos(gen byte, seq uint64) em.Position {
	return em.Position{Volume: volume, Generation: id(gen), Configuration: id(0x33), Epoch: 7, Sequence: seq}
}

// pin is the n-th suffix frame of the selected history: its exact bytes and
// the v1 RecordRef the admit plan pins.
func pin(n uint64) ([]byte, em.RecordRef) {
	frame := []byte{'f', 'r', 'a', 'm', 'e', byte(n)}
	return frame, em.RecordRef{Encoding: em.EncodingV1, Protection: em.ProtectionNormal, Frame: em.FrameRefV1{
		StreamKind: em.StreamOwner, Position: pos(0x22, n), SHA256: sha256.Sum256(frame)}}
}

func genesis() em.Control {
	return em.Control{Registry: id(0x0a), Cluster: id(1), Run: id(2), Revision: 1,
		Transition: id(0x30), Generation: id(0x22), Designated: id(nodeA), Phase: em.PhaseEnrolled,
		Scope: scope(), Coordination: coordination(), Budget: budget()}
}

func guard(rev uint64) registry.Guard { return registry.Guard{Revision: rev, SHA256: hash(0x9a)} }

type fixedGuard struct{}

func (fixedGuard) Guard(context.Context) (registry.Guard, error) { return guard(1), nil }

// fakeCoord is the coordination policy: the observation the registry reads
// and the etcd emergency mirror the gate reads. It implements Mirror.
type fakeCoord struct {
	mu     sync.Mutex
	obs    em.PolicyObservation
	policy coord.Policy
	fail   error
}

func clusterConfig() cluster.Config {
	return cluster.Config{Cluster: fid(1), Revision: 1, Nodes: []cluster.Node{
		{ID: fid(nodeA), Admission: cluster.Admitted, Addresses: []netip.Addr{netip.MustParseAddr("127.0.0.2")}},
		{ID: fid(nodeB), Admission: cluster.Admitted, Addresses: []netip.Addr{netip.MustParseAddr("127.0.0.3")}},
		{ID: fid(nodeC), Admission: cluster.Admitted, Addresses: []netip.Addr{netip.MustParseAddr("127.0.0.4")}},
	}, Volumes: []cluster.Volume{{ID: fsapi.UUID(volume), History: cluster.History{Generation: fid(6), Configuration: fid(7), Epoch: 1, CoordinatorTerm: 1},
		Members: []cluster.Member{{Node: fid(nodeA), Role: cluster.Primary}, {Node: fid(nodeB), Role: cluster.Sync}, {Node: fid(nodeC), Role: cluster.Async}}}}}
}

func newCoord() *fakeCoord {
	return &fakeCoord{obs: em.PolicyObservation{RegistryRevision: 5, ModificationRevision: 41,
		PolicySHA256: hash(0xbe), Source: em.ObservationLinearizable, Mode: em.PolicyModeNormal},
		policy: coord.Policy{Format: 1, Registry: clusterConfig(), Mode: coord.Normal}}
}

func (p *fakeCoord) ObservePolicy(context.Context) (em.PolicyObservation, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.obs, nil
}

func (p *fakeCoord) emergency() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.obs.Mode = em.PolicyModeEmergency
	p.obs.ModificationRevision++
	p.policy.Mode, p.policy.EmergencyGeneration, p.policy.ServingNode = coord.Emergency, fid(0x23), fid(nodeA)
}

func (p *fakeCoord) failNext(err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.fail = err
}

func (p *fakeCoord) takeFail() error {
	err := p.fail
	p.fail = nil
	return err
}

// Grant implements Mirror: list the grantee for every scope volume.
func (p *fakeCoord) Grant(_ context.Context, g em.Grant) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := p.takeFail(); err != nil {
		return err
	}
	node := fsapi.UUID(g.Launch.Node)
	p.policy.Recovery = slices.DeleteFunc(p.policy.Recovery, func(r coord.RecoveryPeer) bool { return r.Node == node })
	peer := coord.RecoveryPeer{Node: node}
	for _, k := range g.Scope.Closures {
		for _, v := range k.Volumes {
			peer.Volumes = append(peer.Volumes, fsapi.UUID(v))
		}
	}
	p.policy.Recovery = append(p.policy.Recovery, peer)
	p.obs.ModificationRevision++
	return nil
}

// Revoke implements Mirror: remove the grantee.
func (p *fakeCoord) Revoke(_ context.Context, g em.Grant) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := p.takeFail(); err != nil {
		return err
	}
	node := fsapi.UUID(g.Launch.Node)
	p.policy.Recovery = slices.DeleteFunc(p.policy.Recovery, func(r coord.RecoveryPeer) bool { return r.Node == node })
	p.obs.ModificationRevision++
	return nil
}

func (p *fakeCoord) mirror(context.Context) (*coord.Policy, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	c := p.policy
	c.Recovery = slices.Clone(p.policy.Recovery)
	return &c, nil
}

type acceptApprovals struct{}

func (acceptApprovals) VerifyApproval(em.Approval, em.Plan) error { return nil }

// recCloser records the endpoint calls of gate.Authorizer.Install.
type recCloser struct {
	mu   sync.Mutex
	pins map[fsapi.UUID]fsapi.UUID
	log  []fsapi.UUID
}

func (c *recCloser) Revoke(peer fsapi.UUID) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.log = append(c.log, peer)
}

func (c *recCloser) ExpectIncarnation(peer, inc fsapi.UUID) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.pins == nil {
		c.pins = map[fsapi.UUID]fsapi.UUID{}
	}
	c.pins[peer] = inc
	c.log = append(c.log, peer)
	return nil
}

func (c *recCloser) pinned(peer byte) fsapi.UUID {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.pins[fid(peer)]
}

func (c *recCloser) closes() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.log)
}

// failing wraps a step interface and fails its next call once.
type failingSessions struct {
	Sessions
	fail error
}

func (f *failingSessions) Install(ctx context.Context, control []byte, objects map[em.ObjectRef][]byte) error {
	if err := f.fail; err != nil {
		f.fail = nil
		return err
	}
	return f.Sessions.Install(ctx, control, objects)
}

type failingPins struct {
	Pins
	fail error
}

func (f *failingPins) Hold(ctx context.Context, grant em.UUID, pins []em.RecordRef) error {
	if err := f.fail; err != nil {
		f.fail = nil
		return err
	}
	return f.Pins.Hold(ctx, grant, pins)
}

// world is one survivor: its registry, coordination, gate and controller.
type world struct {
	t           *testing.T
	host, audit *registry.MemStore
	key         ed25519.PrivateKey
	coord       *fakeCoord
	reg         *registry.Registry
	auth        *gate.Authorizer
	closer      *recCloser
	sessions    *failingSessions
	pins        *failingPins
	now         em.Time
	ctl         *Controller
}

func newWorld(t *testing.T) *world {
	t.Helper()
	seed := sha256.Sum256([]byte("homelabfs admit test key"))
	w := &world{t: t, host: registry.NewMemStore(), audit: registry.NewMemStore(), key: ed25519.NewKeyFromSeed(seed[:]),
		coord: newCoord(), closer: &recCloser{}, now: em.Time{Seconds: 1700000100}}
	reg, err := registry.Enroll(t.Context(), w.regConfig(), genesis(), guard(1))
	if err != nil {
		t.Fatal(err)
	}
	w.reg = reg
	w.activate()
	w.auth, err = gate.New(gate.Config{Local: cluster.Identity{Cluster: fid(1), Node: fid(nodeA), Incarnation: fsapi.UUID(survivor.Incarnation)},
		Peers: []fsapi.UUID{fid(nodeB), fid(nodeC)}})
	if err != nil {
		t.Fatal(err)
	}
	w.pins = &failingPins{Pins: NewMemPins()}
	w.sessions = &failingSessions{Sessions: GateSessions{Authorizer: w.auth, Closer: w.closer, Mirror: w.coord.mirror, Minor: em.Minor20}}
	w.restartController()
	return w
}

func (w *world) regConfig() registry.Config {
	return registry.Config{
		Enrollment: registry.Enrollment{Registry: id(0x0a), Cluster: id(1), Run: id(2), Minor: em.Minor20,
			KeyID: id(0x5e), PublicKey: w.key.Public().(ed25519.PublicKey)},
		HostBoot: id(0x63), Host: w.host, Audit: w.audit, Signer: w.key,
		Approvals: acceptApprovals{}, Policy: w.coord,
	}
}

// restartController builds a new Controller over the same durable stores,
// as a survivor process restart does.
func (w *world) restartController() {
	w.t.Helper()
	ctl, err := New(Config{Registry: w.reg, Objects: w.host, RegistryID: id(0x0a), Minor: em.Minor20, Members: members(),
		Guards: fixedGuard{}, Mirror: w.coord, Sessions: w.sessions, Pins: w.pins, Now: func() em.Time { return w.now }})
	if err != nil {
		w.t.Fatal(err)
	}
	w.ctl = ctl
}

// reopenRegistry reloads the registry from its stores (a host restart).
func (w *world) reopenRegistry() {
	w.t.Helper()
	reg, err := registry.Open(w.t.Context(), w.regConfig())
	if err != nil {
		w.t.Fatal(err)
	}
	w.reg = reg
	w.restartController()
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

// planSpec selects one Plan of the fixture cluster.
type planSpec struct {
	transition byte
	action     em.Action
	peer       *em.NodeLaunch
	generation byte   // 0: the emergency generation 23
	version    uint64 // 0: closure version 1
}

// plan builds the plan extending the current record, and its approval.
func (w *world) plan(s planSpec) (planObj, approvalObj []byte) {
	w.t.Helper()
	_, cur := w.current()
	return w.planAt(cur, s)
}

func (w *world) planAt(expected em.ObjectRef, s planSpec) (planObj, approvalObj []byte) {
	w.t.Helper()
	generation, key := byte(0x23), closureKey()
	if s.generation != 0 {
		generation = s.generation
	}
	if s.version != 0 {
		key.Version = s.version
	}
	pred := em.PredecessorAuthority{Volume: volume, Authority: em.AuthorityRef{Tag: em.AuthorityNormalV1,
		NormalV1: em.NormalAuthorityV1{Volume: volume, Generation: id(0x22), Configuration: id(0x33), Epoch: 7,
			Owner: id(nodeA), Partner: id(nodeB), Members: members(), CoordinatorTerm: 9,
			OwnerIncarnation: id(0x77), PartnerIncarnation: id(0x88)}}}
	succ := em.SuccessorDescriptor{Tag: em.AuthorityEmergency, Emergency: em.EmergencySuccessor{
		Volume: volume, Cluster: id(1), Run: id(2), Generation: id(generation), Transition: id(s.transition),
		Designated: id(nodeA), Incarnation: survivor.Incarnation, Launch: survivor.Launch,
		Closure: key, Histories: []em.Position{{Volume: volume, Generation: id(generation),
			Configuration: id(0x34), Epoch: 8}}, Members: members(), Predecessors: []em.PredecessorAuthority{pred}}}
	_, p2 := pin(2)
	_, p3 := pin(3)
	p := em.Plan{
		Cluster: id(1), Run: id(2), Transition: id(s.transition), Action: s.action,
		ExpectedControl: expected, Generation: id(generation), Designated: id(nodeA), Scope: em.Scope{Closures: []em.ClosureKey{key}},
		Predecessors: []em.History{{Volume: volume, Selected: pos(0x22, 1), Suffix: []em.RecordRef{p2, p3}}},
		Members:      members(), OldLaunches: []em.NodeLaunch{oldPeer},
		OldDomains:   []em.ViewDomain{{Launch: oldPeer, ServingGenerations: []em.UUID{id(0x22)}, Views: []em.UUID{id(0x5e)}}},
		PolicySHA256: hash(0xb1), EnrollmentSHA256: hash(0xb2), VerifierSHA256: hash(0xb3),
		ProposedLaunches: []em.NodeLaunch{survivor}, FencePredecessors: []em.PredecessorAuthority{pred},
		Successors: []em.SuccessorDescriptor{succ}, Selected: []em.Position{pos(0x22, 1)},
		Peer: s.peer, Coordination: coordination(), Budget: budget(), RequiredFeatures: em.PlanFeatures20,
	}
	pb, err := em.EncodePlanObject(p, em.Minor20)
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

// activate drives the registry from ENROLLED to EMERGENCY_ACTIVE with the
// survivor as the designated current launch.
func (w *world) activate() {
	w.t.Helper()
	c, ref := w.current()
	pb, ab := w.planAt(ref, planSpec{transition: 0x03, action: em.ActionActivate})
	pref, aref := mustRef(w.t, pb), mustRef(w.t, ab)
	next := c
	next.Revision, next.Previous = c.Revision+1, &ref
	next.Transition, next.Generation = id(0x03), id(0x23)
	next.Phase, next.Plan, next.Approval, next.NamespaceSerial = em.PhaseIntent, &pref, &aref, 1
	w.cas(registry.Proposal{Expected: ref, Next: next, Guard: guard(1), Objects: [][]byte{pb, ab}})
	w.coord.emergency()
	for ph := em.PhaseExcluding; ph <= em.PhaseEmergencyActive; ph++ {
		c, ref := w.current()
		next := c
		next.Revision, next.Previous, next.Phase = c.Revision+1, &ref, ph
		if ph == em.PhaseEmergencyActive {
			cur := survivor
			next.Current = &cur
		}
		w.cas(registry.Proposal{Expected: ref, Next: next, Guard: guard(1)})
	}
}

func (w *world) cas(p registry.Proposal) {
	w.t.Helper()
	if _, err := w.reg.CAS(w.t.Context(), p); err != nil {
		w.t.Fatalf("CAS to phase %d revision %d: %v", p.Next.Phase, p.Next.Revision, err)
	}
}

// admit applies a fresh admit plan for peer and returns the admission.
func (w *world) admit(transition byte, peer em.NodeLaunch) Admission {
	w.t.Helper()
	pb, ab := w.plan(planSpec{transition: transition, action: em.ActionAdmit, peer: &peer})
	a, err := w.ctl.Admit(w.t.Context(), pb, ab)
	if err != nil {
		w.t.Fatalf("admit: %v", err)
	}
	return a
}

// evidenceRef is the LaunchEvidence ref a revocation cites. Its content is
// not verified by this package (EM15 gap): any kind-8 ref the caller holds.
func evidenceRef() em.ObjectRef {
	return em.ObjectRef{Kind: em.KindLaunchEvidence, Length: 900, SHA256: hash(0xe8)}
}

func (w *world) revoke(transition byte, peer em.NodeLaunch) (Revoked, error) {
	w.t.Helper()
	pb, ab := w.plan(planSpec{transition: transition, action: em.ActionRevoke, peer: &peer})
	return w.ctl.Revoke(w.t.Context(), RevokeRequest{Plan: pb, Approval: ab, Reason: em.RevokeAdministrator, Evidence: evidenceRef()})
}

// peerEvidence is what the peer loads before opening its recovery-only
// session: the current Control and every grant and revocation it cites.
func (w *world) peerEvidence() Evidence {
	w.t.Helper()
	c, ref := w.current()
	b, err := w.host.ReadObject(w.t.Context(), ref)
	if err != nil {
		w.t.Fatal(err)
	}
	ev := Evidence{Control: b, Objects: map[em.ObjectRef][]byte{}, Guard: guard(1)}
	for _, r := range append(slices.Clone(c.Grants), c.Revocations...) {
		ob, err := w.host.ReadObject(w.t.Context(), r)
		if err != nil {
			w.t.Fatal(err)
		}
		ev.Objects[r] = ob
	}
	return ev
}

func peerConfig(self em.NodeLaunch) PeerConfig {
	return PeerConfig{Self: self, Cluster: id(1), Members: members(), Minor: em.Minor20}
}

func wantErr(t *testing.T, err, target error) {
	t.Helper()
	if !errors.Is(err, target) {
		t.Fatalf("error %v, want %v", err, target)
	}
}

var errInjected = errors.New("admit test: injected crash")
