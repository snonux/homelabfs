package sequencer_test

import (
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
)

// predecessorOf is the authority the fixture's A replaced: same cluster and
// recovery generation, an older epoch and another sequencer launch.
func predecessorOf(a record.NormalAuthority, seq record.Launch) record.NormalAuthority {
	p := a
	p.Volumes = append([]record.NormalVolume(nil), a.Volumes...)
	p.Volumes[0].Epoch = 1
	p.Sequencer = seq
	return p
}

func originCoverage(f *fixture, l record.Launch, through uint64) record.SourceCoverage {
	s := f.stream(l.Node)
	last := record.NormalRef{Stream: s, Sequence: through, Creator: l, Kind: record.NormalResultKind, SHA256: record.Hash{byte(through)}}
	return record.SourceCoverage{Stream: s, Holder: l, Through: through, Last: last}
}

// R04 leftover (er3): a fresh Machine on a replaced A starts with no
// coverage. SeedReplacedA installs the recovery's origin-held durable
// prefixes, so the first barrier names them; copies held by the new pair are
// retention, not origin coverage, and are skipped.
func TestSeedReplacedANamesRecoveredCoverage(t *testing.T) {
	f := newFixture(t)
	pred := predecessorOf(f.authority, record.Launch{Node: uid(22), Incarnation: uid(23)})
	o2 := originCoverage(f, launchO2, 4)
	shorter := originCoverage(f, launchO2, 2)
	copyAtB := o2
	copyAtB.Holder = launchB // a copy of O2's stream at the new B
	if err := f.machine.SeedReplacedA([]record.NormalAuthority{pred}, []record.SourceCoverage{shorter, copyAtB, o2}); err != nil {
		t.Fatal(err)
	}
	// The first slot of the successor makes a visible cut; O2 sends nothing.
	h := f.appendHandle()
	f.submit(launchO1, 1, fsapi.Command{Operation: fsapi.Write, Handle: h, Data: []byte("ab")})
	f.step(sequencer.Granted)
	f.origin(launchO1).complete(true)
	f.submitBarrier(launchO1, 2)
	f.step(sequencer.BarrierIssued)
	b := f.net.barriers[len(f.net.barriers)-1].body
	found := false
	for _, s := range b.Sources {
		if s.Stream == o2.Stream {
			found = s.Holder == o2.Holder && s.Last == o2.Last && s.Through == o2.Through
		}
		if s.Holder == launchB {
			t.Fatalf("copy at B listed as origin coverage: %+v", s)
		}
	}
	if !found {
		t.Fatalf("barrier sources %+v, want O2's recovered origin coverage", b.Sources)
	}
}

func TestSeedReplacedARefusals(t *testing.T) {
	cases := map[string]struct {
		pred    func(f *fixture) []record.NormalAuthority
		sources func(f *fixture) []record.SourceCoverage
		want    error
	}{
		"continuous A is not replaced": {
			pred: func(f *fixture) []record.NormalAuthority {
				return []record.NormalAuthority{predecessorOf(f.authority, launchA)}
			},
			want: fsapi.Invalid,
		},
		"no predecessor": {
			pred: func(*fixture) []record.NormalAuthority { return nil },
			want: fsapi.Invalid,
		},
		"predecessor of another recovery generation": {
			pred: func(f *fixture) []record.NormalAuthority {
				p := predecessorOf(f.authority, record.Launch{Node: uid(22), Incarnation: uid(23)})
				p.RecoveryGeneration = uid(99)
				return []record.NormalAuthority{p}
			},
			want: fsapi.Invalid,
		},
		"two Lasts at one prefix": {
			sources: func(f *fixture) []record.SourceCoverage {
				a, b := originCoverage(f, launchO1, 4), originCoverage(f, launchO1, 4)
				b.Last.SHA256[1] = 9
				return []record.SourceCoverage{a, b}
			},
			want: fsapi.Stale,
		},
		"malformed origin coverage": {
			sources: func(f *fixture) []record.SourceCoverage {
				c := originCoverage(f, launchO1, 4)
				c.Through = 5
				return []record.SourceCoverage{c}
			},
			want: fsapi.Invalid,
		},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			preds := []record.NormalAuthority{predecessorOf(f.authority, record.Launch{Node: uid(22), Incarnation: uid(23)})}
			if c.pred != nil {
				preds = c.pred(f)
			}
			var sources []record.SourceCoverage
			if c.sources != nil {
				sources = c.sources(f)
			}
			if err := f.machine.SeedReplacedA(preds, sources); !errors.Is(err, c.want) {
				t.Fatalf("got %v, want %v", err, c.want)
			}
		})
	}
}

// Only a fresh Machine can be seeded as a replaced A: once it recorded
// coverage or holds a slot, its history is its own and a seed is STALE.
func TestSeedReplacedARequiresFreshMachine(t *testing.T) {
	f := newFixture(t)
	h := f.appendHandle()
	f.submit(launchO1, 1, fsapi.Command{Operation: fsapi.Write, Handle: h, Data: []byte("ab")})
	f.step(sequencer.Granted)
	pred := predecessorOf(f.authority, record.Launch{Node: uid(22), Incarnation: uid(23)})
	if err := f.machine.SeedReplacedA([]record.NormalAuthority{pred}, nil); !errors.Is(err, fsapi.Stale) {
		t.Fatalf("seed of a running machine: %v", err)
	}
}

// Review round 1: an identical re-seed on the same Machine (an I3 retry after
// a lost answer) is accepted and changes nothing; a different re-seed, or one
// after the Machine has history of its own, stays STALE.
func TestSeedReplacedAIdenticalReseedIsIdempotent(t *testing.T) {
	f := newFixture(t)
	preds := []record.NormalAuthority{predecessorOf(f.authority, record.Launch{Node: uid(22), Incarnation: uid(23)})}
	seed := []record.SourceCoverage{originCoverage(f, launchO2, 4)}
	if err := f.machine.SeedReplacedA(preds, seed); err != nil {
		t.Fatal(err)
	}
	if err := f.machine.SeedReplacedA(preds, seed); err != nil {
		t.Fatalf("identical re-seed: %v", err)
	}
	longer := []record.SourceCoverage{originCoverage(f, launchO2, 5)}
	if err := f.machine.SeedReplacedA(preds, longer); !errors.Is(err, fsapi.Stale) {
		t.Fatalf("different re-seed: %v", err)
	}
	h := f.appendHandle()
	f.submit(launchO1, 1, fsapi.Command{Operation: fsapi.Write, Handle: h, Data: []byte("ab")})
	f.step(sequencer.Granted)
	f.origin(launchO1).complete(true)
	if err := f.machine.SeedReplacedA(preds, seed); !errors.Is(err, fsapi.Stale) {
		t.Fatalf("re-seed after the machine granted: %v", err)
	}
}

// Longest-wins does not depend on order: [longer, shorter] keeps the longer.
func TestSeedReplacedALongestWinsInAnyOrder(t *testing.T) {
	f := newFixture(t)
	preds := []record.NormalAuthority{predecessorOf(f.authority, record.Launch{Node: uid(22), Incarnation: uid(23)})}
	o2 := originCoverage(f, launchO2, 4)
	if err := f.machine.SeedReplacedA(preds, []record.SourceCoverage{o2, originCoverage(f, launchO2, 2)}); err != nil {
		t.Fatal(err)
	}
	h := f.appendHandle()
	f.submit(launchO1, 1, fsapi.Command{Operation: fsapi.Write, Handle: h, Data: []byte("ab")})
	f.step(sequencer.Granted)
	f.origin(launchO1).complete(true)
	f.submitBarrier(launchO1, 2)
	f.step(sequencer.BarrierIssued)
	for _, s := range f.net.barriers[len(f.net.barriers)-1].body.Sources {
		if s.Stream == o2.Stream && s.Through != 4 {
			t.Fatalf("shorter entry won: %+v", s)
		}
	}
}
