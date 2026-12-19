// Package hostregtest builds a test-enrolled host emergency registry on
// disk for the tests of hostreg and its users. It plays the operator and
// the broker: it holds a throwaway frontier key derived from a fixed
// string, enrolls, and can publish further revisions. Only tests import
// it; no daemon command does (D11: no configuration selects a double).
package hostregtest

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"

	"git.buetow.org/homelabfs/internal/emergency/gate"
	"git.buetow.org/homelabfs/internal/emergency/hostreg"
	"git.buetow.org/homelabfs/internal/emergency/registry"
	em "git.buetow.org/homelabfs/internal/journal/emergency"
	"git.buetow.org/homelabfs/internal/vfs"
)

// ID is the UUID of sixteen bytes b; Hash the digest of thirty-two.
func ID(b byte) em.UUID {
	var u em.UUID
	for i := range u {
		u[i] = b
	}
	return u
}

// Hash is the digest of thirty-two bytes b.
func Hash(b byte) [32]byte {
	var h [32]byte
	for i := range h {
		h[i] = b
	}
	return h
}

// UUIDString is u in the lowercase form the admin documents use.
func UUIDString(u em.UUID) string {
	h := hex.EncodeToString(u[:])
	return h[:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:]
}

// Policy is a settable coordination observation.
type Policy struct {
	mu  sync.Mutex
	obs em.PolicyObservation
}

// NewPolicy observes a normal-mode policy with no loss_hold, linearizably.
func NewPolicy() *Policy {
	return &Policy{obs: em.PolicyObservation{RegistryRevision: 5, ModificationRevision: 41,
		PolicySHA256: Hash(0xbe), Source: em.ObservationLinearizable, Mode: em.PolicyModeNormal}}
}

// ObservePolicy implements registry.PolicyReader.
func (p *Policy) ObservePolicy(context.Context) (em.PolicyObservation, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	o := p.obs
	o.LossHolds = append([]em.LossHold(nil), p.obs.LossHolds...)
	return o, nil
}

// Set changes the observation.
func (p *Policy) Set(f func(*em.PolicyObservation)) {
	p.mu.Lock()
	defer p.mu.Unlock()
	f(&p.obs)
}

type acceptApprovals struct{}

func (acceptApprovals) VerifyApproval(em.Approval, em.Plan) error { return nil }

// Fixture is one 2.0 registry: run 02, registry 0a, one closure 99 of
// volume 11; by default cluster 01 and members 44/55/66 with 44 designated.
type Fixture struct {
	t           testing.TB
	Binding     hostreg.Binding
	BindingFile string
	Policy      *Policy
	key         ed25519.PrivateKey
	cluster     em.UUID
	members     []em.UUID // sorted
	designated  em.UUID
	other       em.UUID // a member that is not designated
}

// New is NewFor with cluster 01 and members 44/55/66, 44 designated.
func New(t testing.TB) *Fixture {
	t.Helper()
	return NewFor(t, ID(1), [3]em.UUID{ID(0x44), ID(0x55), ID(0x66)}, ID(0x44))
}

// NewFor creates the four directories (mode 0700) and the binding file
// (mode 0600) under a fresh temporary directory, for a cluster, its three
// enrolled members and the node every plan designates. Nothing is
// enrolled yet.
func NewFor(t testing.TB, cluster em.UUID, members [3]em.UUID, designated em.UUID) *Fixture {
	t.Helper()
	root := t.TempDir()
	seed := sha256.Sum256([]byte("homelabfs hostreg test key"))
	f := &Fixture{t: t, Policy: NewPolicy(), key: ed25519.NewKeyFromSeed(seed[:]), cluster: cluster, designated: designated}
	f.members = slices.Clone(members[:])
	slices.SortFunc(f.members, func(a, b em.UUID) int { return bytes.Compare(a[:], b[:]) })
	for _, m := range f.members {
		if m != designated {
			f.other = m
		}
	}
	var names []string
	for _, m := range f.members {
		names = append(names, UUIDString(m))
	}
	dir := func(name string) string {
		d := filepath.Join(root, name)
		if err := os.Mkdir(d, 0o700); err != nil {
			t.Fatal(err)
		}
		return d
	}
	f.Binding = hostreg.Binding{Schema: hostreg.BindingSchema, Registry: UUIDString(ID(0x0a)), Cluster: UUIDString(cluster), Members: names,
		Run: UUIDString(ID(2)), Minor: em.Minor20, FrontierKeyID: UUIDString(ID(0x5e)),
		FrontierPublicKey: hex.EncodeToString(f.key.Public().(ed25519.PublicKey)), HostBoot: UUIDString(ID(0x63)),
		HostStore: dir("host"), AuditStore: dir("audit"), Witness: dir("witness"), Journal: dir("journal"),
		BrokerPolicySHA256: hashString(0xb1), BrokerAllowlistSHA256: hashString(0xb4), BrokerAttestationKeySHA256: hashString(0xb5)}
	f.BindingFile = filepath.Join(root, "emergency-binding.json")
	f.WriteBinding(f.Binding)
	return f
}

func hashString(b byte) string {
	h := Hash(b)
	return hex.EncodeToString(h[:])
}

// WriteBinding replaces the binding file with the canonical bytes of b.
func (f *Fixture) WriteBinding(b hostreg.Binding) {
	f.t.Helper()
	raw, err := hostreg.EncodeBinding(b)
	if err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(f.BindingFile, raw, 0o600); err != nil {
		f.t.Fatal(err)
	}
}

// operator runs do with the signing configuration over fresh store roots.
func (f *Fixture) operator(do func(registry.Config)) {
	f.t.Helper()
	ctx := context.Background()
	host, err := vfs.NewOS(ctx, f.Binding.HostStore)
	if err != nil {
		f.t.Fatal(err)
	}
	defer func() { _ = host.Close() }()
	audit, err := vfs.NewOS(ctx, f.Binding.AuditStore)
	if err != nil {
		f.t.Fatal(err)
	}
	defer func() { _ = audit.Close() }()
	do(registry.Config{Enrollment: registry.Enrollment{Registry: ID(0x0a), Cluster: f.cluster, Run: ID(2), Minor: em.Minor20,
		KeyID: ID(0x5e), PublicKey: f.key.Public().(ed25519.PublicKey)}, HostBoot: ID(0x63),
		Host: registry.NewVFSStore(host), Audit: registry.NewVFSStore(audit), Signer: f.key,
		Approvals: acceptApprovals{}, Policy: f.Policy})
}

func closureKey() em.ClosureKey {
	return em.ClosureKey{Closure: ID(0x99), Version: 1, Volumes: []em.UUID{ID(0x11)}}
}

func scope() em.Scope { return em.Scope{Closures: []em.ClosureKey{closureKey()}} }

func budget() em.Budget {
	return em.Budget{TotalBytes: 1000,
		PerVolume:    []em.VolumeBudget{{Volume: ID(0x11), Ceiling: 500, StopAt: 400, Reserve: 50}},
		ReserveBytes: 10, QueueBytes: 10, GraphBytes: 10, ArchiveBytes: 10, StagingBytes: 10,
		Deadline: em.Time{Seconds: 1700000900}}
}

func coordination() em.Coordination {
	return em.Coordination{Lineage: ID(0x0c), Predecessors: []em.UUID{ID(0x0b)}, ConfigurationSHA256: Hash(0xcf)}
}

func guard() registry.Guard { return registry.Guard{Revision: 1, SHA256: Hash(0x9a)} }

// Designated is the node every record of the fixture designates.
func (f *Fixture) Designated() em.UUID { return f.designated }

// Enroll publishes the ENROLLED genesis: normal generation 22, transition
// 30. It also writes the first boot witness, as an enrollment step must
// (plan Q7: a registry without a witness refuses the boot).
func (f *Fixture) Enroll() {
	f.t.Helper()
	f.operator(func(cfg registry.Config) {
		genesis := em.Control{Registry: ID(0x0a), Cluster: f.cluster, Run: ID(2), Revision: 1,
			Transition: ID(0x30), Generation: ID(0x22), Designated: f.designated, Phase: em.PhaseEnrolled,
			Scope: scope(), Coordination: coordination(), Budget: budget()}
		r, err := registry.Enroll(context.Background(), cfg, genesis, guard())
		if err != nil {
			f.t.Fatal(err)
		}
		_, ref, err := r.Current()
		if err == nil {
			err = hostreg.WriteWitness(f.Binding.Witness, gate.Witness{Registry: ID(0x0a), Revision: 1, Control: ref, GuardRevision: 1})
		}
		// The approval replay directory and its ordinal pointer (C5): the
		// daemon never creates them.
		replay := filepath.Join(f.Binding.Witness, hostreg.ReplayDir)
		if err == nil {
			err = os.Mkdir(replay, 0o700)
		}
		if err == nil {
			err = os.WriteFile(filepath.Join(replay, hostreg.ReplayOrdinal), []byte("0\n"), 0o600)
		}
		if err != nil {
			f.t.Fatal(err)
		}
	})
}

// Current returns the current Control and its ref as the operator reads it.
func (f *Fixture) Current() (c em.Control, ref em.ObjectRef) {
	f.t.Helper()
	f.operator(func(cfg registry.Config) {
		r, err := registry.Open(context.Background(), cfg)
		if err == nil {
			c, ref, err = r.Current()
		}
		if err != nil {
			f.t.Fatal(err)
		}
	})
	return c, ref
}

// ActivatePlan returns the kind-2 object of an activation plan (action 1)
// of transition 31 to generation 23 that extends expected.
func (f *Fixture) ActivatePlan(expected em.ObjectRef) []byte {
	f.t.Helper()
	pred := em.PredecessorAuthority{Volume: ID(0x11), Authority: em.AuthorityRef{Tag: em.AuthorityNormalV1,
		NormalV1: em.NormalAuthorityV1{Volume: ID(0x11), Generation: ID(0x22), Configuration: ID(0x33), Epoch: 7,
			Owner: f.designated, Partner: f.other, Members: f.members, CoordinatorTerm: 9,
			OwnerIncarnation: ID(0x77), PartnerIncarnation: ID(0x88)}}}
	newLaunch := em.NodeLaunch{Node: f.designated, Incarnation: ID(0x79), Launch: ID(0x7a)}
	old := em.NodeLaunch{Node: f.other, Incarnation: ID(0x88), Launch: ID(0x89)}
	selected := em.Position{Volume: ID(0x11), Generation: ID(0x22), Configuration: ID(0x33), Epoch: 7, Sequence: 1}
	tail := selected
	tail.Sequence = 2
	succ := em.SuccessorDescriptor{Tag: em.AuthorityEmergency, Emergency: em.EmergencySuccessor{
		Volume: ID(0x11), Cluster: f.cluster, Run: ID(2), Generation: ID(0x23), Transition: ID(0x31),
		Designated: f.designated, Incarnation: newLaunch.Incarnation, Launch: newLaunch.Launch,
		Closure: closureKey(), Histories: []em.Position{{Volume: ID(0x11), Generation: ID(0x23),
			Configuration: ID(0x34), Epoch: 8}}, Members: f.members, Predecessors: []em.PredecessorAuthority{pred}}}
	suffix := em.RecordRef{Encoding: em.EncodingV1, Protection: em.ProtectionNormal, Frame: em.FrameRefV1{
		StreamKind: em.StreamOwner, Position: tail, SHA256: Hash(0xaa)}}
	p := em.Plan{Cluster: f.cluster, Run: ID(2), Transition: ID(0x31), Action: em.ActionActivate,
		ExpectedControl: expected, Generation: ID(0x23), Designated: f.designated, Scope: scope(),
		Predecessors: []em.History{{Volume: ID(0x11), Selected: selected, Suffix: []em.RecordRef{suffix}}},
		Members:      f.members, OldLaunches: []em.NodeLaunch{old},
		OldDomains:   []em.ViewDomain{{Launch: old, ServingGenerations: []em.UUID{ID(0x22)}, Views: []em.UUID{ID(0x5e)}}},
		PolicySHA256: Hash(0xb1), EnrollmentSHA256: Hash(0xb2), VerifierSHA256: Hash(0xb3),
		ProposedLaunches: []em.NodeLaunch{newLaunch}, FencePredecessors: []em.PredecessorAuthority{pred},
		Successors: []em.SuccessorDescriptor{succ}, Selected: []em.Position{selected},
		Coordination: coordination(), Budget: budget(), RequiredFeatures: em.PlanFeatures20}
	b, err := em.EncodePlanObject(p, em.Minor20)
	if err != nil {
		f.t.Fatal(err)
	}
	return b
}

// Intent publishes revision 2: the INTENT of the activation plan, approved
// by the test double.
func (f *Fixture) Intent() {
	f.t.Helper()
	cur, ref := f.Current()
	plan := f.ActivatePlan(ref)
	planRef, err := registry.ObjectRefOf(plan)
	if err != nil {
		f.t.Fatal(err)
	}
	approval, err := em.EncodeApprovalObject(em.Approval{Registry: ID(0x0a), Cluster: f.cluster, Transition: ID(0x31),
		Plan: planRef, Action: em.ActionActivate, Approver: em.Principal{Realm: ID(0x70), Subject: []byte("recovery-admin")},
		AdminHost: ID(0x71), AdminBoot: ID(0x72), UID: 1001, Connection: ID(0x73), PolicySHA256: Hash(0xb1),
		Nonce: ID(0x31), NotBefore: em.Time{Seconds: 1700000000}, NotAfter: em.Time{Seconds: 1700000600},
		AuditOrdinal: 1, KeyID: ID(0x5e)})
	if err != nil {
		f.t.Fatal(err)
	}
	approvalRef, err := registry.ObjectRefOf(approval)
	if err != nil {
		f.t.Fatal(err)
	}
	next := cur
	next.Revision, next.Previous = cur.Revision+1, &ref
	next.Transition, next.Generation, next.Designated = ID(0x31), ID(0x23), f.designated
	next.Phase, next.Plan, next.Approval, next.NamespaceSerial = em.PhaseIntent, &planRef, &approvalRef, 1
	f.cas(registry.Proposal{Expected: ref, Next: next, Guard: guard(), Objects: [][]byte{plan, approval}})
}

// Excluding publishes revision 3 (INTENT to EXCLUDING) under an
// emergency-mode policy mirror.
func (f *Fixture) Excluding() {
	f.t.Helper()
	f.Policy.Set(func(o *em.PolicyObservation) { o.Mode = em.PolicyModeEmergency; o.ModificationRevision++ })
	cur, ref := f.Current()
	next := cur
	next.Revision, next.Previous, next.Phase = cur.Revision+1, &ref, em.PhaseExcluding
	f.cas(registry.Proposal{Expected: ref, Next: next, Guard: guard()})
}

func (f *Fixture) cas(p registry.Proposal) {
	f.t.Helper()
	f.operator(func(cfg registry.Config) {
		r, err := registry.Open(context.Background(), cfg)
		if err == nil {
			_, err = r.CAS(context.Background(), p)
		}
		if err != nil {
			f.t.Fatalf("CAS to phase %d revision %d: %v", p.Next.Phase, p.Next.Revision, err)
		}
	})
}
