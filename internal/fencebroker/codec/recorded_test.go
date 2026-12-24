package codec

import (
	"crypto/ed25519"
	"errors"
	"reflect"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// fixtureStop is an answer about the launch of fixtureRequest1, one revision after its
// attestation and one audit record after the floor.
func fixtureStop(t testing.TB) RecordedStop {
	r := fixtureRequest1(t)
	allow, digest := mustAllowlist(t)
	list, err := DecodeAllowlist(allow)
	if err != nil {
		t.Fatal(err)
	}
	seen := History{}.Next([]byte("one"))
	guard := GuardBinding{Guard: GuardID(r.Target.VM), Revision: 3, SHA256: hashOf(0x81)}
	s := RecordedStop{Question: StopQuestion{Run: uid(0xd0), Attempt: uid(0xd1), Promise: hashOf(0xd4), Nonce: hashOf(0xd2), Target: r.Target,
		Views: r.Views, Floor: Floor{Guard: guard, History: seen}},
		AllowlistSHA256: digest, Guard: guard, History: seen.Next([]byte("two")), Proof: hashOf(0xd5), Requested: r.Views, Evidence: "inventory"}
	s.Guard.Revision, s.Guard.SHA256 = 4, hashOf(0xd3)
	for i, e := range list.Targets {
		g := GuestViews{Target: Target{VM: e.VM, Launch: NodeLaunch{Node: e.Node, Incarnation: uid(0xe0 + byte(i)), Launch: uid(0xe8 + byte(i))}}}
		if e.VM == r.Target.VM {
			g = GuestViews{Target: r.Target, Views: r.Views}
		}
		s.Present = append(s.Present, g)
	}
	return s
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
	pins   StopPins
	answer []byte
	stop   RecordedStop
}

func newAsked(t testing.TB) *asked {
	allow, digest := mustAllowlist(t)
	s := fixtureStop(t)
	s.Question.Views = slices.Clone(s.Question.Views)
	return &asked{pins: StopPins{Question: s.Question, AllowlistSHA256: digest, Allowlist: allow}, answer: mustRecorded(t, s), stop: s}
}

func TestVerifyRecordedStop(t *testing.T) {
	t.Parallel()
	question := func(change func(*StopQuestion)) func(*testing.T, *asked) { // the node asked something else
		return func(_ *testing.T, a *asked) { change(&a.pins.Question) }
	}
	answer := func(change func(*RecordedStop)) func(*testing.T, *asked) { // the broker says something else
		return func(t *testing.T, a *asked) {
			a.stop.Present = slices.Clone(a.stop.Present)
			change(&a.stop)
			a.pins.Question = a.stop.Question
			a.answer = mustRecorded(t, a.stop)
		}
	}
	floor := func(f Floor) func(*testing.T, *asked) {
		return answer(func(s *RecordedStop) { s.Question.Floor = f })
	}
	now := fixtureStop(t)
	at := func(revision uint64, digest record.Hash, h History) Floor {
		return Floor{Guard: GuardBinding{Guard: now.Guard.Guard, Revision: revision, SHA256: digest}, History: h}
	}
	other := History{Length: now.History.Length, SHA256: hashOf(1)}
	longer := now.History.Next(nil)
	mine := slices.IndexFunc(now.Present, func(g GuestViews) bool { return g.Target == now.Question.Target })
	theirs := (mine + 1) % len(now.Present)
	extra := append(slices.Clone(now.Requested), uid(0xff))
	for name, c := range map[string]struct {
		change func(*testing.T, *asked)
		want   error
	}{
		"right":                       {func(*testing.T, *asked) {}, nil},
		"no floor":                    {floor(Floor{}), nil},
		"at the floor":                {floor(Floor{Guard: now.Guard, History: now.History}), nil},
		"floor of a first proof":      {floor(at(3, hashOf(9), History{})), nil},
		"below the floor":             {floor(at(5, hashOf(1), History{})), ErrGuard},
		"beside the floor":            {floor(at(4, hashOf(1), History{})), ErrGuard},
		"shorter history":             {floor(at(3, hashOf(9), longer)), ErrGuard},
		"another history":             {floor(at(3, hashOf(9), other)), ErrGuard},
		"floor of another guard":      {floor(Floor{Guard: GuardBinding{Guard: uid(1), Revision: 1, SHA256: hashOf(1)}}), ErrGuard},
		"another guard":               {answer(func(s *RecordedStop) { s.Guard.Guard, s.Question.Floor = uid(1), Floor{} }), ErrGuard},
		"another run":                 {question(func(q *StopQuestion) { q.Run = uid(1) }), ErrBinding},
		"another attempt":             {question(func(q *StopQuestion) { q.Attempt = uid(1) }), ErrBinding},
		"another promise":             {question(func(q *StopQuestion) { q.Promise = hashOf(1) }), ErrBinding},
		"another nonce":               {question(func(q *StopQuestion) { q.Nonce = hashOf(1) }), ErrBinding},
		"another launch":              {question(func(q *StopQuestion) { q.Target.Launch.Launch = uid(1) }), ErrBinding},
		"other views asked":           {question(func(q *StopQuestion) { q.Views = extra }), ErrBinding},
		"another floor asked":         {question(func(q *StopQuestion) { q.Floor = Floor{} }), ErrBinding},
		"no nonce":                    {question(func(q *StopQuestion) { q.Nonce = record.Hash{} }), ErrMalformed},
		"not enrolled":                {question(func(q *StopQuestion) { q.Target.VM = uid(1) }), ErrTarget},
		"answer of another allowlist": {answer(func(s *RecordedStop) { s.AllowlistSHA256 = hashOf(1) }), ErrTarget},
		"a guest is missing":          {answer(func(s *RecordedStop) { s.Present = s.Present[1:] }), ErrTarget},
		"a guest on another node":     {answer(func(s *RecordedStop) { s.Present[theirs].Target.Launch.Node = uid(1) }), ErrTarget},
		"a view too many asked":       {answer(func(s *RecordedStop) { s.Question.Views = extra }), ErrViews},
		"a view too few asked":        {answer(func(s *RecordedStop) { s.Requested = extra }), ErrViews},
		"a view not there now":        {answer(func(s *RecordedStop) { s.Present[mine].Views = nil }), ErrViews},
		"a view more there now":       {answer(func(s *RecordedStop) { s.Present[mine].Views = extra }), ErrViews},
		"a view in another guest":     {answer(func(s *RecordedStop) { s.Present[theirs].Views = s.Requested[:1] }), ErrViews},
		"a view in a later launch":    {answer(func(s *RecordedStop) { s.Present[mine].Target.Launch.Launch = uid(0xe7) }), ErrViews},
		"allowlist not the pinned":    {func(_ *testing.T, a *asked) { a.pins.AllowlistSHA256 = hashOf(1) }, ErrMalformed},
		"attestation as answer":       {func(t *testing.T, a *asked) { a.answer = mustSigned(t, fixtureBody(t, fixtureRequest1(t)), brokerKey) }, ErrUnknownVersion},
		"answer by another key": {func(t *testing.T, a *asked) {
			var err error
			if a.answer, err = SignRecordedStop(a.stop, seedKey(0x99)); err != nil {
				t.Fatal(err)
			}
		}, ErrWrongKey},
	} {
		a := newAsked(t)
		c.change(t, a)
		got, err := VerifyRecordedStop(a.pins, a.answer)
		if !errors.Is(err, c.want) || (err == nil) != (c.want == nil) {
			t.Errorf("%s: %v, want %v", name, err, c.want)
		}
		if want := (RecordedStop{}); err != nil && !reflect.DeepEqual(got, want) || err == nil && !reflect.DeepEqual(got, a.stop) {
			t.Errorf("%s: %+v", name, got)
		}
	}
}

// Two histories with a different record anywhere never meet again, whatever follows.
func TestHistoriesDoNotMeet(t *testing.T) {
	t.Parallel()
	a, b := History{}.Next([]byte("a")), History{}.Next([]byte("b"))
	for range 5 {
		if a == b || a.Length != b.Length {
			t.Fatal(a, b)
		}
		a, b = a.Next([]byte("same")), b.Next([]byte("same"))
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
	for name, s := range map[string]RecordedStop{"empty": {}, "no guard": {Question: fixtureStop(t).Question, AllowlistSHA256: hashOf(1)}, "no inventory": withoutInventory(fixtureStop(t))} {
		if _, err := SignRecordedStop(s, brokerKey); !errors.Is(err, ErrMalformed) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func withoutInventory(s RecordedStop) RecordedStop {
	s.Present = nil
	return s
}
