package codec

import (
	"crypto/ed25519"
	"crypto/sha256"
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// fixtureStop is an answer about the launch of fixtureRequest1, one revision after its
// attestation.
func fixtureStop(t testing.TB) RecordedStop {
	r := fixtureRequest1(t)
	first := mustSigned(t, fixtureBody(t, r), brokerKey)
	return RecordedStop{Question: StopQuestion{Run: uid(0xd0), Attempt: uid(0xd1), Nonce: hashOf(0xd2), Target: r.Target, Proof: sha256.Sum256(first)},
		AllowlistSHA256: r.AllowlistSHA256, Guard: GuardBinding{Guard: uid(0x80), Revision: 4, SHA256: hashOf(0xd3)}}
}

func mustRecorded(t testing.TB, s RecordedStop) []byte {
	t.Helper()
	b, err := SignRecordedStop(s, brokerKey)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// asked is one question with all that a node checks the answer against.
type asked struct {
	pins          StopPins
	first, answer []byte
	stop          RecordedStop
}

func newAsked(t testing.TB) *asked {
	allow, digest := mustAllowlist(t)
	s := fixtureStop(t)
	return &asked{pins: StopPins{Question: s.Question, AllowlistSHA256: digest, Allowlist: allow},
		first: mustSigned(t, fixtureBody(t, fixtureRequest1(t)), brokerKey), answer: mustRecorded(t, s), stop: s}
}

func TestVerifyRecordedStop(t *testing.T) {
	t.Parallel()
	guard := func(revision uint64, digest record.Hash) GuardBinding {
		return GuardBinding{Guard: uid(0x80), Revision: revision, SHA256: digest}
	}
	again := func(t *testing.T, a *asked) { a.answer = mustRecorded(t, a.stop) }
	proof := func(t *testing.T, a *asked, first []byte) {
		a.first, a.pins.Question.Proof = first, sha256.Sum256(first)
		a.stop.Question = a.pins.Question
		again(t, a)
	}
	for name, c := range map[string]struct {
		change func(*testing.T, *asked)
		want   error
	}{
		"right":                       {func(*testing.T, *asked) {}, nil},
		"at the floor":                {func(_ *testing.T, a *asked) { a.pins.Floor = a.stop.Guard }, nil},
		"above the floor":             {func(_ *testing.T, a *asked) { a.pins.Floor = guard(3, hashOf(1)) }, nil},
		"below the floor":             {func(_ *testing.T, a *asked) { a.pins.Floor = guard(5, hashOf(1)) }, ErrGuard},
		"beside the floor":            {func(_ *testing.T, a *asked) { a.pins.Floor = guard(4, hashOf(1)) }, ErrGuard},
		"floor of another guard":      {func(_ *testing.T, a *asked) { a.pins.Floor = a.stop.Guard; a.pins.Floor.Guard = uid(1) }, ErrGuard},
		"the guard of the proof":      {func(t *testing.T, a *asked) { a.stop.Guard = guard(3, hashOf(0x81)); again(t, a) }, nil},
		"beside the proof":            {func(t *testing.T, a *asked) { a.stop.Guard = guard(3, hashOf(1)); again(t, a) }, ErrGuard},
		"below the proof":             {func(t *testing.T, a *asked) { a.stop.Guard = guard(2, hashOf(0x81)); again(t, a) }, ErrGuard},
		"another guard":               {func(t *testing.T, a *asked) { a.stop.Guard.Guard = uid(1); again(t, a) }, ErrGuard},
		"another run":                 {func(_ *testing.T, a *asked) { a.pins.Question.Run = uid(1) }, ErrBinding},
		"another attempt":             {func(_ *testing.T, a *asked) { a.pins.Question.Attempt = uid(1) }, ErrBinding},
		"another nonce":               {func(_ *testing.T, a *asked) { a.pins.Question.Nonce = hashOf(1) }, ErrBinding},
		"another launch":              {func(_ *testing.T, a *asked) { a.pins.Question.Target.Launch.Launch = uid(1) }, ErrBinding},
		"another proof asked":         {func(_ *testing.T, a *asked) { a.pins.Question.Proof = hashOf(1) }, ErrBinding},
		"no nonce":                    {func(_ *testing.T, a *asked) { a.pins.Question.Nonce = record.Hash{} }, ErrMalformed},
		"not enrolled":                {func(_ *testing.T, a *asked) { a.pins.Question.Target.VM = uid(1) }, ErrTarget},
		"answer of another allowlist": {func(t *testing.T, a *asked) { a.stop.AllowlistSHA256 = hashOf(1); again(t, a) }, ErrTarget},
		"allowlist not the pinned":    {func(_ *testing.T, a *asked) { a.pins.AllowlistSHA256 = hashOf(1) }, ErrMalformed},
		"another proof shown":         {func(_ *testing.T, a *asked) { a.first = a.answer }, ErrUnresolved},
		"proof by another key": {func(t *testing.T, a *asked) {
			proof(t, a, mustSigned(t, fixtureBody(t, fixtureRequest1(t)), seedKey(0x99)))
		}, ErrWrongKey},
		"proof of another launch": {func(t *testing.T, a *asked) {
			r := fixtureRequest1(t)
			r.Target.Launch.Launch = uid(1)
			proof(t, a, mustSigned(t, fixtureBody(t, r), brokerKey))
		}, ErrBinding},
		"proof of another allowlist": {func(t *testing.T, a *asked) {
			r := fixtureRequest1(t)
			r.AllowlistSHA256 = hashOf(1)
			proof(t, a, mustSigned(t, fixtureBody(t, r), brokerKey))
		}, ErrBinding},
		"answer by another key": {func(t *testing.T, a *asked) {
			var err error
			if a.answer, err = SignRecordedStop(a.stop, seedKey(0x99)); err != nil {
				t.Fatal(err)
			}
		}, ErrWrongKey},
		"attestation as answer": {func(_ *testing.T, a *asked) { a.answer = a.first }, ErrUnknownVersion},
	} {
		a := newAsked(t)
		c.change(t, a)
		got, req, err := VerifyRecordedStop(a.pins, a.first, a.answer)
		if !errors.Is(err, c.want) || (err == nil) != (c.want == nil) {
			t.Errorf("%s: %v, want %v", name, err, c.want)
		}
		if err != nil && (got != (RecordedStop{}) || req.Nonce != (record.Hash{})) || err == nil && (got != a.stop || req.Target != a.stop.Question.Target) {
			t.Errorf("%s: %+v %+v", name, got, req)
		}
	}
}

// Form 2 has proofs too. No byte of an answer can be changed, cut or added, and it
// passes for no attestation.
func TestRecordedStopBytes(t *testing.T) {
	t.Parallel()
	pub := brokerKey.Public().(ed25519.PublicKey)
	if a, err := OpenAttestation(mustSigned(t, fixtureBody(t, fixtureRequest2(t)), brokerKey), pub); err != nil || a.Request.Form != Form2 {
		t.Errorf("form 2: %v", err)
	}
	whole := mustRecorded(t, fixtureStop(t))
	for i := range whole {
		for _, bit := range []byte{1, 0x80} {
			b := append([]byte(nil), whole...)
			b[i] ^= bit
			if _, err := OpenRecordedStop(b, pub); err == nil {
				t.Errorf("byte %d changed", i)
			}
		}
		if _, err := OpenRecordedStop(whole[:i], pub); err == nil {
			t.Errorf("cut at %d", i)
		}
	}
	if _, err := OpenRecordedStop(append(append([]byte(nil), whole...), 0), pub); err == nil {
		t.Error("a byte more")
	}
	for _, form := range []uint8{0, Form1, Form2} {
		if _, err := DecodeAttestation(whole, form); err == nil {
			t.Errorf("taken for an attestation of form %d", form)
		}
	}
	if _, err := OpenAttestation(whole, pub); err == nil {
		t.Error("opened as an attestation")
	}
	// The signature is over another text: a body cannot change its kind.
	n := len(whole) - signedTrailer
	if ed25519.Verify(pub, signedMessage(whole[:n]), whole[n+32:]) {
		t.Error("the signature holds for an attestation too")
	}
	for name, s := range map[string]RecordedStop{"empty": {}, "no guard": {Question: fixtureStop(t).Question, AllowlistSHA256: hashOf(1)}} {
		if _, err := SignRecordedStop(s, brokerKey); !errors.Is(err, ErrMalformed) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
