package activation

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"errors"
	"fmt"
	"reflect"
	"sync"
	"testing"

	"git.buetow.org/homelabfs/internal/emergency/registry"
	em "git.buetow.org/homelabfs/internal/journal/emergency"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/selection"
)

// The fixtures build one 2.1 cluster: cluster 01, run 02, registry 0a,
// members 44/55/66 with 44 designated, outside origin W = 77, one closure
// 99 of volume 11. The old launches 55, 66 and 77 must be excluded; the
// designated node's new launch is 44/79/7a.

func id(b byte) em.UUID {
	var u em.UUID
	for i := range u {
		u[i] = b
	}
	return u
}

func rid(b byte) record.UUID { return record.UUID(id(b)) }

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

func newLaunch() em.NodeLaunch { return launch(0x44, 0x79, 0x7a) }

func oldLaunches() []em.NodeLaunch {
	// The survivor's own old launch 44/46 is excluded as well (l.274).
	return []em.NodeLaunch{launch(0x44, 0x46, 0x47), launch(0x55, 0x88, 0x89), launch(0x66, 0x68, 0x69), launch(0x77, 0x78, 0x7b)}
}

func genesis() em.Control {
	return em.Control{Registry: id(0x0a), Cluster: id(1), Run: id(2), Revision: 1,
		Transition: id(0x30), Generation: id(0x22), Designated: id(0x44), Phase: em.PhaseEnrolled,
		Scope: scope(), Coordination: coordination(), Budget: budget()}
}

// Normal3 history of volume 11: origin streams of W (77) and 66, and the
// old sequencer A (44, incarnation 46).

func stream3(origin byte) record.OriginStream {
	return record.OriginStream{Cluster: rid(1), Volume: rid(0x11), Generation: rid(0x22),
		Configuration: rid(0x33), Epoch: 7, Origin: rid(origin), Journal: rid(origin + 1)}
}

func rlaunch(node, inc byte) record.Launch {
	return record.Launch{Node: rid(node), Incarnation: rid(inc)}
}

var (
	seqA    = rlaunch(0x44, 0x46)
	originW = rlaunch(0x77, 0x78)
	origin6 = rlaunch(0x66, 0x68)
)

func nref(l record.Launch, seq uint64, kind uint16) record.NormalRef {
	h := sha256.Sum256(fmt.Appendf(nil, "%x/%d/%d", l.Node, seq, kind))
	return record.NormalRef{Stream: stream3(l.Node[0]), Sequence: seq, Creator: l, Kind: kind, SHA256: record.Hash(h)}
}

func cut3() em.Cut {
	return em.Cut{Tag: em.CutNormal3, Selected: record.SelectedRef{
		Slot:        record.OrderedSlot{Authority: record.Hash(hash(0xa1)), Sequencer: seqA, Serial: 2},
		Certificate: nref(seqA, 9, record.NormalSelectionKind),
	}}
}

// survey is the verified all-origin survey of closure 99: serial 1 granted
// to W, whose durable COMMIT is the only copy; serial 2 granted to 66,
// which durably declined. Both origins sealed COMPLETE reports.
func survey() selection.Input {
	g1 := selection.Grant{Ref: nref(seqA, 1, record.NormalGrantKind), Serial: 1, Origin: originW}
	g2 := selection.Grant{Ref: nref(seqA, 2, record.NormalGrantKind), Serial: 2, Predecessor: 1, Origin: origin6}
	c1 := selection.Choice{Ref: nref(originW, 10, record.NormalChoiceKind), Grant: g1.Ref, Commit: true,
		Fragments: []record.NormalRef{nref(originW, 9, record.NormalFragmentKind)}}
	c2 := selection.Choice{Ref: nref(origin6, 12, record.NormalChoiceKind), Grant: g2.Ref,
		Fragments: []record.NormalRef{nref(origin6, 11, record.NormalFragmentKind)}}
	return selection.Input{
		Frontier: selection.Frontier{Through: 2, Basis: selection.FrontierSealedLedger},
		Origins:  []record.Launch{originW, origin6},
		Grants:   []selection.Grant{g1, g2},
		Choices:  []selection.Choice{c1, c2},
		Reports: []selection.Report{
			selection.CloseReport{OriginCloseReport: record.OriginCloseReport{Origin: originW, Reporter: originW, State: 3, IssuedThrough: 2}},
			selection.CloseReport{OriginCloseReport: record.OriginCloseReport{Origin: origin6, Reporter: origin6, State: 3, IssuedThrough: 2}},
		},
		Sources: []record.SourceCoverage{
			{Stream: stream3(0x77), Holder: originW, Through: 10, Last: c1.Ref},
			{Stream: stream3(0x66), Holder: origin6, Through: 12, Last: c2.Ref},
		},
	}
}

// fakePolicy is the coordination policy: the registry observes it, the
// controller installs the emergency mirror into it.
type fakePolicy struct {
	mu       sync.Mutex
	obs      em.PolicyObservation
	err      error
	installs int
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

// InstallMirror implements Mirror: one CAS to emergency mode, idempotent.
func (p *fakePolicy) InstallMirror(_ context.Context, plan em.Plan, _ em.ObjectRef) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.err != nil {
		return p.err
	}
	if p.obs.Mode == em.PolicyModeEmergency && p.obs.ModificationRevision > plan.Observed.ModificationRevision {
		return nil
	}
	p.obs.Mode = em.PolicyModeEmergency
	p.obs.ModificationRevision++
	p.installs++
	return nil
}

func (p *fakePolicy) set(f func(*fakePolicy)) {
	p.mu.Lock()
	defer p.mu.Unlock()
	f(p)
}

func (p *fakePolicy) snapshot() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return fmt.Sprintf("%+v/%d", p.obs, p.installs)
}

type acceptApprovals struct{}

func (acceptApprovals) VerifyApproval(em.Approval, em.Plan) error { return nil }

// fakeGuards is the broker launch-guard state.
// When seq is set, each read returns its next value (the last repeats), so
// a test can change the guard between two reads of one step.
type fakeGuards struct {
	mu  sync.Mutex
	g   registry.Guard
	seq []registry.Guard
	err error
}

func (f *fakeGuards) Guard(context.Context) (registry.Guard, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.seq) > 0 {
		f.g = f.seq[0]
		if len(f.seq) > 1 {
			f.seq = f.seq[1:]
		}
	}
	return f.g, f.err
}

// fakeExclusion hands out pre-built LaunchEvidence objects per proposed
// launch, or an error (a hung stop, lost management).
type fakeExclusion struct {
	mu    sync.Mutex
	proof map[em.NodeLaunch][]byte
	err   error
	calls int
}

func (f *fakeExclusion) Evidence(_ context.Context, _ em.Plan, _ em.ObjectRef, l em.NodeLaunch) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	if f.err != nil {
		return nil, f.err
	}
	b, ok := f.proof[l]
	if !ok {
		return nil, fmt.Errorf("no exclusion proof for %x", l.Node[:1])
	}
	return append([]byte(nil), b...), nil
}

// testVerifier is the D11 test double: it accepts evidence whose
// attestation artifact the simulated broker attested, covering every old
// launch of the plan. It lives only in test code.
type testVerifier struct {
	mu       sync.Mutex
	attested map[[32]byte][]em.NodeLaunch
}

var errNotAttested = errors.New("test verifier: attestation not attested or partial")

func (v *testVerifier) VerifyLaunchEvidence(e em.LaunchEvidence, plan em.Plan, _ uint16) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	covered, ok := v.attested[e.Attestation.SHA256]
	if !ok || !reflect.DeepEqual(covered, plan.OldLaunches) {
		return errNotAttested
	}
	return nil
}

func (v *testVerifier) attest(sha [32]byte, covered []em.NodeLaunch) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.attested[sha] = covered
}

// fakeSurvey returns the verified survey per closure.
type fakeSurvey struct {
	mu  sync.Mutex
	in  map[em.UUID]selection.Input
	err error
}

func (f *fakeSurvey) Survey(_ context.Context, _ em.Plan, k em.ClosureKey) (selection.Input, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return selection.Input{}, f.err
	}
	in, ok := f.in[k.Closure]
	if !ok {
		return selection.Input{}, errors.New("closure not surveyed")
	}
	return in, nil
}

// memLocal is the designated node's local durable store of imports.
type memLocal struct {
	mu    sync.Mutex
	syncs map[[2]em.UUID]Imports
}

func (m *memLocal) SyncImports(_ context.Context, im Imports) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	key := [2]em.UUID{im.Transition, im.Closure}
	if old, ok := m.syncs[key]; ok {
		if !reflect.DeepEqual(old, im) {
			return errors.New("local: different imports for one closure")
		}
		return nil
	}
	m.syncs[key] = im
	return nil
}

func (m *memLocal) snapshot() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return fmt.Sprintf("%v", m.syncs)
}

type memActivator struct {
	mu        sync.Mutex
	activated map[em.UUID][]em.ObjectRef
}

func (a *memActivator) Activate(_ context.Context, transition em.UUID, sel []em.ObjectRef) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if old, ok := a.activated[transition]; ok && !reflect.DeepEqual(old, sel) {
		return errors.New("activator: different selections")
	}
	a.activated[transition] = append([]em.ObjectRef(nil), sel...)
	return nil
}

// world is one simulated host: registry stores, step store, coordination,
// broker and the designated node's local stores.
type world struct {
	t           *testing.T
	host, audit *registry.MemStore
	key         ed25519.PrivateKey
	policy      *fakePolicy
	guards      *fakeGuards
	excl        *fakeExclusion
	verifier    *testVerifier
	survey      *fakeSurvey
	local       *memLocal
	activator   *memActivator
	steps       *MemStepStore
	now         em.Time
	reg         *registry.Registry
	observed    em.PolicyObservation
}

func newWorld(t *testing.T) *world {
	seed := sha256.Sum256([]byte("homelabfs activation test key"))
	w := &world{t: t, host: registry.NewMemStore(), audit: registry.NewMemStore(),
		key: ed25519.NewKeyFromSeed(seed[:]), policy: newPolicy(),
		guards:    &fakeGuards{g: registry.Guard{Revision: 3, SHA256: hash(0x9a)}},
		excl:      &fakeExclusion{proof: map[em.NodeLaunch][]byte{}},
		verifier:  &testVerifier{attested: map[[32]byte][]em.NodeLaunch{}},
		survey:    &fakeSurvey{in: map[em.UUID]selection.Input{id(0x99): survey()}},
		local:     &memLocal{syncs: map[[2]em.UUID]Imports{}},
		activator: &memActivator{activated: map[em.UUID][]em.ObjectRef{}},
		steps:     NewMemStepStore(), now: em.Time{Seconds: 1700000100}}
	reg, err := registry.Enroll(t.Context(), w.registryConfig(w.host, w.audit), genesis(), registry.Guard{Revision: 1, SHA256: hash(0x9a)})
	if err != nil {
		t.Fatal(err)
	}
	w.reg = reg
	w.observed = w.observe()
	return w
}

func (w *world) registryConfig(host, audit registry.Store) registry.Config {
	return registry.Config{
		Enrollment: registry.Enrollment{Registry: id(0x0a), Cluster: id(1), Run: id(2), Minor: em.Minor21,
			KeyID: id(0x5e), PublicKey: w.key.Public().(ed25519.PublicKey)},
		HostBoot: id(0x63), Host: host, Audit: audit, Signer: w.key,
		Approvals: acceptApprovals{}, Policy: w.policy,
	}
}

func (w *world) config() Config {
	return Config{
		Registry: w.reg, Objects: w.host, RegistryID: id(0x0a),
		Verifier: w.verifier, Guards: w.guards, Mirror: w.policy, Exclusion: w.excl,
		Survey: w.survey, Local: w.local, Activator: w.activator, Steps: w.steps,
		Now: func() em.Time { return w.now },
	}
}

func (w *world) controller() *Controller {
	w.t.Helper()
	c, err := New(w.config())
	if err != nil {
		w.t.Fatal(err)
	}
	return c
}

func (w *world) current() (em.Control, em.ObjectRef) {
	w.t.Helper()
	c, ref, err := w.reg.Current()
	if err != nil {
		w.t.Fatal(err)
	}
	return c, ref
}

// planSpec selects one activation Plan.
type planSpec struct {
	expected   em.ObjectRef
	transition byte
	generation byte
	action     em.Action
}

func (w *world) plan(s planSpec) (em.Plan, []byte) {
	w.t.Helper()
	pred := em.PredecessorAuthority{Volume: id(0x11), Authority: em.AuthorityRef{Tag: em.AuthorityNormal3,
		VolumeID: id(0x11), Normal3: em.NormalObjectRef{Kind: em.NormalObjectAuthority, Length: 404, SHA256: hash(0xa9)}}}
	nl := newLaunch()
	succ := em.SuccessorDescriptor{Tag: em.AuthorityEmergency, Emergency: em.EmergencySuccessor{
		Volume: id(0x11), Cluster: id(1), Run: id(2), Generation: id(s.generation), Transition: id(s.transition),
		Designated: id(0x44), Incarnation: nl.Incarnation, Launch: nl.Launch,
		Closure: closureKey(), Histories: []em.Position{{Volume: id(0x11), Generation: id(s.generation),
			Configuration: id(0x34), Epoch: 8}}, Members: members(), Predecessors: []em.PredecessorAuthority{pred}}}
	var domains []em.ViewDomain
	for _, l := range oldLaunches() {
		domains = append(domains, em.ViewDomain{Launch: l, ServingGenerations: []em.UUID{id(0x22)}, Views: []em.UUID{id(0x5e)}})
	}
	last := nref(originW, 10, record.NormalChoiceKind)
	last6 := nref(origin6, 12, record.NormalChoiceKind)
	p := em.Plan{
		Cluster: id(1), Run: id(2), Transition: id(s.transition), Action: s.action,
		ExpectedControl: s.expected, Generation: id(s.generation), Designated: id(0x44), Scope: scope(),
		Predecessors3: []em.History3{{Volume: id(0x11), Selected: cut3(), Sources: sortSources([]record.SourceCut{
			{Stream: stream3(0x77), Anchor: 1, Through: 10, Last: &last},
			{Stream: stream3(0x66), Anchor: 1, Through: 12, Last: &last6}})}},
		Members: members(), Origins: []em.UUID{id(0x44), id(0x55), id(0x66), id(0x77)},
		OldLaunches: oldLaunches(), OldDomains: domains,
		PolicySHA256: hash(0xb1), EnrollmentSHA256: hash(0xb2), VerifierSHA256: hash(0xb3),
		ProposedLaunches: []em.NodeLaunch{nl}, FencePredecessors: []em.PredecessorAuthority{pred},
		Successors: []em.SuccessorDescriptor{succ}, SelectedCuts: []em.Cut{cut3()},
		Coordination: coordination(), Observed: w.observed, Budget: budget(), RequiredFeatures: em.PlanFeatures21,
	}
	b, err := em.EncodePlanObject(p, em.Minor21)
	if err != nil {
		w.t.Fatal(err)
	}
	return p, b
}

// sortSources orders source cuts by stream bytes (stream 66 before 77).
func sortSources(s []record.SourceCut) []record.SourceCut {
	if len(s) == 2 && s[0].Stream.Origin[0] > s[1].Stream.Origin[0] {
		s[0], s[1] = s[1], s[0]
	}
	return s
}

func (w *world) observe() em.PolicyObservation {
	w.t.Helper()
	o, err := w.policy.ObservePolicy(w.t.Context())
	if err != nil {
		w.t.Fatal(err)
	}
	return o
}

type approvalSpec struct {
	transition byte
	action     em.Action
	nonce      byte
	notBefore  int64
	notAfter   int64
	mut        func(*em.Approval)
}

func (w *world) approval(planRef em.ObjectRef, s approvalSpec) []byte {
	w.t.Helper()
	if s.nonce == 0 {
		s.nonce = s.transition
	}
	if s.notBefore == 0 {
		s.notBefore, s.notAfter = 1700000000, 1700000600
	}
	a := em.Approval{Registry: id(0x0a), Cluster: id(1), Transition: id(s.transition), Plan: planRef, Action: s.action,
		Approver: em.Principal{Realm: id(0x70), Subject: []byte("recovery-admin")}, AdminHost: id(0x71),
		AdminBoot: id(0x72), UID: 1001, Connection: id(0x73), PolicySHA256: hash(0xb1), Nonce: id(s.nonce),
		NotBefore: em.Time{Seconds: s.notBefore}, NotAfter: em.Time{Seconds: s.notAfter}, AuditOrdinal: 1,
		KeyID: id(0x5e)}
	if s.mut != nil {
		s.mut(&a)
	}
	b, err := em.EncodeApprovalObject(a)
	if err != nil {
		w.t.Fatal(err)
	}
	return b
}

func mustRef(t *testing.T, b []byte) em.ObjectRef {
	t.Helper()
	r, err := registry.ObjectRefOf(b)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// evidenceSpec mutates one LaunchEvidence before it is encoded.
type evidenceSpec func(*em.LaunchEvidence)

// evidence builds the LaunchEvidence object for the plan's proposed launch
// and, unless attest is false, has the simulated broker attest it.
func (w *world) evidence(planObj []byte, attest bool, covered []em.NodeLaunch, mut ...evidenceSpec) []byte {
	w.t.Helper()
	plan, err := em.DecodePlanObject(planObj, em.Minor21)
	if err != nil {
		w.t.Fatal(err)
	}
	desc, err := plan.Successors[0].Encode(em.Minor21)
	if err != nil {
		w.t.Fatal(err)
	}
	g, _ := w.guards.Guard(w.t.Context())
	e := em.LaunchEvidence{Registry: id(0x0a), Cluster: id(1), Transition: plan.Transition,
		Plan: mustRef(w.t, planObj), PolicySHA256: plan.PolicySHA256, Node: newLaunch(),
		OldLaunches: plan.OldLaunches, ServingGenerations: []em.UUID{id(0x22)}, Views: []em.UUID{id(0x5e)},
		GuardRevision: g.Revision, GuardSHA256: g.SHA256, Mechanism: id(0x5d),
		RequestMajor: 2, RequestMinor: 0, CoverageForm: em.CoverageProspective,
		SuccessorRefs: []em.ProspectiveRef{em.ProspectiveOf(0, desc)}, VerifierVersion: 2,
		Attestation: em.ArtifactV1{Kind: em.ArtifactFenceAttestation, ID: plan.Transition, Length: 64,
			SHA256: sha256.Sum256(append([]byte("attestation"), plan.Transition[:]...))}}
	for _, m := range mut {
		m(&e)
	}
	if attest {
		w.verifier.attest(e.Attestation.SHA256, covered)
	}
	b, err := em.EncodeLaunchEvidenceObject(e, em.Minor21)
	if err != nil {
		w.t.Fatal(err)
	}
	return b
}

// request prepares a complete activation request for transition 03 /
// generation 23 against the current record, with valid exclusion proof.
func (w *world) request() (Request, em.Plan) {
	w.t.Helper()
	_, ref := w.current()
	p, pb := w.plan(planSpec{expected: ref, transition: 0x03, generation: 0x23, action: em.ActionActivate})
	ab := w.approval(mustRef(w.t, pb), approvalSpec{transition: 0x03, action: em.ActionActivate})
	w.excl.proof[newLaunch()] = w.evidence(pb, true, oldLaunches())
	return Request{Plan: pb, Approval: ab}, p
}

// state is a comparable snapshot of every store the controller touches.
type state struct {
	host, audit int
	pointers    string
	control     em.ObjectRef
	steps       string
	policy      string
	local       string
	activated   string
}

func (w *world) state() state {
	w.t.Helper()
	_, ref, err := w.reg.Current()
	if err != nil {
		w.t.Fatal(err)
	}
	w.activator.mu.Lock()
	act := fmt.Sprintf("%v", w.activator.activated)
	w.activator.mu.Unlock()
	cur, _ := w.host.ReadPointer(w.t.Context(), registry.CurrentName)
	fr, _ := w.audit.ReadPointer(w.t.Context(), registry.FrontierName)
	return state{host: w.host.Len(), audit: w.audit.Len(), pointers: fmt.Sprintf("%x/%x", cur, fr), control: ref, steps: w.steps.snapshot(),
		policy: w.policy.snapshot(), local: w.local.snapshot(), activated: act}
}

func wantErr(t *testing.T, err, target error) {
	t.Helper()
	if !errors.Is(err, target) {
		t.Fatalf("error %v, want %v", err, target)
	}
}

func wantUnchanged(t *testing.T, before, after state) {
	t.Helper()
	if before != after {
		t.Fatalf("refusal changed state:\nbefore %+v\nafter  %+v", before, after)
	}
}

func (s *MemStepStore) snapshot() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return fmt.Sprintf("%v", s.records)
}
