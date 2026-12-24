package codec

import (
	"crypto/ed25519"
	"crypto/sha256"
	"fmt"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// The recorded stop: the broker's signed answer that a launch ended and that its
// revocation still stood when a node asked (docs/spec/Fence-store.md, "Recorded
// stop"). It is no attestation, and no attestation verifier accepts it.

const recordedForm uint8 = 0

var recordedContext = []byte("HFS native-vm-stop-v1 recorded stop\x00")

// StopQuestion is what one attempt asks. Nonce is new and random for each question.
// Proof is SHA-256 of the signed attestation of the stop of Target.
type StopQuestion struct {
	Run, Attempt record.UUID
	Nonce        record.Hash
	Target       Target
	Proof        record.Hash
}

// Valid reports whether no part of the question is missing.
func (q StopQuestion) Valid() bool {
	var id record.UUID
	var h record.Hash
	return q.Run != id && q.Attempt != id && q.Nonce != h && q.Target.VM != id && validLaunch(q.Target.Launch) && q.Proof != h
}

// RecordedStop is the body of the answer. Guard is the present tombstone.
type RecordedStop struct {
	Question        StopQuestion
	AllowlistSHA256 record.Hash
	Guard           GuardBinding
}

func (s RecordedStop) valid() bool {
	return s.Question.Valid() && s.AllowlistSHA256 != (record.Hash{}) &&
		s.Guard.Guard != (record.UUID{}) && s.Guard.Revision >= 1 && s.Guard.SHA256 != (record.Hash{})
}

// SignRecordedStop returns body || key_id || Ed25519 signature. Only
// fencebroker.Broker.RecordedStop calls it, after its checks.
func SignRecordedStop(s RecordedStop, key ed25519.PrivateKey) ([]byte, error) {
	if len(key) != ed25519.PrivateKeySize || !s.valid() {
		return nil, fmt.Errorf("%w: recorded stop or key", ErrMalformed)
	}
	w := &writer{}
	w.uuid(s.Question.Run)
	w.uuid(s.Question.Attempt)
	w.hash(s.Question.Nonce)
	writeTarget(w, s.Question.Target)
	w.hash(s.Question.Proof)
	w.hash(s.AllowlistSHA256)
	w.uuid(s.Guard.Guard)
	w.u64(s.Guard.Revision)
	w.hash(s.Guard.SHA256)
	body := appendEnvelope(nil, KindRecordedStop, recordedForm, w.b)
	id := sha256.Sum256(key.Public().(ed25519.PublicKey))
	sig := ed25519.Sign(key, recordedMessage(body))
	return append(append(body, id[:]...), sig...), nil
}

func recordedMessage(body []byte) []byte {
	return append(append([]byte(nil), recordedContext...), body...)
}

// OpenRecordedStop checks envelope, key, signature and payload under pub.
func OpenRecordedStop(data []byte, pub ed25519.PublicKey) (RecordedStop, error) {
	if len(pub) != ed25519.PublicKeySize {
		return RecordedStop{}, ErrWrongKey
	}
	payload, n, err := parseEnvelope(data, KindRecordedStop, recordedForm)
	if err != nil {
		return RecordedStop{}, err
	}
	if len(data)-n != signedTrailer {
		return RecordedStop{}, fmt.Errorf("%w: signature trailer", ErrMalformed)
	}
	if record.Hash(data[n:n+32]) != sha256.Sum256(pub) {
		return RecordedStop{}, ErrWrongKey
	}
	if !ed25519.Verify(pub, recordedMessage(data[:n]), data[n+32:]) {
		return RecordedStop{}, ErrSignature
	}
	r := &reader{b: payload}
	s := RecordedStop{
		Question:        StopQuestion{Run: r.uuid(), Attempt: r.uuid(), Nonce: r.hash(), Target: readTarget(r), Proof: r.hash()},
		AllowlistSHA256: r.hash(),
		Guard:           GuardBinding{Guard: r.uuid(), Revision: r.u64(), SHA256: r.hash()},
	}
	if !r.done() || !s.valid() {
		return RecordedStop{}, fmt.Errorf("%w: recorded stop payload", ErrMalformed)
	}
	return s, nil
}

// OpenAttestation decodes an attestation of either form and checks its key and
// signature, and nothing about its run, plan or guard: use Verifier for a proof of
// the own attempt.
func OpenAttestation(data []byte, pub ed25519.PublicKey) (SignedAttestation, error) {
	if len(pub) != ed25519.PublicKeySize {
		return SignedAttestation{}, ErrWrongKey
	}
	form := Form1
	if len(data) > 13 && data[13] == Form2 {
		form = Form2
	}
	s, err := DecodeAttestation(data, form)
	if err != nil {
		return SignedAttestation{}, err
	}
	if s.KeyID != sha256.Sum256(pub) {
		return SignedAttestation{}, ErrWrongKey
	}
	if !ed25519.Verify(pub, signedMessage(s.BodyBytes), s.Signature[:]) {
		return SignedAttestation{}, ErrSignature
	}
	return s, nil
}

// StopPins are what the asking node knows by itself. Floor is the highest guard of
// this VM that the node ever accepted; zero if it never did.
type StopPins struct {
	Question        StopQuestion
	AllowlistSHA256 record.Hash
	Allowlist       []byte
	Floor           GuardBinding
}

// VerifyRecordedStop checks the broker's answer to p.Question together with the first
// proof. It returns the answer, whose guard is the node's next floor, and the first
// request, whose views ended with the launch. Whatever else the request names belongs
// to the first attempt. The caller must have drawn the nonce for this question and
// accepts one answer to it.
func VerifyRecordedStop(p StopPins, first, answer []byte) (RecordedStop, Request, error) {
	fail := func(err error, what string) (RecordedStop, Request, error) {
		return RecordedStop{}, Request{}, fmt.Errorf("recorded stop: %s: %w", what, err)
	}
	if !p.Question.Valid() || sha256.Sum256(p.Allowlist) != p.AllowlistSHA256 {
		return fail(ErrMalformed, "pins")
	}
	allow, err := DecodeAllowlist(p.Allowlist)
	if err != nil {
		return fail(err, "allowlist")
	}
	if !allow.enrolled(p.Question.Target) {
		return fail(ErrTarget, "question")
	}
	s, err := OpenRecordedStop(answer, allow.AttestationKey[:])
	if err != nil {
		return fail(err, "answer")
	}
	if s.Question != p.Question {
		return fail(ErrBinding, "the answer is to another question")
	}
	if s.AllowlistSHA256 != p.AllowlistSHA256 {
		return fail(ErrTarget, "answer")
	}
	if sha256.Sum256(first) != p.Question.Proof {
		return fail(ErrUnresolved, "the first proof is another")
	}
	a, err := OpenAttestation(first, allow.AttestationKey[:])
	if err != nil {
		return fail(err, "first proof")
	}
	if r := a.Request; r.Target != p.Question.Target || r.AllowlistSHA256 != p.AllowlistSHA256 || r.PolicySHA256 != PolicyDigest() {
		return fail(ErrBinding, "the first proof is of another launch, allowlist or policy")
	}
	if !s.Guard.follows(a.Body.Guard) || p.Floor != (GuardBinding{}) && !s.Guard.follows(p.Floor) {
		return fail(ErrGuard, "the guard was put back")
	}
	return s, a.Request, nil
}

// follows reports whether g can be the same guard as old, then or later.
func (g GuardBinding) follows(old GuardBinding) bool {
	return g == old || g.Guard == old.Guard && g.Revision > old.Revision
}
