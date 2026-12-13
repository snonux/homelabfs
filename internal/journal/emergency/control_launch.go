package emergency

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"reflect"
)

// LaunchEvidence coverage forms (l.420-437).
const (
	CoverageFlatNormal  uint8 = 1 // existing flat normal codec, request 1.0
	CoverageProspective uint8 = 2 // pre-authority emergency exclusion, request 2.0
)

// ErrVerifierUnimplemented is the production LaunchEvidence verdict until
// the lv3 strict artifact codec and verifier exist (l.414-416, D11).
var ErrVerifierUnimplemented = errors.New("emergency: launch evidence verifier unimplemented; use refused")

// LaunchEvidence is object kind 8 (l.402). The codec decodes the shape
// only: the attestation artifact, guard continuity and coverage are proved
// by a LaunchEvidenceVerifier, whose production value refuses.
type LaunchEvidence struct {
	Registry, Cluster, Transition UUID
	Plan                          ObjectRef // kind 2
	PolicySHA256                  [32]byte
	Node                          NodeLaunch
	OldLaunches                   []NodeLaunch
	ServingGenerations            []UUID
	Views                         []UUID
	GuardRevision                 uint64
	GuardSHA256                   [32]byte
	Fence                         []RecordRef
	Mechanism                     UUID
	RequestMajor, RequestMinor    uint16
	CoverageForm                  uint8
	SuccessorRefs                 []ProspectiveRef
	VerifierVersion               uint16
	Attestation                   ArtifactV1
}

// Validate enforces the shape. Form 1 is request 1.0 with no successor refs
// and exists only in 2.0; form 2 is request 2.0, verifier_version 2 and at
// least one successor ref; 2.1 admits form 2 only (D3). The attestation is
// an Artifact of kind 5 (external fence attestation).
func (e LaunchEvidence) Validate(minor uint16) error {
	if err := checkMinor(minor); err != nil {
		return err
	}
	if err := requireUUIDs(namedUUID{"registry", e.Registry}, namedUUID{"cluster", e.Cluster},
		namedUUID{"transition", e.Transition}, namedUUID{"mechanism", e.Mechanism}); err != nil {
		return err
	}
	if err := e.Plan.Expect(KindPlan); err != nil {
		return err
	}
	if err := e.Node.Validate(); err != nil {
		return err
	}
	if err := checkLaunchSet("old launch", e.OldLaunches, MaxArray); err != nil {
		return err
	}
	if err := checkUUIDSet("serving generation", e.ServingGenerations, MaxArray); err != nil {
		return err
	}
	if err := checkUUIDSet("view", e.Views, MaxArray); err != nil {
		return err
	}
	if e.GuardRevision == 0 {
		return fmt.Errorf("%w: guard revision 0", ErrValue)
	}
	if err := CheckRecordRefSet(e.Fence, minor); err != nil {
		return err
	}
	if err := e.checkForm(minor); err != nil {
		return err
	}
	return e.Attestation.validate(ArtifactFenceAttestation)
}

func (e LaunchEvidence) checkForm(minor uint16) error {
	switch {
	case e.CoverageForm == CoverageFlatNormal && minor == Minor20:
		if e.RequestMajor != 1 || e.RequestMinor != 0 || len(e.SuccessorRefs) != 0 || e.VerifierVersion == 0 {
			return fmt.Errorf("%w: form 1 needs request 1.0, no successor refs and a verifier version", ErrValue)
		}
	case e.CoverageForm == CoverageProspective:
		if e.RequestMajor != 2 || e.RequestMinor != 0 || e.VerifierVersion != 2 || len(e.SuccessorRefs) == 0 {
			return fmt.Errorf("%w: form 2 needs request 2.0, verifier 2 and successor refs", ErrValue)
		}
	default:
		return fmt.Errorf("%w: coverage form %d in 2.%d", ErrValue, e.CoverageForm, minor)
	}
	if len(e.SuccessorRefs) > MaxArray {
		return fmt.Errorf("%w: %d successor refs", ErrBound, len(e.SuccessorRefs))
	}
	return checkProspectiveSet(e.SuccessorRefs)
}

// LaunchEvidenceVerifier proves a LaunchEvidence against its Plan: the
// pinned strict artifact codec, guard continuity and full coverage
// (l.414-416). Simulations and unit tests may inject a test double (D11);
// it lives only in test code and no configuration or flag selects it.
type LaunchEvidenceVerifier interface {
	VerifyLaunchEvidence(e LaunchEvidence, plan Plan, minor uint16) error
}

type refusingVerifier struct{}

func (refusingVerifier) VerifyLaunchEvidence(e LaunchEvidence, _ Plan, _ uint16) error {
	return fmt.Errorf("%w: verifier_version %d, coverage form %d", ErrVerifierUnimplemented, e.VerifierVersion, e.CoverageForm)
}

// DefaultLaunchEvidenceVerifier is the only production verifier: it refuses
// every verifier_version until lv3 exists.
func DefaultLaunchEvidenceVerifier() LaunchEvidenceVerifier { return refusingVerifier{} }

// CheckLaunchEvidence binds e to the exact Plan object bytes of the minor
// (ref, cluster, transition, policy, old launches, a proposed launch, and
// each successor ref's index and descriptor hash) and then asks v, or the
// refusing default when v is nil. Every local check passing never replaces
// the verifier's verdict.
func CheckLaunchEvidence(e LaunchEvidence, planObject []byte, minor uint16, v LaunchEvidenceVerifier) error {
	if err := e.Validate(minor); err != nil {
		return err
	}
	plan, err := DecodePlanObject(planObject, minor)
	if err != nil {
		return err
	}
	ref := ObjectRef{Kind: KindPlan, Length: uint32(len(planObject)), SHA256: sha256.Sum256(planObject)}
	if e.Plan != ref {
		return fmt.Errorf("%w: launch evidence names another plan", ErrRefMismatch)
	}
	if e.Cluster != plan.Cluster || e.Transition != plan.Transition || e.PolicySHA256 != plan.PolicySHA256 {
		return fmt.Errorf("%w: launch evidence cluster, transition or policy differs from the plan", ErrValue)
	}
	if !reflect.DeepEqual(e.OldLaunches, plan.OldLaunches) {
		return fmt.Errorf("%w: launch evidence old launches differ from the plan", ErrValue)
	}
	proposed := false
	for _, l := range plan.ProposedLaunches {
		proposed = proposed || l == e.Node
	}
	if !proposed {
		return fmt.Errorf("%w: launch evidence node is not a proposed launch", ErrValue)
	}
	for _, p := range e.SuccessorRefs {
		if int(p.Index) >= len(plan.Successors) {
			return fmt.Errorf("%w: successor ref index %d of %d", ErrBound, p.Index, len(plan.Successors))
		}
		desc, err := plan.Successors[p.Index].Encode(minor)
		if err != nil {
			return err
		}
		if sha256.Sum256(desc) != p.DescriptorSHA256 {
			return fmt.Errorf("%w: successor ref %d hash", ErrRefMismatch, p.Index)
		}
	}
	if v == nil {
		v = DefaultLaunchEvidenceVerifier()
	}
	return v.VerifyLaunchEvidence(e, plan, minor)
}

// EncodeLaunchEvidence validates e for the minor and returns its payload.
func EncodeLaunchEvidence(e LaunchEvidence, minor uint16) ([]byte, error) {
	if err := e.Validate(minor); err != nil {
		return nil, err
	}
	w := &cwriter{}
	w.uuid(e.Registry)
	w.uuid(e.Cluster)
	w.uuid(e.Transition)
	w.objectRef(e.Plan)
	w.raw(e.PolicySHA256[:])
	w.nodeLaunch(e.Node)
	w.launches(e.OldLaunches)
	w.uuids(e.ServingGenerations)
	w.uuids(e.Views)
	w.u64(e.GuardRevision)
	w.raw(e.GuardSHA256[:])
	w.recordRefs(e.Fence, minor)
	w.uuid(e.Mechanism)
	w.u16(e.RequestMajor)
	w.u16(e.RequestMinor)
	w.u8(e.CoverageForm)
	w.prospective(e.SuccessorRefs)
	w.u16(e.VerifierVersion)
	w.artifact(e.Attestation)
	return w.b, w.err
}

// DecodeLaunchEvidence decodes and validates exactly one payload.
func DecodeLaunchEvidence(payload []byte, minor uint16) (LaunchEvidence, error) {
	if err := checkMinor(minor); err != nil {
		return LaunchEvidence{}, err
	}
	r := &reader{b: payload}
	e := LaunchEvidence{Registry: r.uuid(), Cluster: r.uuid(), Transition: r.uuid(), Plan: r.objectRef()}
	e.PolicySHA256 = r.hash()
	e.Node = r.nodeLaunch()
	e.OldLaunches = r.launches(MaxArray)
	e.ServingGenerations, e.Views = r.uuids(MaxArray), r.uuids(MaxArray)
	e.GuardRevision, e.GuardSHA256 = r.u64(), r.hash()
	e.Fence = r.recordRefs(minor)
	e.Mechanism = r.uuid()
	e.RequestMajor, e.RequestMinor = r.u16(), r.u16()
	e.CoverageForm = r.u8()
	e.SuccessorRefs = r.prospectiveSet()
	e.VerifierVersion = r.u16()
	e.Attestation = r.artifact()
	return finishDecode(r, e, LaunchEvidence.Validate, minor)
}

// prospectiveSet reads array<ProspectiveRef> of up to 4096 entries.
func (r *reader) prospectiveSet() []ProspectiveRef {
	n := r.count(MaxArray, prospectiveRefLen)
	if n == 0 {
		return nil
	}
	out := make([]ProspectiveRef, n)
	for i := range out {
		out[i] = ProspectiveRef{Index: r.u16(), DescriptorSHA256: r.hash()}
	}
	return out
}

// EncodeLaunchEvidenceObject returns the complete kind-8 object of the minor.
func EncodeLaunchEvidenceObject(e LaunchEvidence, minor uint16) ([]byte, error) {
	return encodeTypedObject(KindLaunchEvidence, e, minor, EncodeLaunchEvidence)
}

// DecodeLaunchEvidenceObject decodes a complete kind-8 object of the minor.
func DecodeLaunchEvidenceObject(b []byte, minor uint16) (LaunchEvidence, error) {
	return decodeTypedObject(b, KindLaunchEvidence, minor, DecodeLaunchEvidence)
}
