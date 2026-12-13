package codec

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"reflect"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

func TestRequestRoundTrip(t *testing.T) {
	for _, r := range []Request{fixtureRequest1(t), fixtureRequest2(t)} {
		b := mustRequest(t, r)
		got, err := DecodeRequest(b, r.Form)
		if err != nil {
			t.Fatalf("form %d: DecodeRequest: %v", r.Form, err)
		}
		if !reflect.DeepEqual(got, r) {
			t.Fatalf("form %d: round trip changed request:\n got %+v\nwant %+v", r.Form, got, r)
		}
		again := mustRequest(t, got)
		if !bytes.Equal(again, b) {
			t.Fatalf("form %d: re-encoding is not byte identical", r.Form)
		}
	}
}

func TestAllowlistRoundTrip(t *testing.T) {
	b, _ := mustAllowlist(t)
	got, err := DecodeAllowlist(b)
	if err != nil {
		t.Fatalf("DecodeAllowlist: %v", err)
	}
	if !reflect.DeepEqual(got, fixtureAllowlist()) {
		t.Fatalf("round trip changed allowlist: %+v", got)
	}
}

func TestAttestationRoundTrip(t *testing.T) {
	for _, r := range []Request{fixtureRequest1(t), fixtureRequest2(t)} {
		body := fixtureBody(t, r)
		raw := mustSigned(t, body, brokerKey)
		s, err := DecodeAttestation(raw, r.Form)
		if err != nil {
			t.Fatalf("form %d: DecodeAttestation: %v", r.Form, err)
		}
		if !reflect.DeepEqual(s.Body, body) || !reflect.DeepEqual(s.Request, r) {
			t.Fatalf("form %d: round trip changed attestation", r.Form)
		}
		if len(raw) != len(s.BodyBytes)+96 || !bytes.Equal(raw[:len(s.BodyBytes)], s.BodyBytes) {
			t.Fatalf("form %d: body/signature split is wrong", r.Form)
		}
	}
}

// A form-2 artefact offered to a form-1 decoder, and the reverse, is refused.
func TestFormMismatchRefused(t *testing.T) {
	req2 := mustRequest(t, fixtureRequest2(t))
	if _, err := DecodeRequest(req2, Form1); !errors.Is(err, ErrWrongForm) {
		t.Fatalf("form-2 request as form 1: %v, want ErrWrongForm", err)
	}
	req1 := mustRequest(t, fixtureRequest1(t))
	if _, err := DecodeRequest(req1, Form2); !errors.Is(err, ErrWrongForm) {
		t.Fatalf("form-1 request as form 2: %v, want ErrWrongForm", err)
	}
	att2 := mustSigned(t, fixtureBody(t, fixtureRequest2(t)), brokerKey)
	if _, err := DecodeAttestation(att2, Form1); !errors.Is(err, ErrWrongForm) {
		t.Fatalf("form-2 attestation as form 1: %v, want ErrWrongForm", err)
	}
}

// A form-1 body embedding a form-2 request is refused by the encoder and by
// the decoder.
func TestEmbeddedRequestFormMustMatch(t *testing.T) {
	body := fixtureBody(t, fixtureRequest2(t))
	body.Form = Form1
	if _, err := SignAttestation(body, brokerKey); !errors.Is(err, ErrWrongForm) {
		t.Fatalf("encoder: %v, want ErrWrongForm", err)
	}
	payload := appendBodyPayload(nil, body)
	raw := appendEnvelope(nil, KindAttestation, Form1, payload)
	raw = append(raw, make([]byte, 96)...)
	if _, err := DecodeAttestation(raw, Form1); !errors.Is(err, ErrWrongForm) {
		t.Fatalf("decoder: %v, want ErrWrongForm", err)
	}
}

func reseal(b []byte) []byte {
	n := len(b) - 4
	binary.BigEndian.PutUint32(b[n:], crc32.Checksum(b[:n], crc32.MakeTable(crc32.Castagnoli)))
	return b
}

func TestEnvelopeFailsClosed(t *testing.T) {
	good := mustRequest(t, fixtureRequest1(t))
	cases := []struct {
		name  string
		patch func([]byte) []byte
		want  error
	}{
		{"magic", func(b []byte) []byte { b[0] = 'X'; return reseal(b) }, ErrMalformed},
		{"major", func(b []byte) []byte { b[9] = 3; return reseal(b) }, ErrUnknownVersion},
		{"minor", func(b []byte) []byte { b[11] = 1; return reseal(b) }, ErrUnknownVersion},
		{"kind", func(b []byte) []byte { b[12] = 9; return reseal(b) }, ErrUnknownVersion},
		{"reserved", func(b []byte) []byte { b[15] = 1; return reseal(b) }, ErrMalformed},
		{"mechanism", func(b []byte) []byte { b[16] ^= 1; return reseal(b) }, ErrUnknownMechanism},
		{"zero mechanism", func(b []byte) []byte { copy(b[16:32], make([]byte, 16)); return reseal(b) }, ErrUnknownMechanism},
		{"crc", func(b []byte) []byte { b[len(b)-1] ^= 1; return b }, ErrMalformed},
		{"trailing", func(b []byte) []byte { return reseal(append(b[:len(b)-4:len(b)-4], 0, 0, 0, 0, 0)) }, ErrMalformed},
		{"truncated", func(b []byte) []byte { return b[:20] }, ErrMalformed},
	}
	for _, c := range cases {
		b := c.patch(append([]byte(nil), good...))
		if _, err := DecodeRequest(b, Form1); !errors.Is(err, c.want) {
			t.Errorf("%s: %v, want %v", c.name, err, c.want)
		}
	}
}

func TestRequestValidation(t *testing.T) {
	cases := []struct {
		name string
		edit func(*Request)
	}{
		{"zero run", func(r *Request) { r.Run = record.UUID{} }},
		{"zero nonce", func(r *Request) { r.Nonce = record.Hash{} }},
		{"unsorted views", func(r *Request) { r.Views = []record.UUID{uid(0x76), uid(0x75)} }},
		{"no serving generation", func(r *Request) { r.ServingGenerations = nil }},
		{"authorization kind", func(r *Request) { r.Authorization.Kind = 5 }},
		{"volume sets differ", func(r *Request) { r.Form1.Successors = r.Form1.Successors[:1] }},
		{"owner equals partner", func(r *Request) { r.Form1.Predecessors[0].Partner = r.Form1.Predecessors[0].Owner }},
		{"form 2 binding in form 1", func(r *Request) { r.Form2.Plan.Kind = 2 }},
		{"unknown form", func(r *Request) { r.Form = 3 }},
	}
	for _, c := range cases {
		r := fixtureRequest1(t)
		c.edit(&r)
		if _, err := EncodeRequest(r); !errors.Is(err, ErrMalformed) && !errors.Is(err, ErrUnknownVersion) {
			t.Errorf("%s: %v, want refusal", c.name, err)
		}
	}
}

func TestForm2RequestValidation(t *testing.T) {
	cases := []struct {
		name string
		edit func(*Request)
	}{
		{"descriptor hash", func(r *Request) { r.Form2.Descriptors[0] = fixtureDescriptor(0x03) }},
		{"descriptor count", func(r *Request) { r.Form2.Descriptors = r.Form2.Descriptors[:1] }},
		{"descriptor tag", func(r *Request) {
			d := append([]byte{3}, r.Form2.Descriptors[0][1:]...)
			r.Form2.Descriptors[0], r.Form2.SuccessorRefs[0].DescriptorSHA256 = d, sha256.Sum256(d)
		}},
		{"plan kind", func(r *Request) { r.Form2.Plan.Kind = 4 }},
		{"refs unsorted", func(r *Request) { r.Form2.SuccessorRefs[0].Index = 2 }},
		{"predecessor volume", func(r *Request) { r.Form2.FencePredecessors[1].Authority.Volume = uid(0x09) }},
		{"form 1 binding in form 2", func(r *Request) { r.Form1.PlanSHA256 = hashOf(1) }},
	}
	for _, c := range cases {
		r := fixtureRequest2(t)
		c.edit(&r)
		if _, err := EncodeRequest(r); !errors.Is(err, ErrMalformed) {
			t.Errorf("%s: %v, want ErrMalformed", c.name, err)
		}
	}
}

func TestAllowlistValidation(t *testing.T) {
	cases := []struct {
		name string
		edit func(*Allowlist)
	}{
		{"production name", func(a *Allowlist) { a.Targets[0].Name = "rocky" }},
		{"duplicate vm", func(a *Allowlist) { a.Targets[1].VM = a.Targets[0].VM }},
		{"mixed cluster", func(a *Allowlist) { a.Targets[2].Cluster = uid(0x31) }},
		{"datastore", func(a *Allowlist) { a.Datastore = "default" }},
		{"root", func(a *Allowlist) { a.Root = "zroot/bhyve" }},
		{"dotdot path", func(a *Allowlist) { a.Targets[0].ConfigPath = "/zroot/../etc/x.conf" }},
		{"relative path", func(a *Allowlist) { a.Targets[0].ConfigPath = "zroot/x.conf" }},
		{"no datasets", func(a *Allowlist) { a.Targets[0].Datasets = nil }},
		{"zero key", func(a *Allowlist) { a.AttestationKey = [32]byte{} }},
		{"no targets", func(a *Allowlist) { a.Targets = nil }},
		{"unsorted", func(a *Allowlist) { a.Targets[0], a.Targets[1] = a.Targets[1], a.Targets[0] }},
	}
	for _, c := range cases {
		a := fixtureAllowlist()
		c.edit(&a)
		if _, err := EncodeAllowlist(a); !errors.Is(err, ErrMalformed) {
			t.Errorf("%s: %v, want ErrMalformed", c.name, err)
		}
	}
}

func TestBodyValidation(t *testing.T) {
	cases := []struct {
		name string
		edit func(*AttestationBody)
	}{
		{"no exit", func(b *AttestationBody) { b.Observation.Exit = 0 }},
		{"replacement", func(b *AttestationBody) { b.Observation.NoReplacement = 2 }},
		{"zero ordinal", func(b *AttestationBody) { b.Ordinal = 0 }},
		{"zero guard revision", func(b *AttestationBody) { b.Guard.Revision = 0 }},
		{"bad nanos", func(b *AttestationBody) { b.Observed.Nanoseconds = 1_000_000_000 }},
		{"zero host boot", func(b *AttestationBody) { b.HostBoot = record.UUID{} }},
	}
	for _, c := range cases {
		b := fixtureBody(t, fixtureRequest1(t))
		c.edit(&b)
		if _, err := SignAttestation(b, brokerKey); !errors.Is(err, ErrMalformed) {
			t.Errorf("%s: %v, want ErrMalformed", c.name, err)
		}
	}
}
