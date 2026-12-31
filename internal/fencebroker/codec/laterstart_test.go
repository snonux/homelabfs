package codec

import (
	"bytes"
	"crypto/ed25519"
	"errors"
	"reflect"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// fixtureLater is an answer about the same launch by a later start of its guest in the same boot. The guest was never fenced.
func fixtureLater(t testing.TB) RecordedStop {
	s := fixtureRestart(t)
	s.Question.HostBoot, s.Question.LaterStart = false, true
	l := s.Question.Target.Launch
	s.Succession.Now, s.Succession.Next = s.Succession.Ran, 2
	s.Succession.By = NodeLaunch{Node: l.Node, Incarnation: uid(0xe5), Launch: uid(0xe6)}
	s.Present = slices.Clone(s.Present)
	for i := range s.Present {
		if s.Present[i].Target == s.Question.Target {
			s.Present[i] = GuestViews{Target: Target{VM: s.Question.Target.VM, Launch: s.Succession.By}}
		}
	}
	return s
}

// atCold is s for a question that takes a restart of the host as well.
func atCold(s RecordedStop) RecordedStop {
	s.Question.HostBoot = true
	return s
}

func TestVerifyAnEndByALaterStart(t *testing.T) {
	t.Parallel()
	plain := func() RecordedStop { s := fixtureStop(t); s.Question.LaterStart = true; return s }
	restart := func() RecordedStop { s := fixtureRestart(t); s.Question.LaterStart = true; return s }
	for name, s := range map[string]RecordedStop{"a later start": fixtureLater(t), "at a cold start": atCold(fixtureLater(t)), "a recorded stop": plain(),
		"a recorded stop at a cold start": atCold(plain()), "a restart at a cold start": restart()} {
		a := newAsked(t)
		a.pins.Question, a.answer = s.Question, mustRecorded(t, s)
		if got, err := VerifyRecordedStop(a.pins, a.answer); err != nil || !reflect.DeepEqual(got, s) {
			t.Errorf("%s: %v, or not what was signed", name, err)
		}
		for takes := range uint8(4) { // the node takes what it asked for, and nothing else
			a.pins.Question.HostBoot, a.pins.Question.LaterStart = takes&1 != 0, takes&2 != 0
			if _, err := VerifyRecordedStop(a.pins, a.answer); (takes == s.Question.Takes()) != (err == nil) || err != nil && !errors.Is(err, ErrBinding) {
				t.Errorf("%s: asked with %d: %v", name, takes, err)
			}
		}
	}
	for name, c := range map[string]struct {
		change func(*RecordedStop)
		want   error
	}{
		"at the floor":     {func(s *RecordedStop) { s.Question.Floor = s.Floor() }, nil},
		"a longer history": {func(s *RecordedStop) { s.Question.Floor.history = s.History.Next(nil) }, ErrGuard},
		"another guard":    {func(s *RecordedStop) { s.Guard = fixtureStop(t).Guard; s.Guard.Guard = uid(1) }, ErrGuard},
		"a view that lives in the later launch": {func(s *RecordedStop) {
			for i := range s.Present {
				s.Present[i].Views = s.Question.Views
			}
		}, ErrViews},
	} {
		a, s := newAsked(t), fixtureLater(t)
		c.change(&s)
		a.pins.Question, a.answer = s.Question, mustRecorded(t, s)
		if _, err := VerifyRecordedStop(a.pins, a.answer); !errors.Is(err, c.want) || (err == nil) != (c.want == nil) {
			t.Errorf("%s: %v, want %v", name, err, c.want)
		}
	}
}

// Whatever lacks a part, or names a start that does not end the launch, is not signed. And no byte of an answer can be changed.
func TestAnEndByALaterStartIsWhole(t *testing.T) {
	t.Parallel()
	for name, change := range map[string]func(*RecordedStop){
		"another boot":           func(s *RecordedStop) { s.Succession.Now = uid(0xe2) },
		"no boot":                func(s *RecordedStop) { s.Succession.Ran, s.Succession.Now = record.UUID{}, record.UUID{} },
		"no machine":             func(s *RecordedStop) { s.Succession.Host = record.Hash{} },
		"no start of the launch": func(s *RecordedStop) { s.Succession.Started = 0 },
		"no later start":         func(s *RecordedStop) { s.Succession.Next = 0 },
		"the very start":         func(s *RecordedStop) { s.Succession.Next = s.Succession.Started },
		"a start before":         func(s *RecordedStop) { s.Succession.Started, s.Succession.Next = 2, 1 },
		"a start to come":        func(s *RecordedStop) { s.Succession.Next = s.History.Length + 1 },
		"of nobody":              func(s *RecordedStop) { s.Succession.By = NodeLaunch{} },
		"of the same launch":     func(s *RecordedStop) { s.Succession.By = s.Question.Target.Launch },
		"of its incarnation":     func(s *RecordedStop) { s.Succession.By.Incarnation = s.Question.Target.Launch.Incarnation },
		"of its launch UUID":     func(s *RecordedStop) { s.Succession.By.Launch = s.Question.Target.Launch.Launch },
		"on another node":        func(s *RecordedStop) { s.Succession.By.Node = uid(1) },
		"nobody asked":           func(s *RecordedStop) { s.Question.LaterStart = false },
		"asked for a restart":    func(s *RecordedStop) { s.Question.LaterStart, s.Question.HostBoot = false, true },
		"a restart that nobody takes": func(s *RecordedStop) {
			*s = fixtureRestart(t)
			s.Question.HostBoot, s.Question.LaterStart = false, true
		},
		"a restart beside it":         func(s *RecordedStop) { *s = atCold(*s); s.Succession.Now = uid(0xe2) },
		"a proof beside it":           func(s *RecordedStop) { s.Proof = hashOf(1) },
		"a request beside it":         func(s *RecordedStop) { s.Requested = s.Question.Views },
		"half a guard":                func(s *RecordedStop) { s.Guard.Revision = 1 },
		"no end at all":               func(s *RecordedStop) { s.Succession = Succession{} },
		"a guest that is still in it": func(s *RecordedStop) { s.Present = fixtureStop(t).Present },
		"a restart, with a later start": func(s *RecordedStop) {
			by, n := s.Succession.By, s.Succession.Next
			*s = atCold(fixtureRestart(t))
			s.Succession.By, s.Succession.Next = by, n
		},
	} {
		s := fixtureLater(t)
		change(&s)
		if _, err := SignRecordedStop(s, brokerKey); !errors.Is(err, ErrMalformed) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestEachByteOfAnEndByALaterStartCounts(t *testing.T) {
	t.Parallel()
	pub := brokerKey.Public().(ed25519.PublicKey)
	for _, s := range []RecordedStop{fixtureLater(t), atCold(fixtureLater(t))} {
		whole := mustRecorded(t, s)
		for i := range whole {
			b := slices.Clone(whole)
			b[i] ^= 1
			if _, err := OpenRecordedStop(b, pub); err == nil {
				t.Errorf("byte %d changed", i)
			}
			if _, err := OpenRecordedStop(whole[:i], pub); err == nil {
				t.Errorf("cut at %d", i)
			}
		}
	}
}

// Each question goes to the broker with what it takes. A build that knows only the forms before cannot read the new ones, neither the question
// nor the answer, and what it can read has the bytes that it had.
func TestAnOlderBuildRefusesWhatTakesALaterStart(t *testing.T) {
	t.Parallel()
	old := fixtureStop(t).Question
	base := &writer{}
	old.write(base)
	for takes, magic := range []string{"HFSFSQ1\n", "HFSFSQ2\n", "HFSFSQ3\n\x02", "HFSFSQ3\n\x03"} {
		q := old
		q.HostBoot, q.LaterStart = takes&1 != 0, takes&2 != 0
		raw, err := EncodeStopQuestion(q)
		if err != nil || !bytes.Equal(raw, append([]byte(magic), base.b...)) {
			t.Fatalf("%d: %x, %v", takes, raw[:9], err)
		}
		if got, err := DecodeStopQuestion(raw); err != nil || !reflect.DeepEqual(got, q) {
			t.Errorf("%d: %+v, %v", takes, got, err)
		}
	}
	for _, b := range []byte{0, 1, 4, 6, 7, 0xff} { // the forms before are the only ones for these, or nobody knows them
		if _, err := DecodeStopQuestion(append([]byte{'H', 'F', 'S', 'F', 'S', 'Q', '3', '\n', b}, base.b...)); !errors.Is(err, ErrMalformed) {
			t.Errorf("takes %d: %v", b, err)
		}
	}
	for _, form := range []uint8{recordedForm, hostBootForm} { // the readers of the builds before this one
		if _, _, err := parseEnvelope(mustRecorded(t, fixtureLater(t)), KindRecordedStop, form); err == nil {
			t.Errorf("a reader of form %d takes it", form)
		}
	}
}
