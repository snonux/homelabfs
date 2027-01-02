package resolved

import (
	"errors"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

func id(b byte) record.UUID { return record.UUID{6: 0x40, 8: 0x80, 15: b} }

func launch(n byte) record.Launch { return record.Launch{Node: id(n), Incarnation: id(n + 10)} }

// closed is an authority of the nodes 1 to 3, the promise that closes it, and the pair behind it.
func closed(t *testing.T) (record.NormalAuthority, record.TransitionPromise, [2]record.Launch) {
	t.Helper()
	nodes := []record.UUID{id(1), id(2), id(3)}
	a := record.NormalAuthority{Cluster: id(20), Registry: id(21), RegistryRevision: 4, RecoveryGeneration: id(22), Closure: id(23), ManifestVersion: 1, ManifestSHA256: record.SettingsManifest(true), Admitted: nodes,
		Volumes:   []record.NormalVolume{{Volume: id(24), Generation: id(25), Configuration: id(26), Epoch: 7, Replicas: nodes}},
		Sequencer: launch(1), OwnerPartner: launch(2), FenceLineage: []record.Hash{{5}}}
	hash, err := record.NormalAuthorityHash(a)
	if err != nil {
		t.Fatal(err)
	}
	return a, record.TransitionPromise{Transition: id(30), PredecessorAuthority: hash, RegistryRevision: 5, Epoch: 9, Term: 3}, [2]record.Launch{{Node: id(2), Incarnation: id(42)}, {Node: id(3), Incarnation: id(43)}}
}

// The successor keeps everything but what a takeover changes, and each node takes it in whichever order it has the reports.
func TestSuccessor(t *testing.T) {
	old, p, pair := closed(t)
	next, err := Successor(old, p, id(27), pair, []record.Hash{{6}, {5}, {4}, {6}})
	if err != nil {
		t.Fatal(err)
	}
	if v := next.Volumes[0]; v.Epoch != 9 || v.Configuration != id(27) || next.RegistryRevision != 5 || next.Sequencer != pair[0] || next.OwnerPartner != pair[1] ||
		!slices.Equal(next.FenceLineage, []record.Hash{{4}, {5}, {6}}) || !record.KeepsSettings(next, old) || old.Volumes[0].Epoch != 7 {
		t.Fatalf("%+v", next)
	}
	for _, reporters := range [][2]record.Launch{pair, {pair[1], pair[0]}} {
		if err := CheckSuccessor(old, next, p, reporters, record.UUID{}); err != nil {
			t.Error(err)
		}
	}
	for name, edit := range map[string]func(*record.NormalAuthority){
		"another cluster":         func(a *record.NormalAuthority) { a.Cluster = id(99) },
		"another closure":         func(a *record.NormalAuthority) { a.Closure = id(99) },
		"another generation":      func(a *record.NormalAuthority) { a.RecoveryGeneration = id(99) },
		"another revision":        func(a *record.NormalAuthority) { a.RegistryRevision++ },
		"another manifest":        func(a *record.NormalAuthority) { a.ManifestVersion++ },
		"another setting":         func(a *record.NormalAuthority) { a.ManifestSHA256 = record.SettingsManifest(false) },
		"another epoch":           func(a *record.NormalAuthority) { a.Volumes[0].Epoch++ },
		"the old configuration":   func(a *record.NormalAuthority) { a.Volumes[0].Configuration = id(26) },
		"fewer nodes":             func(a *record.NormalAuthority) { a.Admitted = a.Admitted[1:] },
		"a lost fence":            func(a *record.NormalAuthority) { a.FenceLineage = []record.Hash{{4}, {6}} },
		"no new fence":            func(a *record.NormalAuthority) { a.FenceLineage = []record.Hash{{5}} },
		"another launch":          func(a *record.NormalAuthority) { a.Sequencer.Incarnation = id(99) },
		"C is the next sequencer": func(a *record.NormalAuthority) { a.Sequencer, a.OwnerPartner = a.OwnerPartner, a.Sequencer },
		"no volume":               func(a *record.NormalAuthority) { a.Volumes = nil },
	} {
		bad := next
		bad.Volumes, bad.FenceLineage = slices.Clone(next.Volumes), slices.Clone(next.FenceLineage)
		if edit(&bad); !errors.Is(CheckSuccessor(old, bad, p, pair, record.UUID{}), ErrSuccessor) {
			t.Errorf("%s is taken", name)
		}
	}
}

// A stays in its launch. The third node becomes the partner, or B stays it, also in a later launch, as A has all that B had in memory.
func TestSuccessorWithTheOldSequencer(t *testing.T) {
	old, p, pair := closed(t)
	for _, partner := range []record.Launch{pair[1], old.OwnerPartner, {Node: old.OwnerPartner.Node, Incarnation: id(78)}} {
		next, err := Successor(old, p, id(27), [2]record.Launch{old.Sequencer, partner}, []record.Hash{{6}})
		if err != nil || next.Sequencer != old.Sequencer || next.OwnerPartner != partner || CheckSuccessor(old, next, p, [2]record.Launch{partner, old.Sequencer}, record.UUID{}) != nil {
			t.Fatalf("%+v, %v", next, err)
		}
		if err := CheckSuccessor(old, next, p, pair, record.UUID{}); partner != pair[1] && !errors.Is(err, ErrSuccessor) {
			t.Fatalf("taken from a pair without A: %v", err)
		}
	}
}

func TestNoSuccessor(t *testing.T) {
	old, p, pair := closed(t)
	other := p
	other.PredecessorAuthority[0]++
	early := p
	early.Epoch = 7
	for name, x := range map[string]struct {
		p      record.TransitionPromise
		pair   [2]record.Launch
		fences []record.Hash
	}{
		"a promise about another authority":        {other, pair, []record.Hash{{6}}},
		"the epoch of the old one":                 {early, pair, []record.Hash{{6}}},
		"the lost node is the partner":             {p, [2]record.Launch{pair[0], launch(1)}, []record.Hash{{6}}},
		"nothing shows that A is over":             {p, pair, nil},
		"A stays and nothing shows that C is over": {p, [2]record.Launch{launch(1), pair[0]}, nil},
		"A stays with itself":                      {p, [2]record.Launch{launch(1), launch(1)}, []record.Hash{{6}}},
		"a later launch of A stays":                {p, [2]record.Launch{{Node: id(1), Incarnation: id(77)}, pair[1]}, []record.Hash{{6}}},
		"A stays and nothing shows that B is over": {p, [2]record.Launch{launch(1), pair[1]}, nil},
	} {
		if _, err := Successor(old, x.p, id(27), x.pair, x.fences); !errors.Is(err, ErrSuccessor) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// A successor takes one node in, and only the one that the node that checks it knows too. It keeps no copy, and has no role.
func TestSuccessorTakesANodeIn(t *testing.T) {
	old, p, pair := closed(t)
	fences := []record.Hash{{6}}
	for _, n := range []record.UUID{id(4), {6: 0x40, 8: 0x80}} { // behind the others, and before them
		next, err := SuccessorWith(Change{Admit: n}, old, p, id(27), pair, fences)
		if err != nil || len(next.Admitted) != 4 || !slices.Contains(next.Admitted, n) || !slices.Equal(next.Volumes[0].Replicas, old.Admitted) || len(old.Admitted) != 3 {
			t.Fatalf("%+v, %v", next, err)
		}
		if err := CheckSuccessor(old, next, p, pair, n); err != nil {
			t.Error(err)
		}
		for _, spare := range []record.UUID{{}, id(5), id(1)} {
			if err := CheckSuccessor(old, next, p, pair, spare); !errors.Is(err, ErrSuccessor) {
				t.Errorf("at a node that knows %v: %v", spare, err)
			}
		}
		for name, edit := range map[string]func(*record.NormalAuthority){
			"with a copy": func(a *record.NormalAuthority) { a.Volumes[0].Replicas = slices.Clone(a.Admitted) },
			"in the place of C": func(a *record.NormalAuthority) {
				a.Admitted = slices.DeleteFunc(a.Admitted, func(x record.UUID) bool { return x == id(3) })
			},
			"and one more":         func(a *record.NormalAuthority) { a.Admitted = append(a.Admitted, id(9)) },
			"as the next partner":  func(a *record.NormalAuthority) { a.OwnerPartner = record.Launch{Node: n, Incarnation: id(44)} },
			"with its copy, not C": func(a *record.NormalAuthority) { a.Volumes[0].Replicas[2] = n },
		} {
			bad := next
			bad.Admitted, bad.Volumes = slices.Clone(next.Admitted), slices.Clone(next.Volumes)
			bad.Volumes[0].Replicas = slices.Clone(next.Volumes[0].Replicas)
			if edit(&bad); !errors.Is(CheckSuccessor(old, bad, p, pair, n), ErrSuccessor) {
				t.Errorf("%s is taken", name)
			}
		}
		if without, err := Successor(old, p, id(27), pair, fences); err != nil || CheckSuccessor(old, without, p, pair, n) != nil {
			t.Errorf("a takeover that takes nobody in, beside a prepared place: %v", err)
		}
		if _, err := SuccessorWith(Change{Admit: id(8)}, next, p, id(28), pair, fences); !errors.Is(err, ErrSuccessor) {
			t.Errorf("a fifth node: %v", err)
		}
	}
	runs := old
	runs.ManifestSHA256 = record.RunsManifest()
	for name, x := range map[string]struct {
		a record.NormalAuthority
		n record.UUID
	}{"one that is in": {old, id(3)}, "no node": {old, record.UUID{}}, "with transactions": {runs, id(4)}} {
		if MayAdmit(x.a, x.n) == nil {
			t.Error(name)
		}
	}
}

// The node that the takeover gives up stays admitted, and its copy goes to the fourth one or to one that is taken in by the same change. A node
// checks by the two authorities alone that this is all.
func TestSuccessorMovesACopy(t *testing.T) {
	old, p, pair := closed(t)
	fences := []record.Hash{{1}}
	d := id(4)
	four := old
	four.Admitted = append(slices.Clone(old.Admitted), d)
	p.PredecessorAuthority, _ = record.NormalAuthorityHash(four)
	lost := slices.DeleteFunc(slices.Clone(old.Admitted), func(n record.UUID) bool { return n == pair[0].Node || n == pair[1].Node })[0]
	want := sorted([]record.UUID{pair[0].Node, pair[1].Node, d})
	before := slices.Clone(four.Volumes[0].Replicas)
	next, err := SuccessorWith(Change{CopyTo: d}, four, p, id(27), pair, fences)
	if err != nil || !slices.Equal(next.Volumes[0].Replicas, want) || !slices.Equal(next.Admitted, four.Admitted) || !slices.Equal(four.Volumes[0].Replicas, before) {
		t.Fatalf("%+v, %v", next, err)
	}
	if ch, err := ChangeOf(four, next); err != nil || ch != (Change{CopyTo: d}) {
		t.Errorf("%+v, %v", ch, err)
	}
	if err := CheckSuccessor(four, next, p, pair, record.UUID{}); err != nil {
		t.Error(err)
	}
	for name, edit := range map[string]func(*record.NormalAuthority){
		"no copy less": func(a *record.NormalAuthority) { a.Volumes[0].Replicas = sorted(append(slices.Clone(before), d)) },
		"a copy less": func(a *record.NormalAuthority) {
			a.Volumes[0].Replicas = sorted([]record.UUID{pair[0].Node, pair[1].Node})
		},
		"B keeps none": func(a *record.NormalAuthority) { a.Volumes[0].Replicas = sorted([]record.UUID{pair[0].Node, lost, d}) },
		"a copy at nobody": func(a *record.NormalAuthority) {
			a.Volumes[0].Replicas = sorted([]record.UUID{pair[0].Node, pair[1].Node, id(9)})
		},
		"two are new": func(a *record.NormalAuthority) { a.Volumes[0].Replicas = sorted([]record.UUID{pair[0].Node, id(9), d}) },
		"the lost one is put out": func(a *record.NormalAuthority) {
			a.Admitted = slices.DeleteFunc(a.Admitted, func(n record.UUID) bool { return n == lost })
		},
		"the order is another one ": func(a *record.NormalAuthority) { slices.Reverse(a.Volumes[0].Replicas) },
	} {
		bad := next
		bad.Admitted, bad.Volumes = slices.Clone(next.Admitted), slices.Clone(next.Volumes)
		bad.Volumes[0].Replicas = slices.Clone(next.Volumes[0].Replicas)
		if edit(&bad); !errors.Is(CheckSuccessor(four, bad, p, pair, record.UUID{}), ErrSuccessor) {
			t.Errorf("%s: it is taken", name)
		}
	}

	p.PredecessorAuthority, _ = record.NormalAuthorityHash(old)
	both, err := SuccessorWith(Change{Admit: d, CopyTo: d}, old, p, id(27), pair, fences)
	if err != nil || !slices.Equal(both.Volumes[0].Replicas, want) || len(both.Admitted) != 4 || !slices.Contains(both.Admitted, lost) {
		t.Fatalf("%+v, %v", both, err)
	}
	if err := CheckSuccessor(old, both, p, pair, d); err != nil {
		t.Error(err)
	}
	if err := CheckSuccessor(old, both, p, pair, record.UUID{}); !errors.Is(err, ErrSuccessor) {
		t.Errorf("at a node that has no place for it: %v", err)
	}

	runs := four
	runs.ManifestSHA256 = record.RunsManifest()
	two := four
	two.Volumes = append(slices.Clone(four.Volumes), four.Volumes[0])
	for name, x := range map[string]struct {
		a  record.NormalAuthority
		ch Change
	}{
		"it has one":                 {four, Change{CopyTo: pair[0].Node}},
		"the lost one has one":       {four, Change{CopyTo: lost}},
		"it is not in":               {old, Change{CopyTo: d}},
		"another one is taken in":    {old, Change{Admit: id(5), CopyTo: d}},
		"no node":                    {four, Change{}},
		"with transactions":          {runs, Change{CopyTo: d}},
		"two volumes":                {two, Change{CopyTo: d}},
		"one taken in that has none": {four, Change{Admit: id(5), CopyTo: id(6)}},
	} {
		if MayCopyTo(x.a, x.ch) == nil {
			t.Error(name)
		}
	}
}
