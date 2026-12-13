package codec

import (
	"crypto/ed25519"
	"crypto/sha256"
	"fmt"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// validBody checks every body field and decodes the embedded request with
// the body's own form, so a request of another form is refused.
func validBody(b AttestationBody) (Request, error) {
	if err := checkForm(b.Form); err != nil {
		return Request{}, err
	}
	req, err := DecodeRequest(b.Request, b.Form)
	if err != nil {
		return Request{}, fmt.Errorf("embedded request: %w", err)
	}
	o, g := b.Observation, b.Guard
	ok := o == Observation{Exit: 1, NoDomain: 1, NoReplacement: 1} &&
		g.Guard != (record.UUID{}) && g.Revision >= 1 &&
		b.HostBoot != (record.UUID{}) && b.BrokerBoot != (record.UUID{}) && b.Ordinal >= 1 &&
		validTime(b.Requested) && validTime(b.Stopped) && validTime(b.Observed)
	if !ok {
		return Request{}, fmt.Errorf("%w: attestation body fields", ErrMalformed)
	}
	return req, nil
}

func appendBodyPayload(b []byte, a AttestationBody) []byte {
	w := &writer{b: b}
	w.blob(a.Request)
	w.u8(a.Observation.Exit)
	w.u8(a.Observation.NoDomain)
	w.u8(a.Observation.NoReplacement)
	w.uuid(a.Guard.Guard)
	w.u64(a.Guard.Revision)
	w.hash(a.Guard.SHA256)
	w.uuid(a.HostBoot)
	w.uuid(a.BrokerBoot)
	w.u64(a.Ordinal)
	w.time(a.Requested)
	w.time(a.Stopped)
	w.time(a.Observed)
	return w.b
}

func readBodyPayload(p []byte, form uint8) (AttestationBody, bool) {
	r := &reader{b: p}
	b := AttestationBody{Form: form, Request: r.blob(MaxArtifact)}
	b.Observation = Observation{Exit: r.u8(), NoDomain: r.u8(), NoReplacement: r.u8()}
	b.Guard = GuardBinding{Guard: r.uuid(), Revision: r.u64(), SHA256: r.hash()}
	b.HostBoot, b.BrokerBoot, b.Ordinal = r.uuid(), r.uuid(), r.u64()
	b.Requested, b.Stopped, b.Observed = r.time(), r.time(), r.time()
	return b, r.done()
}

// encodeBody validates b and returns the exact unsigned body artefact.
func encodeBody(b AttestationBody) ([]byte, error) {
	if _, err := validBody(b); err != nil {
		return nil, err
	}
	out := appendEnvelope(nil, KindAttestation, b.Form, appendBodyPayload(nil, b))
	if len(out) > MaxArtifact {
		return nil, fmt.Errorf("%w: attestation too large", ErrMalformed)
	}
	return out, nil
}

// SignAttestation returns body || key_id || Ed25519 signature. The broker
// calls it only after positive completion.
func SignAttestation(b AttestationBody, key ed25519.PrivateKey) ([]byte, error) {
	if len(key) != ed25519.PrivateKeySize {
		return nil, fmt.Errorf("%w: private key size", ErrMalformed)
	}
	body, err := encodeBody(b)
	if err != nil {
		return nil, err
	}
	id := sha256.Sum256(key.Public().(ed25519.PublicKey))
	sig := ed25519.Sign(key, signedMessage(body))
	out := append(body, id[:]...)
	return append(out, sig...), nil
}

func signedMessage(body []byte) []byte {
	return append(append([]byte(nil), signContext...), body...)
}

// splitSigned checks the envelope and splits body, key id and signature
// without decoding the payload.
func splitSigned(data []byte, form uint8) (body []byte, s SignedAttestation, err error) {
	if err = checkForm(form); err != nil {
		return nil, s, err
	}
	_, n, err := parseEnvelope(data, KindAttestation, form)
	if err != nil {
		return nil, s, err
	}
	if len(data)-n != signedTrailer {
		return nil, s, fmt.Errorf("%w: signature trailer", ErrMalformed)
	}
	s.BodyBytes = data[:n:n]
	copy(s.KeyID[:], data[n:n+32])
	copy(s.Signature[:], data[n+32:])
	return s.BodyBytes, s, nil
}

// decodeSignedPayload fills s from its already split body bytes.
func decodeSignedPayload(s SignedAttestation, form uint8) (SignedAttestation, error) {
	body, ok := readBodyPayload(s.BodyBytes[envelopePrefix:len(s.BodyBytes)-4], form)
	if !ok {
		return SignedAttestation{}, fmt.Errorf("%w: attestation payload", ErrMalformed)
	}
	req, err := validBody(body)
	if err != nil {
		return SignedAttestation{}, err
	}
	s.Body, s.Request = body, req
	return s, nil
}

// DecodeAttestation strictly decodes a signed attestation of the pinned
// form. It does not verify the signature; use Verifier for that.
func DecodeAttestation(data []byte, form uint8) (SignedAttestation, error) {
	_, s, err := splitSigned(data, form)
	if err != nil {
		return SignedAttestation{}, err
	}
	return decodeSignedPayload(s, form)
}
