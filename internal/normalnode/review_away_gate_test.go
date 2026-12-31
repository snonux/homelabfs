package normalnode

import (
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
)

type headOf struct{ at *record.SelectedRef }

func (h *headOf) RunBytes() int64           { return 0 }
func (h *headOf) Head() *record.SelectedRef { return h.at }

func TestReviewThirdStop(t *testing.T) {
	g := newGateWorld(t)
	cl, err := g.a.roles.closureFor(g.a.hash)
	if err != nil {
		t.Fatal(err)
	}
	h, at, later := &headOf{}, uint64(slotsStop), true
	gate, err := NewRunGate(RunGateConfig{View: cl.view, Machine: h, Limits: simLimits, StopAt: func() uint64 { return at }, Later: func() bool { return later }})
	if err != nil {
		t.Fatal(err)
	}
	enter := func(name string, r origintxn.RunRequest, want error) {
		t.Helper()
		if _, err := gate.Enter(r); !errors.Is(err, want) {
			t.Errorf("%s: %v, want %v", name, err, want)
		} else if err == nil {
			gate.Leave(r)
		}
	}
	enter("a successor's first run, larger than the stop", origintxn.RunRequest{First: true, Slots: slotsStop + 1000, Bytes: 1 << 20, Partner: true}, nil)
	head := func(s uint64) { h.at = &record.SelectedRef{Slot: record.OrderedSlot{Serial: s}} }
	run := origintxn.RunRequest{Slots: 24, Bytes: 1 << 16, Partner: true}
	head(slotsStop - 24)
	enter("the last one", run, nil)
	head(slotsStop - 23)
	enter("one more", run, fsapi.Unavailable)
	enter("nothing to write", origintxn.RunRequest{}, nil)
	later = false
	enter("one more, C away", run, fsapi.NoSpace)
	at += 400
	enter("a later start is agreed", run, nil)
	at = 0
	enter("no round yet", run, nil)
}
