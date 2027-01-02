package takeover

import (
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/coord"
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

// Nothing changes the policy later, so it has to name the node before the command is taken.
func TestThePolicyNamesWhoIsTakenIn(t *testing.T) {
	w := newWorld(t)
	a := w.nodes[id(nodeC)].facts.Authority
	d := id(44)
	with := func(nodes ...record.UUID) Etcd {
		var p coord.Policy
		for _, n := range nodes {
			p.Registry.Nodes = append(p.Registry.Nodes, cluster.Node{ID: n, Admission: cluster.Admitted})
		}
		return Etcd{Policy: &coord.Snapshot{Policy: p}}
	}
	candidate := with(append(slices.Clone(a.Admitted), d)...)
	candidate.Policy.Policy.Registry.Nodes[3].Admission = cluster.Pending
	for name, x := range map[string]struct {
		admit record.UUID
		etcd  Etcd
		want  int
	}{
		"it does":                {d, with(append(slices.Clone(a.Admitted), d)...), 0},
		"nobody asks":            {record.UUID{}, with(a.Admitted...), 0},
		"three nodes":            {d, with(a.Admitted...), 1},
		"another one":            {d, with(append(slices.Clone(a.Admitted), id(45))...), 1},
		"and another one":        {d, with(append(slices.Clone(a.Admitted), d, id(45))...), 1},
		"not admitted there":     {d, candidate, 1},
		"no policy, said before": {d, Etcd{}, 0},
	} {
		var l lines
		l.policyAdmits(x.admit, a, x.etcd)
		if len(l) != x.want || x.want == 1 && l[0].Name != BlockAdmit {
			t.Errorf("%s: %+v", name, l)
		}
	}
}

// A copy moves to the one node that keeps none, or to the one that the same command takes in.
func TestWhoMayGetTheCopy(t *testing.T) {
	w := newWorld(t)
	three, d := w.nodes[id(nodeC)].facts.Authority, id(44)
	four := three
	four.Admitted = append(slices.Clone(three.Admitted), d)
	for name, x := range map[string]struct {
		a    record.NormalAuthority
		cmd  Command
		want int
	}{
		"nobody asks":         {three, Command{}, 0},
		"the fourth":          {four, Command{CopyTo: d}, 0},
		"one that comes now":  {three, Command{Admit: d, CopyTo: d}, 0},
		"one that is not in":  {three, Command{CopyTo: d}, 1},
		"another one comes":   {three, Command{Admit: id(45), CopyTo: d}, 1},
		"one that has a copy": {four, Command{CopyTo: id(nodeC)}, 1},
	} {
		var l lines
		l.copiesTo(x.cmd, x.a)
		if len(l) != x.want || x.want == 1 && (l[0].Name != BlockCopyTo || !strings.Contains(l[0].Needs, "--copy-to")) {
			t.Errorf("%s: %+v", name, l)
		}
	}
}

// The policy names the members of the first authority for good. Behind a takeover a copy can be at the fourth node, and nowhere else.
func TestThePolicyWithACopyThatMoved(t *testing.T) {
	w := newWorld(t)
	a := w.nodes[id(nodeC)].facts.Authority
	first := slices.Clone(a.Admitted)
	d, x := id(44), id(45)
	a.Admitted = append(slices.Clone(first), d)
	a.Volumes = slices.Clone(a.Volumes)
	a.Volumes[0].Replicas = []record.UUID{first[1], first[2], d}
	over := a
	over.Volumes = slices.Clone(a.Volumes)
	a.Volumes[0].Epoch, over.Volumes[0].Epoch = 1, 3
	if !record.TakenOver(over) || record.TakenOver(a) {
		t.Fatal("the authorities of the test are not the first one and one of a takeover")
	}
	policy := slices.Clone(a.Admitted)
	for name, c := range map[string]struct {
		policy, members []record.UUID
		a               record.NormalAuthority
		want            bool
	}{
		"it moved":                      {policy, first, over, true},
		"no takeover was before":        {policy, first, a, false},
		"the policy knows three":        {first, first, over, false},
		"the policy has another fourth": {append(slices.Clone(first), x), first, over, false},
		"a member that is not in":       {append(slices.Clone(policy), x), []record.UUID{first[0], first[1], x}, over, false},
		"two members":                   {policy, first[:2], over, false},
	} {
		if got := copyMoved(c.policy, c.members, c.a, c.a.Volumes[0]); got != c.want {
			t.Errorf("%s: %v", name, got)
		}
	}
}
