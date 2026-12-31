package record

import (
	"reflect"
	"strings"
	"testing"
)

func fenceAsk(what uint8) FenceAsk {
	q := FenceAsk{Ask: fixtureUUID(0xe7), What: what, Bytes: []byte{}}
	if what == FenceFloor || what == FenceKeepFloor {
		vm := fixtureUUID(0xb1)
		q.VM = &vm
	}
	if q.Gives() {
		q.Bytes = []byte("signed")
	}
	return q
}

func fenceSaid(state uint8) FenceSaid {
	_, back := stepHeader()
	a := FenceSaid{Ask: fixtureUUID(0xe7), State: state, By: back.Sender, Bytes: []byte{}}
	switch state {
	case FenceTold:
		a.Bytes = []byte("signed")
	case FenceRefused:
	default:
		a.Detail = "why"
	}
	return a
}

func TestFenceRoundTrip(t *testing.T) {
	there, back := stepHeader()
	var all []NormalControl
	for what := FenceJoin; what <= FenceEnded; what++ {
		all = append(all, NormalControl{there, fenceAsk(what)})
	}
	for state := FenceTold; state <= FenceConflict; state++ {
		all = append(all, NormalControl{back, fenceSaid(state)})
	}
	ask, said := fenceAsk(FenceJoin), fenceSaid(FenceTold)
	ask.Bytes, said.Bytes = make([]byte, MaxFenceBytes), make([]byte, MaxFenceBytes)
	for i, c := range append(all, NormalControl{there, ask}, NormalControl{back, said}) {
		b, err := EncodeControl(c)
		if err != nil {
			t.Fatalf("%d: %v", i, err)
		}
		if got, err := DecodeControl(b); err != nil || !reflect.DeepEqual(got, c) || !StepControl(c.Payload) || len(b) > 1<<20-8<<10 {
			t.Fatalf("%d: %d bytes, %+v, %v", i, len(b), got, err)
		}
	}
}

// What is above a limit or does not belong to what is asked or said is refused by the field's name, at both ends.
func TestFenceLimits(t *testing.T) {
	there, back := stepHeader()
	refused := func(kind uint16, h ControlHeader, want string, v any) {
		t.Helper()
		if _, err := EncodeControl(NormalControl{h, v}); err == nil || !strings.Contains(err.Error(), want+": ") {
			t.Errorf("%s out: %v", want, err)
		}
		if got, err := DecodeControl(orderEnvelope(byte(kind), h, plain(nil, reflect.ValueOf(v)))); err == nil || !strings.Contains(err.Error(), want+": ") || got.Payload != nil {
			t.Errorf("%s in: %v", want, err)
		}
	}
	for _, c := range []struct {
		field string
		what  uint8
		edit  func(*FenceAsk)
	}{
		{"What", FenceJoin, func(q *FenceAsk) { q.What = 0 }},
		{"What", FenceJoin, func(q *FenceAsk) { q.What = FenceEnded + 1 }},
		{"Ask", FenceJoin, func(q *FenceAsk) { q.Ask = UUID{} }},
		{"VM", FenceFloor, func(q *FenceAsk) { q.VM = nil }},
		{"VM", FenceKeepFloor, func(q *FenceAsk) { q.VM = new(UUID) }},
		{"VM", FenceJoin, func(q *FenceAsk) { q.VM = fenceAsk(FenceFloor).VM }},
		{"VM", FenceJoins, func(q *FenceAsk) { q.VM = fenceAsk(FenceFloor).VM }},
		{"VM", FenceEnded, func(q *FenceAsk) { q.VM = fenceAsk(FenceFloor).VM }},
		{"Bytes", FenceEnded, func(q *FenceAsk) { q.Bytes = []byte("x") }},
		{"Bytes", FenceJoin, func(q *FenceAsk) { q.Bytes = nil }},
		{"Bytes", FenceKeepFloor, func(q *FenceAsk) { q.Bytes = nil }},
		{"Bytes", FenceJoins, func(q *FenceAsk) { q.Bytes = []byte("x") }},
		{"Bytes", FenceFloor, func(q *FenceAsk) { q.Bytes = []byte("x") }},
		{"Bytes", FenceJoin, func(q *FenceAsk) { q.Bytes = make([]byte, MaxFenceBytes+1) }},
	} {
		q := fenceAsk(c.what)
		c.edit(&q)
		refused(ControlFenceAskKind, there, "FenceAsk."+c.field, q)
	}
	for _, c := range []struct {
		field string
		state uint8
		edit  func(*FenceSaid)
	}{
		{"State", FenceTold, func(a *FenceSaid) { a.State = 0 }},
		{"State", FenceConflict, func(a *FenceSaid) { a.State++ }},
		{"By", FenceTold, func(a *FenceSaid) { a.By.Incarnation = UUID{} }},
		{"Bytes", FenceLost, func(a *FenceSaid) { a.Bytes = []byte("x") }},
		{"Bytes", FenceTold, func(a *FenceSaid) { a.Bytes = make([]byte, MaxFenceBytes+1) }},
		{"Detail", FenceTold, func(a *FenceSaid) { a.Detail = "why" }},
		{"Detail", FenceRefused, func(a *FenceSaid) { a.Detail = "why" }},
		{"Detail", FenceNotSaid, func(a *FenceSaid) { a.Detail = "a\nb" }},
		{"Detail", FenceNotSaid, func(a *FenceSaid) { a.Detail = strings.Repeat("d", 129) }},
	} {
		a := fenceSaid(c.state)
		c.edit(&a)
		refused(ControlFenceSaidKind, back, "FenceSaid."+c.field, a)
	}
}

// Only the launch that was asked answers, on this session and about this ask.
func TestCheckFence(t *testing.T) {
	there, back := stepHeader()
	for what, c := range map[string]struct {
		what, state uint8
		edit        func(*ControlHeader, *FenceSaid)
		ok          bool
	}{
		"the records":       {FenceJoins, FenceTold, nil, true},
		"no record":         {FenceJoins, FenceTold, func(_ *ControlHeader, a *FenceSaid) { a.Bytes = nil }, true},
		"it is kept":        {FenceJoin, FenceTold, func(_ *ControlHeader, a *FenceSaid) { a.Bytes = nil }, true},
		"kept, with bytes":  {FenceKeepFloor, FenceTold, nil, false},
		"a lost floor":      {FenceFloor, FenceLost, nil, true},
		"another ask":       {FenceJoins, FenceTold, func(_ *ControlHeader, a *FenceSaid) { a.Ask = fixtureUUID(0xe8) }, false},
		"another launch":    {FenceJoins, FenceTold, func(_ *ControlHeader, a *FenceSaid) { a.By.Incarnation = fixtureUUID(0x77) }, false},
		"another session":   {FenceJoins, FenceTold, func(h *ControlHeader, _ *FenceSaid) { h.Session = fixtureUUID(0x77) }, false},
		"another authority": {FenceJoins, FenceTold, func(h *ControlHeader, _ *FenceSaid) { h.Authority[0]++ }, false},
	} {
		h, a := back, fenceSaid(c.state)
		if c.edit != nil {
			c.edit(&h, &a)
		}
		if _, err := CheckFence(NormalControl{there, fenceAsk(c.what)}, NormalControl{h, a}); (err == nil) != c.ok {
			t.Errorf("%s: %v", what, err)
		}
	}
	if _, err := CheckFence(NormalControl{there, fenceAsk(FenceJoins)}, NormalControl{back, factsOf(t)}); err == nil {
		t.Error("facts are no answer")
	}
}
