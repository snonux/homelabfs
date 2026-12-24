package sequencer

import (
	"context"
	"testing"

	"git.buetow.org/homelabfs/internal/admission"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// Between is true only while nothing of a slot is in the view or in the stream.
func TestBetween(t *testing.T) {
	for name, x := range map[string]struct {
		m    Machine
		want bool
	}{
		"idle":              {Machine{}, true},
		"queued":            {Machine{queued: map[*admission.Lease]Request{nil: {}}}, true},
		"planning again":    {Machine{slot: &outstanding{phase: idle}}, true},
		"waits for room":    {Machine{slot: &outstanding{phase: planned, waited: true}}, true},
		"staged":            {Machine{slot: &outstanding{phase: planned, waited: true, staged: true}}, false},
		"granted":           {Machine{slot: &outstanding{phase: granted, staged: true}}, false},
		"poisoned":          {Machine{poisoned: true}, false},
		"a barrier is open": {Machine{barrier: &barrier{}}, false},
	} {
		if got := x.m.Between(); got != x.want {
			t.Errorf("%s: %v", name, got)
		}
	}
}

type replies struct {
	Network
	n int
}

func (r *replies) Reply(context.Context, record.Launch, record.RequestReply) error {
	r.n++
	return nil
}

// DenyWaiting refuses only a request in the very state that a refusal for want
// of room leaves. Every one of its guards alone keeps the request.
func TestDenyWaitingGuards(t *testing.T) {
	for name, x := range map[string]struct {
		edit   func(*Machine)
		denied bool
	}{
		"waits for room": {func(*Machine) {}, true},
		"poisoned":       {func(m *Machine) { m.poisoned = true }, false},
		"no slot":        {func(m *Machine) { m.slot = nil }, false},
		"not planned":    {func(m *Machine) { m.slot.phase = idle }, false},
		"granted":        {func(m *Machine) { m.slot.phase = granted }, false},
		"not refused":    {func(m *Machine) { m.slot.waited = false }, false},
		"staged":         {func(m *Machine) { m.slot.staged = true }, false},
	} {
		t.Run(name, func(t *testing.T) {
			budget, err := admission.New(admission.DefaultConfig())
			if err != nil {
				t.Fatal(err)
			}
			if _, err := budget.Enqueue(admission.Request{Peer: "peer", Volume: "volume", Closure: "closure", Class: admission.Live, Cost: admission.Resources{Operations: 1, Workers: 1}, Mutating: true}); err != nil {
				t.Fatal(err)
			}
			lease, ok := budget.Next()
			if !ok {
				t.Fatal("no lease")
			}
			net := &replies{}
			m := &Machine{config: Config{Network: net}, slot: &outstanding{phase: planned, waited: true, lease: lease}}
			x.edit(m)
			before := m.slot
			denied, err := m.DenyWaiting(t.Context())
			if err != nil || denied != x.denied || (net.n == 1) != x.denied || !x.denied && m.slot != before || x.denied && m.slot != nil {
				t.Fatalf("denied %v, %v, %d replies, slot %+v", denied, err, net.n, m.slot)
			}
		})
	}
}
