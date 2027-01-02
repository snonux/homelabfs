package takeover

import (
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/resolved"
)

// The policy may name the node that has a place, and nothing else than that.
func TestThePolicyWithASpare(t *testing.T) {
	three := []record.UUID{id(1), id(2), id(3)}
	for name, x := range map[string]struct {
		policy, authority []record.UUID
		want              bool
	}{
		"one more":          {append(slices.Clone(three), id(4)), three, true},
		"two more":          {append(slices.Clone(three), id(4), id(5)), three, false},
		"another in place":  {[]record.UUID{id(1), id(2), id(4), id(5)}, three, false},
		"one less":          {three, append(slices.Clone(three), id(4)), false},
		"a fifth":           {append(slices.Clone(three), id(4), id(5)), append(slices.Clone(three), id(4)), false},
		"two nodes and one": {three, three[:2], false},
	} {
		if got := hasSpare(x.policy, x.authority); got != x.want {
			t.Errorf("%s: %v", name, got)
		}
	}
}

// Both nodes have to know the node. One of an older build says nothing, and that is a no before anything is stopped.
func TestWhoMayBeTakenIn(t *testing.T) {
	w := newWorld(t)
	a := w.nodes[id(nodeC)].facts.Authority
	b, c, d := w.nodes[id(nodeB)].facts, w.nodes[id(nodeC)].facts, id(44)
	for name, x := range map[string]struct {
		admit, atB, atC record.UUID
		want            int
	}{
		"nobody asks":                {record.UUID{}, d, d, 0},
		"both know it":               {d, d, d, 0},
		"B is of an older build":     {d, record.UUID{}, d, 1},
		"C has no guest of it":       {d, d, record.UUID{}, 1},
		"they know another one":      {d, id(5), id(5), 2},
		"it is B":                    {id(nodeB), d, d, 1},
		"nobody has a place for one": {d, record.UUID{}, record.UUID{}, 2},
	} {
		b.Spare, c.Spare = x.atB, x.atC
		var l lines
		l.admits(x.admit, a, b, c)
		if len(l) != x.want || slices.ContainsFunc(l, func(b Line) bool { return b.Name != BlockAdmit || !strings.Contains(b.Needs, "--admit") }) {
			t.Errorf("%s: %+v", name, l)
		}
	}
	if resolved.MayAdmit(a, d) != nil {
		t.Error("the authority of the test takes nobody")
	}
}
