package registry

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"errors"
	"sync"
	"testing"

	em "git.buetow.org/homelabfs/internal/journal/emergency"
)

// The fixtures build one 2.0 registry: cluster 01, run 02, registry 0a,
// members 44/55/66 with 44 designated, one closure 99 of volume 11.

func id(b byte) em.UUID {
	var u em.UUID
	for i := range u {
		u[i] = b
	}
	return u
}

func hash(b byte) [32]byte {
	var h [32]byte
	for i := range h {
		h[i] = b
	}
	return h
}

func members() []em.UUID { return []em.UUID{id(0x44), id(0x55), id(0x66)} }

func closureKey() em.ClosureKey {
	return em.ClosureKey{Closure: id(0x99), Version: 1, Volumes: []em.UUID{id(0x11)}}
}

func scope() em.Scope { return em.Scope{Closures: []em.ClosureKey{closureKey()}} }

func budget() em.Budget {
	return em.Budget{
		TotalBytes:   1000,
		PerVolume:    []em.VolumeBudget{{Volume: id(0x11), Ceiling: 500, StopAt: 400, Reserve: 50}},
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

func pos(gen byte, seq uint64) em.Position {
	return em.Position{Volume: id(0x11), Generation: id(gen), Configuration: id(0x33), Epoch: 7, Sequence: seq}
}

// genesis is the explicit ENROLLED record: enrolled normal generation 22.
func genesis() em.Control {
	return em.Control{Registry: id(0x0a), Cluster: id(1), Run: id(2), Revision: 1,
		Transition: id(0x30), Generation: id(0x22), Designated: id(0x44), Phase: em.PhaseEnrolled,
		Scope: scope(), Coordination: coordination(), Budget: budget()}
}

func guard(rev uint64) Guard { return Guard{Revision: rev, SHA256: hash(0x9a)} }

// fakePolicy is the coordination observation the registry reads.
type fakePolicy struct {
	mu  sync.Mutex
	obs em.PolicyObservation
	err error
}

func newPolicy() *fakePolicy {
	return &fakePolicy{obs: em.PolicyObservation{RegistryRevision: 5, ModificationRevision: 41,
		PolicySHA256: hash(0xbe), Source: em.ObservationLinearizable, Mode: em.PolicyModeNormal}}
}

func (p *fakePolicy) ObservePolicy(context.Context) (em.PolicyObservation, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	o := p.obs
	o.LossHolds = append([]em.LossHold(nil), p.obs.LossHolds...)
	return o, p.err
}

func (p *fakePolicy) set(f func(*em.PolicyObservation)) {
	p.mu.Lock()
	defer p.mu.Unlock()
	f(&p.obs)
}

// acceptApprovals is the test double for the broker approval verifier.
type acceptApprovals struct{}

func (acceptApprovals) VerifyApproval(em.Approval, em.Plan) error { return nil }

type world struct {
	t           *testing.T
	host, audit Store
	key         ed25519.PrivateKey
	policy      *fakePolicy
	boot        byte
}

func newWorld(t *testing.T, host, audit Store) *world {
	seed := sha256.Sum256([]byte("homelabfs registry test key"))
	return &world{t: t, host: host, audit: audit, key: ed25519.NewKeyFromSeed(seed[:]), policy: newPolicy(), boot: 0x63}
}

func newMemWorld(t *testing.T) *world { return newWorld(t, NewMemStore(), NewMemStore()) }

func (w *world) config() Config {
	return Config{
		Enrollment: Enrollment{Registry: id(0x0a), Cluster: id(1), Run: id(2), Minor: em.Minor20,
			KeyID: id(0x5e), PublicKey: w.key.Public().(ed25519.PublicKey)},
		HostBoot: id(w.boot), Host: w.host, Audit: w.audit, Signer: w.key,
		Approvals: acceptApprovals{}, Policy: w.policy,
	}
}

func (w *world) enroll() *Registry {
	w.t.Helper()
	r, err := Enroll(w.t.Context(), w.config(), genesis(), guard(1))
	if err != nil {
		w.t.Fatal(err)
	}
	return r
}

func (w *world) open() (*Registry, error) { return Open(w.t.Context(), w.config()) }

func mustRef(t *testing.T, b []byte) em.ObjectRef {
	t.Helper()
	r, err := ObjectRefOf(b)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// planSpec selects one Plan of the fixture cluster.
type planSpec struct {
	expected   em.ObjectRef
	transition byte
	generation byte
	designated byte
	action     em.Action
}

func (w *world) plan(s planSpec) (em.Plan, []byte) {
	w.t.Helper()
	if s.designated == 0 {
		s.designated = 0x44
	}
	pred := em.PredecessorAuthority{Volume: id(0x11), Authority: em.AuthorityRef{Tag: em.AuthorityNormalV1,
		NormalV1: em.NormalAuthorityV1{Volume: id(0x11), Generation: id(0x22), Configuration: id(0x33), Epoch: 7,
			Owner: id(0x44), Partner: id(0x55), Members: members(), CoordinatorTerm: 9,
			OwnerIncarnation: id(0x77), PartnerIncarnation: id(0x88)}}}
	newLaunch := launch(s.designated, 0x79, 0x7a)
	succ := em.SuccessorDescriptor{Tag: em.AuthorityEmergency, Emergency: em.EmergencySuccessor{
		Volume: id(0x11), Cluster: id(1), Run: id(2), Generation: id(s.generation), Transition: id(s.transition),
		Designated: id(s.designated), Incarnation: newLaunch.Incarnation, Launch: newLaunch.Launch,
		Closure: closureKey(), Histories: []em.Position{{Volume: id(0x11), Generation: id(s.generation),
			Configuration: id(0x34), Epoch: 8}}, Members: members(), Predecessors: []em.PredecessorAuthority{pred}}}
	old := launch(0x55, 0x88, 0x89)
	suffix := em.RecordRef{Encoding: em.EncodingV1, Protection: em.ProtectionNormal, Frame: em.FrameRefV1{
		StreamKind: em.StreamOwner, Position: pos(0x22, 2), SHA256: hash(0xaa)}}
	p := em.Plan{
		Cluster: id(1), Run: id(2), Transition: id(s.transition), Action: s.action,
		ExpectedControl: s.expected, Generation: id(s.generation), Designated: id(s.designated), Scope: scope(),
		Predecessors: []em.History{{Volume: id(0x11), Selected: pos(0x22, 1), Suffix: []em.RecordRef{suffix}}},
		Members:      members(), OldLaunches: []em.NodeLaunch{old},
		OldDomains:   []em.ViewDomain{{Launch: old, ServingGenerations: []em.UUID{id(0x22)}, Views: []em.UUID{id(0x5e)}}},
		PolicySHA256: hash(0xb1), EnrollmentSHA256: hash(0xb2), VerifierSHA256: hash(0xb3),
		ProposedLaunches: []em.NodeLaunch{newLaunch}, FencePredecessors: []em.PredecessorAuthority{pred},
		Successors: []em.SuccessorDescriptor{succ}, Selected: []em.Position{pos(0x22, 1)},
		Coordination: coordination(), Budget: budget(), RequiredFeatures: em.PlanFeatures20,
	}
	if s.action == em.ActionActivateWithLoss {
		p.Loss, p.UnknownOutcomes = 1, 1
		p.Excluded = []em.Position{pos(0x22, 2)}
	}
	b, err := em.EncodePlanObject(p, em.Minor20)
	if err != nil {
		w.t.Fatal(err)
	}
	return p, b
}

func (w *world) approval(planRef em.ObjectRef, transition byte, action em.Action) []byte {
	w.t.Helper()
	a := em.Approval{Registry: id(0x0a), Cluster: id(1), Transition: id(transition), Plan: planRef, Action: action,
		Approver: em.Principal{Realm: id(0x70), Subject: []byte("recovery-admin")}, AdminHost: id(0x71),
		AdminBoot: id(0x72), UID: 1001, Connection: id(0x73), PolicySHA256: hash(0xb1), Nonce: id(transition),
		NotBefore: em.Time{Seconds: 1700000000}, NotAfter: em.Time{Seconds: 1700000600}, AuditOrdinal: 1,
		KeyID: id(0x5e)}
	b, err := em.EncodeApprovalObject(a)
	if err != nil {
		w.t.Fatal(err)
	}
	return b
}

// step is one prepared new-transition proposal with its plan and approval.
type step struct {
	plan     em.Plan
	planRef  em.ObjectRef
	apprRef  em.ObjectRef
	proposal Proposal
}

// newTransition prepares cur -> phase under a fresh plan of action.
func (w *world) newTransition(cur em.Control, curRef em.ObjectRef, s planSpec, phase em.Phase) step {
	w.t.Helper()
	s.expected = curRef
	p, pb := w.plan(s)
	pref := mustRef(w.t, pb)
	ab := w.approval(pref, s.transition, s.action)
	aref := mustRef(w.t, ab)
	next := cur
	next.Revision = cur.Revision + 1
	next.Previous = &curRef
	next.Transition, next.Generation, next.Designated = p.Transition, p.Generation, p.Designated
	next.Phase, next.Plan, next.Approval = phase, &pref, &aref
	return step{plan: p, planRef: pref, apprRef: aref,
		proposal: Proposal{Expected: curRef, Next: next, Guard: guard(1), Objects: [][]byte{pb, ab}}}
}

// intent prepares the fresh activation from cur (serial allocation as the
// registry requires it).
func (w *world) intent(cur em.Control, curRef em.ObjectRef, transition, generation byte) step {
	w.t.Helper()
	st := w.newTransition(cur, curRef, planSpec{transition: transition, generation: generation, action: em.ActionActivate}, em.PhaseIntent)
	if cur.NamespaceSerial == 0 {
		st.proposal.Next.NamespaceSerial = 1
	}
	return st
}

// advance prepares the same-transition move of cur to phase.
func advance(cur em.Control, curRef em.ObjectRef, phase em.Phase) Proposal {
	next := cur
	next.Revision = cur.Revision + 1
	next.Previous = &curRef
	next.Phase = phase
	return Proposal{Expected: curRef, Next: next, Guard: guard(1)}
}

func (w *world) cas(r *Registry, p Proposal) em.ObjectRef {
	w.t.Helper()
	ref, err := r.CAS(w.t.Context(), p)
	if err != nil {
		w.t.Fatalf("CAS to phase %d revision %d: %v", p.Next.Phase, p.Next.Revision, err)
	}
	return ref
}

func current(t *testing.T, r *Registry) (em.Control, em.ObjectRef) {
	t.Helper()
	c, ref, err := r.Current()
	if err != nil {
		t.Fatal(err)
	}
	return c, ref
}

// activate drives the registry from ENROLLED to EMERGENCY_ACTIVE.
func (w *world) activate(r *Registry) (em.Control, em.ObjectRef) {
	w.t.Helper()
	c, ref := current(w.t, r)
	w.cas(r, w.intent(c, ref, 0x03, 0x23).proposal)
	w.policy.set(func(o *em.PolicyObservation) { o.Mode = em.PolicyModeEmergency; o.ModificationRevision++ })
	for ph := em.PhaseExcluding; ph <= em.PhaseEmergencyActive; ph++ {
		c, ref := current(w.t, r)
		w.cas(r, advance(c, ref, ph))
	}
	return current(w.t, r)
}

func wantErr(t *testing.T, err, target error) {
	t.Helper()
	if !errors.Is(err, target) {
		t.Fatalf("error %v, want %v", err, target)
	}
}
