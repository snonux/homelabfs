package codec

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/fence"
)

// Pins are the run's approved facts one verifier is bound to. Form 1 pins
// PlanSHA256 and leaves Plan zero; form 2 pins Plan and leaves PlanSHA256
// zero. Allowlist holds the exact allowlist bytes whose digest the plan pins.
type Pins struct {
	Form            uint8
	Run, Recovery   record.UUID
	PlanSHA256      record.Hash
	Plan            ObjectRef
	AllowlistSHA256 record.Hash
	Allowlist       []byte
}

// Resolver returns the stored bytes named by a FENCE attestation reference.
type Resolver interface {
	Resolve(record.Hash) ([]byte, error)
}

// GuardState proves that the attested restart-inhibition guard of vm is
// still current, and that the end of launch was seen before any later launch of vm was
// allowed. Any error refuses the attestation. This is the first check; after a
// recovery launch the broker's recorded stop takes its place (Takeover, part 8, T2).
type GuardState interface {
	Current(vm record.UUID, launch NodeLaunch, guard GuardBinding) error
}

// Verifier is the pinned native-vm-stop-v1 attestation verifier. It
// implements fence.Verifier.
type Verifier struct {
	pins     Pins
	allow    Allowlist
	pub      ed25519.PublicKey
	keyID    record.Hash
	resolver Resolver
	guards   GuardState
}

func validPins(p Pins) error {
	if err := checkForm(p.Form); err != nil {
		return err
	}
	var zero record.UUID
	plan := p.Form == Form1 && p.Plan == (ObjectRef{}) ||
		p.Form == Form2 && p.PlanSHA256 == (record.Hash{}) && validObjectRef(p.Plan, 2)
	if p.Run == zero || p.Recovery == zero || !plan {
		return fmt.Errorf("%w: verifier pins", ErrMalformed)
	}
	if sha256.Sum256(p.Allowlist) != p.AllowlistSHA256 {
		return fmt.Errorf("%w: allowlist bytes do not match the pinned digest", ErrTarget)
	}
	return nil
}

// NewVerifier checks the pins and decodes the pinned allowlist.
func NewVerifier(p Pins, r Resolver, g GuardState) (*Verifier, error) {
	if r == nil || g == nil {
		return nil, fmt.Errorf("%w: resolver and guard state are required", ErrMalformed)
	}
	if err := validPins(p); err != nil {
		return nil, err
	}
	allow, err := DecodeAllowlist(p.Allowlist)
	if err != nil {
		return nil, err
	}
	pub := ed25519.PublicKey(slices.Clone(allow.AttestationKey[:]))
	return &Verifier{pins: p, allow: allow, pub: pub, keyID: sha256.Sum256(pub), resolver: r, guards: g}, nil
}

// Verify implements fence.Verifier: the stored bytes must hash to a.Ref,
// pass Check, cover a's exact launch and views, and have a current guard.
func (v *Verifier) Verify(a fence.Attestation) error {
	raw, err := v.resolver.Resolve(a.Ref)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrUnresolved, err)
	}
	if sha256.Sum256(raw) != a.Ref {
		return fmt.Errorf("%w: stored bytes differ from the reference", ErrUnresolved)
	}
	s, err := v.Check(raw)
	if err != nil {
		return err
	}
	if err := covers(s.Request, a); err != nil {
		return err
	}
	if err := v.guards.Current(s.Request.Target.VM, s.Request.Target.Launch, s.Body.Guard); err != nil {
		return fmt.Errorf("%w: %v", ErrGuard, err)
	}
	return nil
}

// Check verifies envelope, key, signature, payload, bindings and enrolment
// of one signed attestation, in that order.
func (v *Verifier) Check(raw []byte) (SignedAttestation, error) {
	body, s, err := splitSigned(raw, v.pins.Form)
	if err != nil {
		return SignedAttestation{}, err
	}
	if s.KeyID != v.keyID {
		return SignedAttestation{}, ErrWrongKey
	}
	if !ed25519.Verify(v.pub, signedMessage(body), s.Signature[:]) {
		return SignedAttestation{}, ErrSignature
	}
	if s, err = decodeSignedPayload(s, v.pins.Form); err != nil {
		return SignedAttestation{}, err
	}
	return s, v.bound(s.Request)
}

func (v *Verifier) bound(r Request) error {
	p := v.pins
	if r.Run != p.Run || r.Recovery != p.Recovery || r.PolicySHA256 != PolicyDigest() ||
		r.Form1.PlanSHA256 != p.PlanSHA256 || r.Form2.Plan != p.Plan {
		return ErrBinding
	}
	if r.AllowlistSHA256 != p.AllowlistSHA256 || !v.allow.enrolled(r.Target) {
		return ErrTarget
	}
	return nil
}

// covers requires the exact launch and every claimed view to be signed.
func covers(r Request, a fence.Attestation) error {
	l := r.Target.Launch
	if a.Launch != (record.Launch{Node: l.Node, Incarnation: l.Incarnation}) {
		return fmt.Errorf("%w: launch", ErrCoverage)
	}
	for _, view := range a.Views {
		if _, ok := slices.BinarySearchFunc(r.Views, view, compareUUID); !ok {
			return fmt.Errorf("%w: view %x", ErrCoverage, view)
		}
	}
	return nil
}

func compareUUID(a, b record.UUID) int { return bytes.Compare(a[:], b[:]) }
