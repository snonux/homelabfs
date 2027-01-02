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
		if err := CheckSuccessor(old, next, p, reporters); err != nil {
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
		if edit(&bad); !errors.Is(CheckSuccessor(old, bad, p, pair), ErrSuccessor) {
			t.Errorf("%s is taken", name)
		}
	}
}

// A stays in its launch. The third node becomes the partner, or B stays it, also in a later launch, as A has all that B had in memory.
func TestSuccessorWithTheOldSequencer(t *testing.T) {
	old, p, pair := closed(t)
	for _, partner := range []record.Launch{pair[1], old.OwnerPartner, {Node: old.OwnerPartner.Node, Incarnation: id(78)}} {
		next, err := Successor(old, p, id(27), [2]record.Launch{old.Sequencer, partner}, []record.Hash{{6}})
		if err != nil || next.Sequencer != old.Sequencer || next.OwnerPartner != partner || CheckSuccessor(old, next, p, [2]record.Launch{partner, old.Sequencer}) != nil {
			t.Fatalf("%+v, %v", next, err)
		}
		if err := CheckSuccessor(old, next, p, pair); partner != pair[1] && !errors.Is(err, ErrSuccessor) {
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
