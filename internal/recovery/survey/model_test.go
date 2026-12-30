package survey

import (
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/selection"
	"git.buetow.org/homelabfs/internal/recovery/selection/squaretest"
)

const seeds = 300

// Without a lost end the reports select exactly what happened: each choice, and no effect
// for the last write if it has none.
func TestWholeDisksSelectTheHistory(t *testing.T) {
	t.Parallel()
	absent := 0
	for seed := range uint64(seeds) {
		h := newHistory(t, seed)
		h.run()
		h.crash()
		d, err := decides(t, h.attempt(), h.reports())
		if err != nil || !d.Ready() {
			t.Fatalf("seed %d: %v %+v", seed, err, d.Blocks)
		}
		h.judge()
		if why := h.lost(d); why != "" {
			t.Fatalf("seed %d: %s", seed, why)
		}
		for _, s := range d.Cut {
			w := h.writes[s.Serial-1]
			if want := w.choice > 0 && w.commit; (s.Outcome == selection.OutcomeCommit) != want {
				t.Fatalf("seed %d: slot %d is %+v, want commit %v", seed, s.Serial, s, want)
			}
			if s.Basis == selection.BasisClosedAbsence {
				absent++
			}
		}
	}
	if absent < seeds/20 {
		t.Fatalf("only %d slots without a choice: the histories do not reach the rule", absent)
	}
}

// losses runs the histories in which one or two disks lost their end, and counts those
// where an acknowledged write has no effect although something shows it. change may break
// the input of Select first.
func losses(t *testing.T, change func(*selection.Input)) (violations, ready, waits, quarantined, hidden int, first string) {
	t.Helper()
	for seed := range uint64(seeds) {
		h := newHistory(t, seed)
		h.run()
		h.crash()
		for i := range 1 + h.r.IntN(2) {
			n := (int(seed) + i) % nodes
			if i == 0 && h.r.IntN(2) == 0 { // the one that matters most
				n = h.writes[len(h.writes)-1].origin
			}
			h.loseEnd(n, h.r.IntN(2) == 0, h.r.IntN(2) == 0)
			if h.r.IntN(4) == 0 {
				h.nodes[n].mark = "an end was set aside"
			}
		}
		h.judge()
		in, err := InputOf(h.attempt(), h.reports())
		if err != nil {
			t.Fatal(err)
		}
		if change != nil {
			change(&in)
		}
		d := squaretest.Same(t, in)
		switch {
		case d.Ready():
			ready++
		case d.Quarantined():
			quarantined++
		default:
			waits++
		}
		for _, w := range h.writes {
			if w.acked && w.allowed {
				hidden++
			}
		}
		if why := h.lost(d); why != "" {
			violations++
			if first == "" {
				first = why
				t.Logf("seed %d: %s", seed, why)
			}
		}
	}
	return violations, ready, waits, quarantined, hidden, first
}

// The rule of this slice, with a lost end of each disk: an acknowledged write is never
// answered with no effect. The only way out is a loss that nothing on any disk shows.
func TestAcknowledgedWriteIsNeverWithoutEffect(t *testing.T) {
	t.Parallel()
	bad, ready, waits, quarantined, hidden, first := losses(t, nil)
	t.Logf("%d ready, %d wait, %d quarantined; %d writes lost with every trace", ready, waits, quarantined, hidden)
	if bad > 0 {
		t.Fatalf("%d histories: %s", bad, first)
	}
	if ready == 0 || waits == 0 || quarantined == 0 {
		t.Fatal("the histories do not reach every answer")
	}
}

// The model sees each rule: without one of them it finds a lost write.
func TestModelNeedsEachRule(t *testing.T) {
	t.Parallel()
	own := func(in *selection.Input) { // only what an origin says of itself
		var kept []record.SourceCoverage
		for _, c := range in.Sources {
			if c.Holder.Node == c.Stream.Origin {
				kept = append(kept, c)
			}
		}
		in.Sources = kept
	}
	statements := func(in *selection.Input, change func(*selection.Statement)) {
		for i := range in.Disks {
			for j := range in.Disks[i].Statements {
				change(&in.Disks[i].Statements[j])
			}
		}
	}
	for name, change := range map[string]func(*selection.Input){
		"the end": func(in *selection.Input) {
			own(in)
			statements(in, func(s *selection.Statement) { s.Through = 0 })
		},
		"the frame": func(in *selection.Input) {
			own(in)
			statements(in, func(s *selection.Statement) { s.Frame = nil })
		},
		"the mark": func(in *selection.Input) {
			for i := range in.Disks {
				in.Disks[i].Mark = ""
			}
			for i, r := range in.Reports {
				c := r.(selection.CloseReport)
				c.State = 3
				in.Reports[i] = c
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if bad, _, _, _, _, _ := losses(t, change); bad == 0 {
				t.Fatal("the model does not see that this rule is gone")
			}
		})
	}
}
