package launchverify

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"reflect"
	"slices"

	"git.buetow.org/homelabfs/internal/fencebroker"
	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	em "git.buetow.org/homelabfs/internal/journal/emergency"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// ErrRefused wraps every refusal of the verifier.
var ErrRefused = errors.New("launchverify: launch evidence refused")

// Reader is the read-only view of the host broker's store.
type Reader = fencebroker.Reader

// Pins are the enrollment pins of the binding file. All are required.
type Pins struct {
	Run, HostBoot                                       em.UUID
	PolicySHA256, AllowlistSHA256, AttestationKeySHA256 [32]byte
}

func (p Pins) complete() bool {
	return p.Run != (em.UUID{}) && p.HostBoot != (em.UUID{}) && p.PolicySHA256 != ([32]byte{}) &&
		p.AllowlistSHA256 != ([32]byte{}) && p.AttestationKeySHA256 != ([32]byte{})
}

// New is the only constructor. With a pin missing or no broker store it
// returns the refusing default.
func New(p Pins, broker Reader) em.LaunchEvidenceVerifier {
	if !p.complete() || broker == nil {
		return em.DefaultLaunchEvidenceVerifier()
	}
	return &verifier{pins: p, broker: broker}
}

type verifier struct {
	pins   Pins
	broker Reader
}

func refuse(format string, a ...any) error {
	return fmt.Errorf("%w: %w", ErrRefused, fmt.Errorf(format, a...))
}

// setMagic starts an attestation set.
var setMagic = []byte("HFS-LAUNCH-ATTESTATIONS-1\x00")

// EncodeSet returns the attestation set of the given signed attestations:
// the magic, count:u16, then length:u32 and the bytes of each, big endian.
func EncodeSet(attestations [][]byte) ([]byte, error) {
	if len(attestations) == 0 || len(attestations) > em.MaxArray {
		return nil, refuse("attestation set of %d", len(attestations))
	}
	out := binary.BigEndian.AppendUint16(slices.Clone(setMagic), uint16(len(attestations)))
	for _, a := range attestations {
		if len(a) == 0 || len(a) > codec.MaxArtifact {
			return nil, refuse("attestation of %d bytes", len(a))
		}
		out = append(binary.BigEndian.AppendUint32(out, uint32(len(a))), a...)
	}
	return out, nil
}

// DecodeSet is strict: the magic, a nonzero count, exact lengths and no
// trailing byte.
func DecodeSet(b []byte) ([][]byte, error) {
	if !bytes.HasPrefix(b, setMagic) || len(b) < len(setMagic)+2 {
		return nil, refuse("not an attestation set")
	}
	b = b[len(setMagic):]
	n := int(binary.BigEndian.Uint16(b))
	b = b[2:]
	if n == 0 || n > em.MaxArray {
		return nil, refuse("attestation set of %d", n)
	}
	out := make([][]byte, 0, n)
	for range n {
		if len(b) < 4 {
			return nil, refuse("truncated attestation set")
		}
		size := int(binary.BigEndian.Uint32(b))
		b = b[4:]
		if size == 0 || size > codec.MaxArtifact || size > len(b) {
			return nil, refuse("truncated attestation set")
		}
		out, b = append(out, b[:size]), b[size:]
	}
	if len(b) != 0 {
		return nil, refuse("trailing bytes after the attestation set")
	}
	return out, nil
}

// VMGuard is one fenced VM's tombstone binding.
type VMGuard struct {
	VM    record.UUID
	Guard codec.GuardBinding
}

// guardMagic starts the derivation input.
var guardMagic = []byte("HFS-LAUNCH-GUARD-1\x00")

// DeriveGuard is the single launch-guard state of a set of fenced VMs:
// the revision is the sum of the tombstone revisions (each only grows,
// so the sum only grows), and the digest is SHA-256 over the magic,
// count:u16 and, sorted by VM, vm || guard || revision:u64 ||
// tombstone SHA-256. An empty set, a duplicate VM or a revision 0 has no
// guard.
func DeriveGuard(set []VMGuard) (revision uint64, digest [32]byte, err error) {
	if len(set) == 0 || len(set) > em.MaxArray {
		return 0, digest, refuse("guard of %d fenced VMs", len(set))
	}
	sorted := slices.Clone(set)
	slices.SortFunc(sorted, func(a, b VMGuard) int { return bytes.Compare(a.VM[:], b.VM[:]) })
	in := binary.BigEndian.AppendUint16(slices.Clone(guardMagic), uint16(len(sorted)))
	for i, g := range sorted {
		if g.Guard.Revision == 0 || i > 0 && sorted[i-1].VM == g.VM || revision+g.Guard.Revision < revision {
			return 0, digest, refuse("guard set: VM %v", g.VM)
		}
		revision += g.Guard.Revision
		in = append(append(in, g.VM[:]...), g.Guard.Guard[:]...)
		in = append(binary.BigEndian.AppendUint64(in, g.Guard.Revision), g.Guard.SHA256[:]...)
	}
	return revision, sha256.Sum256(in), nil
}

// allowlist loads the broker allowlist and checks it against the pins.
func allowlist(p Pins, broker Reader) ([]byte, codec.Allowlist, error) {
	raw, err := broker.Get(fencebroker.AllowlistPath)
	if err != nil {
		return nil, codec.Allowlist{}, refuse("unreadable broker allowlist: %v", err)
	}
	if sha256.Sum256(raw) != p.AllowlistSHA256 {
		return nil, codec.Allowlist{}, refuse("broker allowlist differs from the pinned digest")
	}
	allow, err := codec.DecodeAllowlist(raw)
	if err != nil {
		return nil, codec.Allowlist{}, refuse("broker allowlist: %v", err)
	}
	if sha256.Sum256(allow.AttestationKey[:]) != p.AttestationKeySHA256 {
		return nil, codec.Allowlist{}, refuse("attestation key differs from the pinned key")
	}
	return raw, allow, nil
}

// vmOf is the enrolled VM of a node; exactly one target must name it.
func vmOf(allow codec.Allowlist, node em.UUID) (record.UUID, error) {
	var vm record.UUID
	found := 0
	for _, t := range allow.Targets {
		if t.Node == record.UUID(node) {
			vm, found = t.VM, found+1
		}
	}
	if found != 1 {
		return vm, refuse("node %x has %d enrolled targets", node[:4], found)
	}
	return vm, nil
}

func codecLaunch(l em.NodeLaunch) codec.NodeLaunch {
	return codec.NodeLaunch{Node: record.UUID(l.Node), Incarnation: record.UUID(l.Incarnation), Launch: record.UUID(l.Launch)}
}

func recordUUIDs(in []em.UUID) []record.UUID {
	out := make([]record.UUID, len(in))
	for i, u := range in {
		out[i] = record.UUID(u)
	}
	return out
}

// PlanGuard derives the launch-guard state of the VMs plan fences from
// the broker's tombstones. Every old launch must have an enrolled VM
// whose tombstone revokes it; a Plan that fences nothing has no guard.
func PlanGuard(p Pins, broker Reader, plan em.Plan) (uint64, [32]byte, error) {
	if !p.complete() || broker == nil {
		return 0, [32]byte{}, refuse("no broker store or incomplete pins")
	}
	_, allow, err := allowlist(p, broker)
	if err != nil {
		return 0, [32]byte{}, err
	}
	set := make([]VMGuard, 0, len(plan.OldLaunches))
	for _, l := range plan.OldLaunches {
		vm, err := vmOf(allow, l.Node)
		if err != nil {
			return 0, [32]byte{}, err
		}
		g, err := fencebroker.ReadGuard(broker, vm, codecLaunch(l))
		if err != nil {
			return 0, [32]byte{}, refuse("guard: %v", err)
		}
		set = append(set, VMGuard{VM: vm, Guard: g})
	}
	return DeriveGuard(set)
}

// noResolver and noGuards satisfy codec.NewVerifier; this package calls
// only Check and does coverage and guard continuity itself.
type noResolver struct{}

func (noResolver) Resolve(record.Hash) ([]byte, error) { return nil, errors.New("unused") }

type noGuards struct{}

func (noGuards) Current(record.UUID, codec.NodeLaunch, codec.GuardBinding) error {
	return errors.New("unused")
}

// binding is what every request of this evidence must carry, resolved
// from the Plan itself.
func binding(e em.LaunchEvidence, plan em.Plan, minor uint16) (codec.Form2Binding, error) {
	b := codec.Form2Binding{Plan: codec.ObjectRef{Kind: uint16(e.Plan.Kind), Length: e.Plan.Length, SHA256: e.Plan.SHA256}}
	for _, p := range plan.FencePredecessors {
		c := codec.PredecessorAuthority{Volume: record.UUID(p.Volume)}
		switch a := p.Authority; a.Tag {
		case em.AuthorityNormalV1:
			n := a.NormalV1
			c.Authority = codec.AuthorityRef{Tag: 1, Normal: record.Authority{Volume: record.UUID(n.Volume),
				Generation: record.UUID(n.Generation), Configuration: record.UUID(n.Configuration), Epoch: n.Epoch,
				Owner: record.UUID(n.Owner), Partner: record.UUID(n.Partner), Members: recordUUIDs(n.Members),
				CoordinatorTerm: n.CoordinatorTerm, OwnerIncarnation: record.UUID(n.OwnerIncarnation),
				PartnerIncarnation: record.UUID(n.PartnerIncarnation)}}
		case em.AuthorityEmergency:
			c.Authority = codec.AuthorityRef{Tag: 2, Volume: record.UUID(a.VolumeID),
				Emergency: codec.ObjectRef{Kind: uint16(a.Emergency.Kind), Length: a.Emergency.Length, SHA256: a.Emergency.SHA256}}
		default:
			return b, refuse("fence predecessor tag %d has no form-2 encoding", a.Tag)
		}
		b.FencePredecessors = append(b.FencePredecessors, c)
	}
	for _, r := range e.SuccessorRefs {
		if int(r.Index) >= len(plan.Successors) {
			return b, refuse("successor ref index %d", r.Index)
		}
		d, err := plan.Successors[r.Index].Encode(minor)
		if err != nil {
			return b, refuse("successor descriptor: %v", err)
		}
		b.SuccessorRefs = append(b.SuccessorRefs, codec.ProspectiveRef{Index: r.Index, DescriptorSHA256: r.DescriptorSHA256})
		b.Descriptors = append(b.Descriptors, d)
	}
	return b, nil
}

func unionOf(domains []em.ViewDomain, pick func(em.ViewDomain) []em.UUID) []em.UUID {
	var out []em.UUID
	for _, d := range domains {
		out = append(out, pick(d)...)
	}
	slices.SortFunc(out, func(a, b em.UUID) int { return bytes.Compare(a[:], b[:]) })
	return slices.Compact(out)
}

// VerifyLaunchEvidence implements em.LaunchEvidenceVerifier. The caller
// (em.CheckLaunchEvidence) has bound e to the exact Plan bytes.
func (v *verifier) VerifyLaunchEvidence(e em.LaunchEvidence, plan em.Plan, minor uint16) error {
	if e.VerifierVersion != 2 || e.CoverageForm != em.CoverageProspective || e.RequestMajor != 2 || e.RequestMinor != 0 {
		return fmt.Errorf("%w: verifier_version %d, coverage form %d", em.ErrVerifierUnimplemented, e.VerifierVersion, e.CoverageForm)
	}
	switch {
	case e.Mechanism != em.UUID(codec.Mechanism):
		return refuse("mechanism %x is not native-vm-stop-v1", e.Mechanism[:4])
	case v.pins.PolicySHA256 != codec.PolicyDigest():
		return refuse("pinned broker policy is not native-vm-stop-v1")
	case plan.Run != v.pins.Run:
		return refuse("plan run differs from the enrolled run")
	case len(plan.OldLaunches) == 0 || len(plan.OldDomains) != len(plan.OldLaunches):
		return refuse("plan fences %d launches with %d domains", len(plan.OldLaunches), len(plan.OldDomains))
	}
	generations := unionOf(plan.OldDomains, func(d em.ViewDomain) []em.UUID { return d.ServingGenerations })
	views := unionOf(plan.OldDomains, func(d em.ViewDomain) []em.UUID { return d.Views })
	if !slices.Equal(e.ServingGenerations, generations) || !slices.Equal(e.Views, views) {
		return refuse("serving generations or views differ from the plan's old domains")
	}
	rawAllow, allow, err := allowlist(v.pins, v.broker)
	if err != nil {
		return err
	}
	want, err := binding(e, plan, minor)
	if err != nil {
		return err
	}
	// Rule 3: run and recovery are the Plan's run and transition, exactly.
	cv, err := codec.NewVerifier(codec.Pins{Form: codec.Form2, Run: record.UUID(plan.Run), Recovery: record.UUID(plan.Transition),
		Plan: want.Plan, AllowlistSHA256: v.pins.AllowlistSHA256, Allowlist: rawAllow}, noResolver{}, noGuards{})
	if err != nil {
		return refuse("verifier pins: %v", err)
	}
	set, err := v.broker.Get(fencebroker.AttestationPath(e.Attestation.SHA256))
	if err != nil {
		return refuse("unresolved attestation set: %v", err)
	}
	if uint64(len(set)) != e.Attestation.Length || sha256.Sum256(set) != e.Attestation.SHA256 {
		return refuse("attestation set differs from its artifact reference")
	}
	attestations, err := DecodeSet(set)
	if err != nil {
		return err
	}
	// Rule 1: one attestation per old launch, in the Plan's order.
	if len(attestations) != len(plan.OldLaunches) {
		return refuse("%d attestations for %d old launches", len(attestations), len(plan.OldLaunches))
	}
	guards := make([]VMGuard, 0, len(attestations))
	for i, raw := range attestations {
		g, err := v.one(cv, allow, raw, plan.OldLaunches[i], plan.OldDomains[i], want)
		if err != nil {
			return fmt.Errorf("%w (old launch %d)", err, i)
		}
		guards = append(guards, g)
	}
	// Rule 2: the single guard is derived from exactly these tombstones.
	revision, digest, err := DeriveGuard(guards)
	if err != nil {
		return err
	}
	if e.GuardRevision != revision || e.GuardSHA256 != digest {
		return refuse("guard revision %d or digest differs from the tombstones (revision %d)", e.GuardRevision, revision)
	}
	return nil
}

// one verifies the attestation of one old launch and returns its VM's
// current tombstone binding.
func (v *verifier) one(cv *codec.Verifier, allow codec.Allowlist, raw []byte, launch em.NodeLaunch, domain em.ViewDomain, want codec.Form2Binding) (VMGuard, error) {
	s, err := cv.Check(raw)
	if err != nil {
		return VMGuard{}, refuse("attestation: %v", err)
	}
	r := s.Request
	vm, err := vmOf(allow, launch.Node)
	if err != nil {
		return VMGuard{}, err
	}
	switch {
	case domain.Launch != launch:
		return VMGuard{}, refuse("plan domain names another launch")
	case r.Target.VM != vm || r.Target.Launch != codecLaunch(launch):
		return VMGuard{}, refuse("attestation covers another launch")
	case !reflect.DeepEqual(r.Form2, want):
		return VMGuard{}, refuse("request binding differs from the plan's predecessors, successor refs or descriptors")
	case !slices.Equal(r.ServingGenerations, recordUUIDs(domain.ServingGenerations)) || !slices.Equal(r.Views, recordUUIDs(domain.Views)):
		return VMGuard{}, refuse("request covers other serving generations or views than the plan's domain")
	case s.Body.HostBoot != record.UUID(v.pins.HostBoot):
		return VMGuard{}, refuse("attested on another host boot")
	}
	g, err := fencebroker.ReadGuard(v.broker, vm, codecLaunch(launch))
	if err != nil {
		return VMGuard{}, refuse("guard: %v", err)
	}
	if g != s.Body.Guard {
		return VMGuard{}, refuse("tombstone of VM %v is at revision %d, attested %d", vm, g.Revision, s.Body.Guard.Revision)
	}
	return VMGuard{VM: vm, Guard: g}, nil
}
