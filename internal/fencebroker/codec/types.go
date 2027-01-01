package codec

import (
	"crypto/sha256"
	"errors"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// Artefact kinds and forms (Takeover.md "Pinned fence artefact formats").
const (
	KindRequest     uint8 = 1
	KindAttestation uint8 = 2
	KindAllowlist   uint8 = 3
	// KindRecordedStop is defined in docs/spec/Fence-store.md, "Recorded stop".
	KindRecordedStop uint8 = 4

	// Form1 is the flat normal authority form (request and verifier 1.0).
	Form1 uint8 = 1
	// Form2 is the emergency form (request and verifier 2.0).
	Form2 uint8 = 2

	// MaxArtifact bounds every fence artefact, envelope included.
	MaxArtifact = 1 << 20

	// Datastore and DatastoreRoot are the only enrolled vm-bhyve datastore.
	Datastore     = "hfslab"
	DatastoreRoot = "zroot/bhyve/homelabfs-lab"

	// Policy bounds bound into the policy digest.
	PolicyName     = "native-vm-stop-v1"
	PolicyTotalMS  = 120000
	PolicyRPCMS    = 10000
	PolicyAttempts = 3

	signedTrailer = 32 + 64
)

// Mechanism is the pinned native-vm-stop-v1 mechanism UUID
// 31562d83-ba9a-477d-9c71-404bc8fa4b76.
var Mechanism = record.UUID{0x31, 0x56, 0x2d, 0x83, 0xba, 0x9a, 0x47, 0x7d, 0x9c, 0x71, 0x40, 0x4b, 0xc8, 0xfa, 0x4b, 0x76}

// EnrolledNames are the guests of the lab host. Its launch guard and its helper know no other one.
var EnrolledNames = []string{"hfs-test0", "hfs-test1", "hfs-test2"}

// AllowedNames are the only target names that an allowlist may enrol. The last one is the guest of a fourth node (docs/design/Fourth-node.md), which
// the lab host does not have.
var AllowedNames = []string{"hfs-test0", "hfs-test1", "hfs-test2", "hfs-test3"}

var signContext = []byte("HFS native-vm-stop-v1 attestation\x00")

var (
	// ErrMalformed: bytes or values violate the pinned layout.
	ErrMalformed = errors.New("fencecodec: malformed artefact")
	// ErrUnknownVersion: an unknown kind, version or form tuple.
	ErrUnknownVersion = errors.New("fencecodec: unknown kind, version or form")
	// ErrUnknownMechanism: the mechanism UUID is not native-vm-stop-v1.
	ErrUnknownMechanism = errors.New("fencecodec: unknown mechanism")
	// ErrWrongForm: a known form other than the one the reader is pinned to.
	ErrWrongForm = errors.New("fencecodec: wrong coverage form")
	// ErrWrongKey: the signing key is not the allowlist's attestation key.
	ErrWrongKey = errors.New("fencecodec: unknown attestation key")
	// ErrSignature: the Ed25519 signature does not verify.
	ErrSignature = errors.New("fencecodec: bad signature")
	// ErrTarget: allowlist digest or enrolled target mismatch.
	ErrTarget = errors.New("fencecodec: target not enrolled")
	// ErrBinding: run, recovery, plan or policy mismatch.
	ErrBinding = errors.New("fencecodec: request binding mismatch")
	// ErrCoverage: the attestation does not cover the claimed domain.
	ErrCoverage = errors.New("fencecodec: coverage mismatch")
	// ErrGuard: restart inhibition is not currently proven.
	ErrGuard = errors.New("fencecodec: guard continuity not proven")
	// ErrUnresolved: the attestation bytes are missing or differ from Ref.
	ErrUnresolved = errors.New("fencecodec: attestation bytes unresolved")
	// ErrViews: question, stop request and present inventory name different views.
	ErrViews = errors.New("fencecodec: views differ")
)

// NodeLaunch is the Emergency-format launch identity.
type NodeLaunch struct{ Node, Incarnation, Launch record.UUID }

// Target names the enrolled VM and its exact old launch.
type Target struct {
	VM     record.UUID
	Launch NodeLaunch
}

// ObjectRef identifies one complete emergency object.
type ObjectRef struct {
	Kind   uint16
	Length uint32
	SHA256 record.Hash
}

// AuthorityRef is tag 1 (normal Authority) or tag 2 (emergency volume and
// EmergencyAuthority ObjectRef). Only the fields of the selected tag are set.
type AuthorityRef struct {
	Tag       uint8
	Normal    record.Authority
	Volume    record.UUID
	Emergency ObjectRef
}

// PredecessorAuthority is one volume's exact old authority.
type PredecessorAuthority struct {
	Volume    record.UUID
	Authority AuthorityRef
}

// ProspectiveRef selects one Plan successor descriptor by index and hash.
type ProspectiveRef struct {
	Index            uint16
	DescriptorSHA256 record.Hash
}

// Form1Binding binds the approved plan digest and flat authority vectors.
type Form1Binding struct {
	PlanSHA256               record.Hash
	Predecessors, Successors []record.Authority
}

// Form2Binding binds the emergency Plan, its fence predecessors and the exact
// selected successor descriptors.
type Form2Binding struct {
	Plan              ObjectRef
	FencePredecessors []PredecessorAuthority
	SuccessorRefs     []ProspectiveRef
	Descriptors       [][]byte
}

// Request is a broker stop request. Only the binding of Form is set.
type Request struct {
	Form                          uint8
	Run                           record.UUID
	PolicySHA256, AllowlistSHA256 record.Hash
	Recovery                      record.UUID
	Target                        Target
	Form1                         Form1Binding
	Form2                         Form2Binding
	ServingGenerations, Views     []record.UUID
	Nonce                         record.Hash
	Authorization                 record.Artifact
}

// Observation records positive completion; every field must be 1.
type Observation struct{ Exit, NoDomain, NoReplacement uint8 }

// GuardBinding names the durable restart-inhibition tombstone revision.
type GuardBinding struct {
	Guard    record.UUID
	Revision uint64
	SHA256   record.Hash
}

// AttestationBody is the signed part of an attestation. Request holds the
// exact request artefact bytes.
type AttestationBody struct {
	Form                         uint8
	Request                      []byte
	Observation                  Observation
	Guard                        GuardBinding
	HostBoot, BrokerBoot         record.UUID
	Ordinal                      uint64
	Requested, Stopped, Observed record.Time
}

// SignedAttestation is a structurally decoded, not yet verified, attestation.
type SignedAttestation struct {
	Body      AttestationBody
	Request   Request
	BodyBytes []byte
	KeyID     record.Hash
	Signature [64]byte
}

// EnrolledTarget is one allowlisted disposable VM.
type EnrolledTarget struct {
	Name              string
	VM, Node, Cluster record.UUID
	ConfigPath        string
	ConfigSHA256      record.Hash
	Datasets          []uint64
	Disks             []record.Hash
}

// Allowlist is the broker's root-owned enrolment file.
type Allowlist struct {
	HostKeySHA256   record.Hash
	Datastore, Root string
	AttestationKey  [32]byte
	Targets         []EnrolledTarget
}

// PolicyDigest is SHA-256 of the pinned policy entry bytes.
func PolicyDigest() record.Hash {
	w := &writer{}
	w.blob([]byte(PolicyName))
	w.raw(Mechanism[:])
	w.u32(PolicyTotalMS)
	w.u32(PolicyRPCMS)
	w.u8(PolicyAttempts)
	return sha256.Sum256(w.b)
}
