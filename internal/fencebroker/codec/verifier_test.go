package codec

import (
	"crypto/sha256"
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/fence"
)

var _ fence.Verifier = (*Verifier)(nil)

type store map[record.Hash][]byte

func (s store) Resolve(h record.Hash) ([]byte, error) {
	if b, ok := s[h]; ok {
		return b, nil
	}
	return nil, errors.New("not stored")
}

type guards struct{ err error }

func (g guards) Current(record.UUID, NodeLaunch, GuardBinding) error { return g.err }

func pinsFor(t *testing.T, r Request) Pins {
	allow, digest := mustAllowlist(t)
	return Pins{
		Form: r.Form, Run: r.Run, Recovery: r.Recovery,
		PlanSHA256: r.Form1.PlanSHA256, Plan: r.Form2.Plan,
		AllowlistSHA256: digest, Allowlist: allow,
	}
}

func newVerifier(t *testing.T, p Pins, s store, g guards) *Verifier {
	t.Helper()
	v, err := NewVerifier(p, s, g)
	if err != nil {
		t.Fatalf("NewVerifier: %v", err)
	}
	return v
}

// claim stores raw and returns the close machine's view of it.
func claim(s store, raw []byte, r Request) fence.Attestation {
	h := sha256.Sum256(raw)
	s[h] = raw
	return fence.Attestation{
		Ref:    h,
		Launch: record.Launch{Node: r.Target.Launch.Node, Incarnation: r.Target.Launch.Incarnation},
		Views:  r.Views[:1],
	}
}

func TestVerifierAccepts(t *testing.T) {
	for _, r := range []Request{fixtureRequest1(t), fixtureRequest2(t)} {
		s := store{}
		a := claim(s, mustSigned(t, fixtureBody(t, r), brokerKey), r)
		if err := newVerifier(t, pinsFor(t, r), s, guards{}).Verify(a); err != nil {
			t.Fatalf("form %d: Verify: %v", r.Form, err)
		}
	}
}

func TestVerifierWrongKey(t *testing.T) {
	r := fixtureRequest1(t)
	s := store{}
	a := claim(s, mustSigned(t, fixtureBody(t, r), seedKey(0x22)), r)
	if err := newVerifier(t, pinsFor(t, r), s, guards{}).Verify(a); !errors.Is(err, ErrWrongKey) {
		t.Fatalf("other key: %v, want ErrWrongKey", err)
	}
	// The pinned key id with another key's signature is a bad signature.
	raw := mustSigned(t, fixtureBody(t, r), seedKey(0x22))
	good := mustSigned(t, fixtureBody(t, r), brokerKey)
	copy(raw[len(raw)-96:len(raw)-64], good[len(good)-96:len(good)-64])
	a = claim(s, raw, r)
	if err := newVerifier(t, pinsFor(t, r), s, guards{}).Verify(a); !errors.Is(err, ErrSignature) {
		t.Fatalf("forged key id: %v, want ErrSignature", err)
	}
}

func TestVerifierWrongTargetDigest(t *testing.T) {
	r := fixtureRequest1(t)
	r.AllowlistSHA256 = hashOf(0xee)
	s := store{}
	a := claim(s, mustSigned(t, fixtureBody(t, r), brokerKey), r)
	if err := newVerifier(t, pinsFor(t, fixtureRequest1(t)), s, guards{}).Verify(a); !errors.Is(err, ErrTarget) {
		t.Fatalf("wrong allowlist digest: %v, want ErrTarget", err)
	}
	r = fixtureRequest1(t)
	r.Target.VM = uid(0x19)
	a = claim(s, mustSigned(t, fixtureBody(t, r), brokerKey), r)
	if err := newVerifier(t, pinsFor(t, r), s, guards{}).Verify(a); !errors.Is(err, ErrTarget) {
		t.Fatalf("unenrolled VM: %v, want ErrTarget", err)
	}
	r = fixtureRequest1(t)
	r.Target.Launch.Node = uid(0x21)
	a = claim(s, mustSigned(t, fixtureBody(t, r), brokerKey), r)
	if err := newVerifier(t, pinsFor(t, r), s, guards{}).Verify(a); !errors.Is(err, ErrTarget) {
		t.Fatalf("node of another VM: %v, want ErrTarget", err)
	}
}

func TestVerifierRefusesForm2AsForm1(t *testing.T) {
	r2 := fixtureRequest2(t)
	s := store{}
	a := claim(s, mustSigned(t, fixtureBody(t, r2), brokerKey), r2)
	p := pinsFor(t, fixtureRequest1(t))
	if err := newVerifier(t, p, s, guards{}).Verify(a); !errors.Is(err, ErrWrongForm) {
		t.Fatalf("form-2 attestation as form 1: %v, want ErrWrongForm", err)
	}
}

func TestVerifierBindingCoverageGuard(t *testing.T) {
	r := fixtureRequest1(t)
	raw := mustSigned(t, fixtureBody(t, r), brokerKey)
	cases := []struct {
		name  string
		pins  func(*Pins)
		claim func(*fence.Attestation)
		guard error
		want  error
	}{
		{"run", func(p *Pins) { p.Run = uid(0x01) }, nil, nil, ErrBinding},
		{"recovery", func(p *Pins) { p.Recovery = uid(0x01) }, nil, nil, ErrBinding},
		{"plan", func(p *Pins) { p.PlanSHA256 = hashOf(0x01) }, nil, nil, ErrBinding},
		{"ref", nil, func(a *fence.Attestation) { a.Ref[0] ^= 1 }, nil, ErrUnresolved},
		{"launch", nil, func(a *fence.Attestation) { a.Launch.Incarnation = uid(0x61) }, nil, ErrCoverage},
		{"view", nil, func(a *fence.Attestation) { a.Views = []record.UUID{uid(0x79)} }, nil, ErrCoverage},
		{"guard", nil, nil, errors.New("revision moved"), ErrGuard},
	}
	for _, c := range cases {
		s := store{}
		a := claim(s, raw, r)
		p := pinsFor(t, r)
		if c.pins != nil {
			c.pins(&p)
		}
		if c.claim != nil {
			c.claim(&a)
		}
		if err := newVerifier(t, p, s, guards{c.guard}).Verify(a); !errors.Is(err, c.want) {
			t.Errorf("%s: %v, want %v", c.name, err, c.want)
		}
	}
}

func TestVerifierStoredBytesMustMatchRef(t *testing.T) {
	r := fixtureRequest1(t)
	s := store{}
	a := claim(s, mustSigned(t, fixtureBody(t, r), brokerKey), r)
	s[a.Ref] = append([]byte(nil), s[a.Ref]...)
	s[a.Ref][40] ^= 1
	if err := newVerifier(t, pinsFor(t, r), s, guards{}).Verify(a); !errors.Is(err, ErrUnresolved) {
		t.Fatalf("tampered store: %v, want ErrUnresolved", err)
	}
}

func TestNewVerifierRefusesBadPins(t *testing.T) {
	p := pinsFor(t, fixtureRequest1(t))
	p.AllowlistSHA256 = hashOf(0x01)
	if _, err := NewVerifier(p, store{}, guards{}); !errors.Is(err, ErrTarget) {
		t.Fatalf("allowlist digest mismatch: %v, want ErrTarget", err)
	}
	p = pinsFor(t, fixtureRequest1(t))
	p.Form = 3
	if _, err := NewVerifier(p, store{}, guards{}); !errors.Is(err, ErrUnknownVersion) {
		t.Fatalf("unknown form: %v, want ErrUnknownVersion", err)
	}
	p = pinsFor(t, fixtureRequest1(t))
	if _, err := NewVerifier(p, nil, guards{}); !errors.Is(err, ErrMalformed) {
		t.Fatalf("nil resolver: %v, want ErrMalformed", err)
	}
}
