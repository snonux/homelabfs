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
		Views: r.Views, Floor: Floor{guard: guard, history: seen}},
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
		return Floor{guard: GuardBinding{Guard: now.Guard.Guard, Revision: revision, SHA256: digest}, history: h}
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
		"at the floor":                {floor(now.Floor()), nil},
		"floor of a first proof":      {floor(at(3, hashOf(9), History{})), nil},
		"below the floor":             {floor(at(5, hashOf(1), History{})), ErrGuard},
		"beside the floor":            {floor(at(4, hashOf(1), History{})), ErrGuard},
		"shorter history":             {floor(at(3, hashOf(9), longer)), ErrGuard},
		"another history":             {floor(at(3, hashOf(9), other)), ErrGuard},
		"floor of another guard":      {floor(Floor{guard: GuardBinding{Guard: uid(1), Revision: 1, SHA256: hashOf(1)}}), ErrGuard},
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

// fixtureRestart is an answer about the same launch by a restart of the host. Its guest was never fenced.
func fixtureRestart(t testing.TB) RecordedStop {
	s := fixtureStop(t)
	s.Question.HostBoot, s.Question.Floor = true, Floor{history: s.Question.Floor.history}
	s.Guard, s.Proof, s.Requested = GuardBinding{}, record.Hash{}, nil
	s.Succession = Succession{Host: hashOf(0xe0), Ran: uid(0xe1), Now: uid(0xe2), Started: 1}
	return s
}

func TestVerifyAnEndByARestart(t *testing.T) {
	t.Parallel()
	fenced := fixtureStop(t).Guard
	for name, c := range map[string]struct {
		change func(*RecordedStop)
		want   error
	}{
		"right":                              {func(*RecordedStop) {}, nil},
		"no floor":                           {func(s *RecordedStop) { s.Question.Floor = Floor{} }, nil},
		"at the floor":                       {func(s *RecordedStop) { s.Question.Floor = s.Floor() }, nil},
		"fenced since the floor":             {func(s *RecordedStop) { s.Guard = fenced }, nil},
		"a recorded stop":                    {func(s *RecordedStop) { *s = fixtureStop(t); s.Question.HostBoot = true }, nil},
		"the guard of the floor is gone":     {func(s *RecordedStop) { s.Question.Floor.guard = fenced }, ErrGuard},
		"the guard of another guest":         {func(s *RecordedStop) { s.Guard = fenced; s.Guard.Guard = uid(1) }, ErrGuard},
		"another history of the same length": {func(s *RecordedStop) { s.Question.Floor.history = History{Length: s.History.Length, SHA256: hashOf(1)} }, ErrGuard},
		"a longer history":                   {func(s *RecordedStop) { s.Question.Floor.history = s.History.Next(nil) }, ErrGuard},
		"a view in a later launch": {func(s *RecordedStop) {
			for i := range s.Present {
				s.Present[i].Target.Launch.Launch, s.Present[i].Views = uid(0xc0+byte(i)), s.Question.Views
			}
		}, ErrViews},
	} {
		a := newAsked(t)
		s := fixtureRestart(t)
		s.Present = slices.Clone(s.Present)
		c.change(&s)
		a.pins.Question, a.answer = s.Question, mustRecorded(t, s)
		got, err := VerifyRecordedStop(a.pins, a.answer)
		if !errors.Is(err, c.want) || (err == nil) != (c.want == nil) || err == nil && !reflect.DeepEqual(got, s) {
			t.Errorf("%s: %v, want %v, or not what was signed", name, err, c.want)
		}
		a.pins.Question.HostBoot = false
		if _, err := VerifyRecordedStop(a.pins, a.answer); c.want == nil && !errors.Is(err, ErrBinding) {
			t.Errorf("%s: a node that did not ask for it takes it: %v", name, err)
		}
	}
}

// Whatever lacks a part, or says that the launch ran in the present boot, is not signed. And no byte of an answer can be changed.
func TestAnEndByARestartIsWhole(t *testing.T) {
	t.Parallel()
	for name, change := range map[string]func(*RecordedStop){
		"the present boot":    func(s *RecordedStop) { s.Succession.Now = s.Succession.Ran },
		"no boot then":        func(s *RecordedStop) { s.Succession.Ran = record.UUID{} },
		"no boot now":         func(s *RecordedStop) { s.Succession.Now = record.UUID{} },
		"no machine":          func(s *RecordedStop) { s.Succession.Host = record.Hash{} },
		"no record":           func(s *RecordedStop) { s.Succession.Started = 0 },
		"a record to come":    func(s *RecordedStop) { s.Succession.Started = s.History.Length + 1 },
		"nobody asked":        func(s *RecordedStop) { s.Question.HostBoot = false },
		"a proof beside it":   func(s *RecordedStop) { s.Proof = hashOf(1) },
		"a request beside it": func(s *RecordedStop) { s.Requested = s.Question.Views },
		"half a guard":        func(s *RecordedStop) { s.Guard.Revision = 1 },
		"no end at all":       func(s *RecordedStop) { s.Succession = Succession{} },
		"a stop, no guard":    func(s *RecordedStop) { s.Succession, s.Proof = Succession{}, hashOf(1) },
	} {
		s := fixtureRestart(t)
		change(&s)
		if _, err := SignRecordedStop(s, brokerKey); !errors.Is(err, ErrMalformed) {
			t.Errorf("%s: %v", name, err)
		}
	}
	whole := mustRecorded(t, fixtureRestart(t))
	for i := range whole {
		b := slices.Clone(whole)
		b[i] ^= 1
		if _, err := OpenRecordedStop(b, brokerKey.Public().(ed25519.PublicKey)); err == nil {
			t.Errorf("byte %d changed", i)
		}
	}
}

// The question goes to the broker with what it takes, and a broker from before that does not know its form.
func TestTheQuestionSaysWhatItTakes(t *testing.T) {
	t.Parallel()
	for _, s := range []RecordedStop{fixtureStop(t), fixtureRestart(t)} {
		raw, err := EncodeStopQuestion(s.Question)
		if err != nil {
			t.Fatal(err)
		}
		if q, err := DecodeStopQuestion(raw); err != nil || !reflect.DeepEqual(q, s.Question) {
			t.Error(q, err)
		}
		if old := string(raw[:len(magicQuestion)]) == magicQuestion; old == s.Question.HostBoot {
			t.Error("the form is", string(raw[:8]))
		}
	}
}
