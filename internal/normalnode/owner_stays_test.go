package normalnode

import (
	"errors"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/nextview"
)

// A view that published and is gone bars every other authority, but not the one that a takeover made of its disk.
func TestASuccessorIsNoSecondView(t *testing.T) {
	old, next := record.Hash{7}, record.Hash{8}
	for what, x := range map[string]struct {
		k  *succession
		at record.Hash
		ok bool
	}{
		"no takeover":              {nil, next, false},
		"behind it":                {&succession{hash: next, before: []record.Hash{{6}, old}, view: new(nextview.View)}, next, true},
		"behind another one":       {&succession{hash: next, before: []record.Hash{{6}}, view: new(nextview.View)}, next, false},
		"without files":            {&succession{hash: next, before: []record.Hash{old}}, next, false},
		"the old authority itself": {&succession{hash: old, before: []record.Hash{old}, view: new(nextview.View)}, old, false},
		"one that is not at hand":  {&succession{hash: next, before: []record.Hash{old}, view: new(nextview.View)}, record.Hash{9}, false},
	} {
		w, _ := newRoleWorld(t, 41)
		s := w.nodes[roleA].r.roles
		s.gone = map[record.Hash]bool{old: true}
		if x.k != nil {
			s.inherited.Store(x.k)
		}
		if err := s.secondErrUnder(x.at); x.ok != (err == nil) || !x.ok && !errors.Is(err, errGone) {
			t.Errorf("%s: %v", what, err)
		}
		if s.gone[record.Hash{5}] = true; !errors.Is(s.secondErrUnder(x.at), errGone) {
			t.Errorf("%s: a second view that is gone is passed over", what)
		}
	}
}

// What the retirement knows of slots ends with their authority. A contradiction does not: it is about this process.
func TestTheRetirementStartsOver(t *testing.T) {
	var s retiredState
	s.last, s.read, s.damage = 90, time.Unix(1, 0), errors.New("a copy")
	s.stop()
	s.startsOver()
	if s.last != 0 || s.ends != nil || !s.read.IsZero() || s.damage != nil || !s.hasStopped() {
		t.Fatalf("%+v", &s)
	}
	(*checkpointer)(nil).startsOver()
}
