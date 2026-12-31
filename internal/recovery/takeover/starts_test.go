package takeover

import (
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// Before anything is closed the controller holds the later agreed start against what each of the two nodes has whole.
func TestBothNodesHaveTheStartOfASurvey(t *testing.T) {
	at := func(n int) record.AgreedStart {
		return record.AgreedStart{Serial: uint64(n), Digest: record.Hash{byte(n)}} //nolint:gosec // small
	}
	says := func(agreed int, kept ...int) *record.FactsStarts {
		out := &record.FactsStarts{}
		if agreed > 0 {
			x := at(agreed)
			out.Agreed = &x
		}
		for _, n := range kept {
			out.Kept = append(out.Kept, at(n))
		}
		return out
	}
	other := says(4, 4)
	other.Agreed.Digest = record.Hash{99}
	bare := says(0)
	bare.NoBase = true
	b, c := "node "+id(nodeB).String(), "node "+id(nodeC).String()
	w := newWorld(t)
	for name, x := range map[string]struct {
		here, there *record.FactsStarts
		want        []string
	}{
		"no transactions":            {nil, nil, nil},
		"no start":                   {says(0), says(0, 2), nil},
		"the same":                   {says(2, 2), says(2, 2, 3), nil},
		"the partner is ahead":       {says(4, 4), says(2, 2, 3, 4), nil},
		"the third node is ahead":    {says(0, 2, 3), says(3, 3, 4), nil},
		"never noted, and lost":      {says(3, 3), says(0), []string{c}},
		"the later one is damaged":   {says(2, 2, 3), says(4, 4), []string{b}},
		"nobody has it whole":        {says(3), says(1, 1), []string{b, c}},
		"another one at that slot":   {says(4, 4), other, []string{"slot 4"}},
		"one node says nothing":      {says(4, 4), nil, nil},
		"and the other one says it":  {nil, says(4), nil},
		"no base":                    {bare, says(0), []string{b}},
		"no base, and none is asked": {bare, says(2, 2), []string{b}}, // for the later one
		"its own one is not whole":   {says(2, 3), says(3, 3), nil},
		"another digest is no start": {says(4, 4), &record.FactsStarts{Kept: []record.AgreedStart{{Serial: 4, Digest: record.Hash{99}}}}, []string{c}},
	} {
		w.nodes[id(nodeB)].facts.Starts, w.nodes[id(nodeC)].facts.Starts = x.here, x.there
		_, l, err := w.atB().look(t.Context(), w.command(), record.UUID{})
		var got []string
		for _, line := range l {
			if line.Name == BlockTransaction {
				got = append(got, line.Reason)
			}
		}
		if err != nil || !slices.EqualFunc(got, x.want, strings.Contains) {
			t.Errorf("%s: %q, want %q (%v)", name, got, x.want, err)
		}
	}
}
