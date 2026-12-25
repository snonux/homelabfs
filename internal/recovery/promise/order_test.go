package promise

import (
	"context"
	"errors"
	"math"
	"testing"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// TestOrderTable pins every row of the P2 table at its boundaries, so that a
// mutated comparison (> to >=, && to ||, a dropped registry check) fails.
func TestOrderTable(t *testing.T) {
	pred := authority(5, vol1)
	base := func(t *testing.T) *Store {
		s := openReady(t, newSim(t, 0, 1), noGrants(), vol1)
		mustPromise(t, s, pred, promiseFor(t, pred, 9, 10, 20, 3), nil, Accepted)
		return s
	}
	cases := []struct {
		name           string
		tr             byte
		e, term, rr    uint64
		want           Outcome
		floorE, floorT uint64
	}{
		{"both higher", 8, 11, 21, 3, Accepted, 11, 21},
		{"registry higher", 8, 11, 21, 4, Accepted, 11, 21},
		{"registry lower", 8, 11, 21, 2, LowRevision, 10, 20},
		{"epoch only higher", 8, 11, 20, 3, Superseded, 10, 20},
		{"term only higher", 8, 10, 21, 3, Superseded, 10, 20},
		{"crossing", 8, 12, 19, 3, Superseded, 10, 20},
		{"lower", 8, 9, 19, 3, Superseded, 10, 20},
		{"equal different bytes", 8, 10, 20, 3, Conflict, 10, 20},
		{"identical retry", 9, 10, 20, 3, Duplicate, 10, 20},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s := base(t)
			p := promiseFor(t, pred, c.tr, c.e, c.term, c.rr)
			r := mustPromise(t, s, pred, p, nil, c.want)
			if (c.want == Superseded || c.want == LowRevision) && (r.Epoch != 10 || r.Term != 20) {
				t.Fatalf("superseded reports (%d,%d)", r.Epoch, r.Term)
			}
			if c.want == Conflict && len(r.Existing) == 0 {
				t.Fatal("conflict without the existing promise")
			}
			if e, term := effective(t, s, vol1); e != c.floorE || term != c.floorT {
				t.Fatalf("floor (%d,%d)", e, term)
			}
		})
	}
}

func TestOrderExhaustion(t *testing.T) {
	for _, c := range []struct{ e, term uint64 }{{math.MaxUint64, 20}, {10, math.MaxUint64}} {
		pred := authority(1, vol1)
		s := openReady(t, newSim(t, 0, 1), noGrants(), vol1)
		mustPromise(t, s, pred, promiseFor(t, pred, 9, c.e, c.term, 1), nil, Accepted)
		// Even the identical retry succeeds; anything else needs an operator.
		mustPromise(t, s, pred, promiseFor(t, pred, 9, c.e, c.term, 1), nil, Duplicate)
		mustPromise(t, s, pred, promiseFor(t, pred, 8, c.e, c.term, 1), nil, NeedsOperator)
		mustPromise(t, s, pred, promiseFor(t, pred, 8, 3, 3, 1), nil, NeedsOperator)
	}
}

func TestOrderRefusals(t *testing.T) {
	ctx := context.Background()
	pred := authority(5, vol1)
	s := openReady(t, newSim(t, 0, 1), noGrants(), vol1)
	// Predecessor hash mismatch.
	p := promiseFor(t, pred, 9, 6, 6, 1)
	p.PredecessorAuthority[0] ^= 1
	if _, err := s.Promise(ctx, pred, p, nil); !errors.Is(err, ErrInvalid) {
		t.Fatalf("hash mismatch: %v", err)
	}
	// A promise at or below the predecessor's own epoch cannot close it.
	if _, err := s.Promise(ctx, pred, promiseFor(t, pred, 9, 5, 6, 1), nil); !errors.Is(err, ErrInvalid) {
		t.Fatalf("epoch not above predecessor: %v", err)
	}
	// Another recovery generation is not comparable.
	foreign := authority(5, vol1)
	foreign.RecoveryGeneration = id(0x99)
	for i := range foreign.Volumes {
		foreign.Volumes[i].Generation = id(0x99)
	}
	if _, err := s.Promise(ctx, foreign, promiseFor(t, foreign, 9, 6, 6, 1), nil); !errors.Is(err, ErrForeignGeneration) {
		t.Fatalf("foreign generation: %v", err)
	}
	// A volume whose startup floor is incomplete refuses.
	other := authority(5, vol2)
	if _, err := s.Promise(ctx, other, promiseFor(t, other, 9, 6, 6, 1), nil); !errors.Is(err, ErrIncomplete) {
		t.Fatalf("incomplete floor: %v", err)
	}
}

// TestOrderAllOrNothing: one refusing volume writes nothing for any volume.
func TestOrderAllOrNothing(t *testing.T) {
	pred1 := authority(5, vol1)
	pred2 := authority(5, vol1, vol2)
	s := openReady(t, newSim(t, 0, 1), noGrants(), vol1, vol2)
	mustPromise(t, s, pred1, promiseFor(t, pred1, 9, 10, 10, 1), nil, Accepted)
	mustPromise(t, s, pred2, promiseFor(t, pred2, 8, 7, 7, 1), nil, Superseded)
	if e, _ := effective(t, s, vol2); e != 0 {
		t.Fatalf("vol2 raised to %d by a refused promise", e)
	}
	r := mustPromise(t, s, pred2, promiseFor(t, pred2, 8, 11, 11, 1), nil, Accepted)
	_ = r
	for _, v := range []([16]byte){vol1, vol2} {
		if e, term := effective(t, s, v); e != 11 || term != 11 {
			t.Fatalf("volume %v floor (%d,%d)", v, e, term)
		}
	}
}

// TestOrderCounterFloor covers the row where the floor is an etcd counter
// file at the candidate's counters: only a fresh matching grant accepts.
func TestOrderCounterFloor(t *testing.T) {
	ctx := context.Background()
	pred := authority(5, vol1, vol2)
	setup := func(t *testing.T) (*Store, *grants) {
		g := noGrants()
		g.set(vol1, id(0x50), 9, 9)
		g.set(vol2, id(0x51), 9, 9)
		s := openReady(t, newSim(t, 0, 1), g, vol1, vol2) // writes counter floors (9,9)
		return s, g
	}
	t.Run("matching grant", func(t *testing.T) {
		s, g := setup(t)
		mustPromise(t, s, pred, promiseFor(t, pred, 9, 9, 9, 1), g, Accepted)
		f, err := s.Floor(Lineage{cluster1, gen1, vol2})
		if err != nil || f.Promise == nil || f.Counter == nil {
			t.Fatalf("floor %+v %v", f, err)
		}
	})
	t.Run("no coordination", func(t *testing.T) {
		s, _ := setup(t)
		mustPromise(t, s, pred, promiseFor(t, pred, 9, 9, 9, 1), nil, WaitingCoordination)
		mustPromise(t, s, pred, promiseFor(t, pred, 9, 9, 9, 1), &grants{err: coord.ErrUnavailable}, WaitingCoordination)
	})
	for name, mut := range map[string]func(g *grants){
		"grant epoch moved":   func(g *grants) { g.set(vol2, id(0x51), 10, 9) },
		"grant term moved":    func(g *grants) { g.set(vol2, id(0x51), 9, 10) },
		"grant configuration": func(g *grants) { g.set(vol2, id(0x77), 9, 9) },
		"grant missing":       func(g *grants) { delete(g.m, vol2) },
	} {
		t.Run(name, func(t *testing.T) {
			s, g := setup(t)
			mut(g)
			mustPromise(t, s, pred, promiseFor(t, pred, 9, 9, 9, 1), g, Superseded)
			if f, _ := s.Floor(Lineage{cluster1, gen1, vol1}); f.Promise != nil {
				t.Fatal("promise written for a volume although another failed")
			}
		})
	}
	if _, err := (&Store{}).Promise(ctx, pred, promiseFor(t, pred, 9, 9, 9, 1), nil); err == nil {
		t.Fatal("unopened store accepted")
	}
}

func TestClosed(t *testing.T) {
	pred := authority(5, vol1)
	succ := authority(6, vol1)
	s := openReady(t, newSim(t, 0, 1), noGrants(), vol1)
	if err := s.Closed(pred); err != nil {
		t.Fatalf("open authority refused: %v", err)
	}
	mustPromise(t, s, pred, promiseFor(t, pred, 9, 6, 6, 1), nil, Accepted)
	if err := s.Closed(pred); !errors.Is(err, ErrClosed) {
		t.Fatalf("predecessor still open: %v", err)
	}
	if err := s.Closed(succ); err != nil {
		t.Fatalf("successor at the promise epoch refused: %v", err)
	}
	if err := s.Closed(authority(6, vol2)); !errors.Is(err, ErrIncomplete) {
		t.Fatalf("unreconciled volume: %v", err)
	}
}

// TestDuplicateOnlyAtTop: a retried promise below a later counter floor is
// superseded, not a duplicate (decided 2026-12-12, RC07 implementation notes).
func TestDuplicateOnlyAtTop(t *testing.T) {
	pred := authority(5, vol1)
	sim := newSim(t, 0, 1)
	s := openReady(t, sim, noGrants(), vol1)
	p := promiseFor(t, pred, 9, 6, 6, 1)
	mustPromise(t, s, pred, p, nil, Accepted)
	g := noGrants()
	g.set(vol1, id(0x50), 8, 8)
	s2, err := Open(context.Background(), sim, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if st, err := s2.Startup(context.Background(), l1, nil, g); err != nil || st != StartupRecoveryOnly {
		t.Fatalf("startup %v %v", st, err)
	}
	r := mustPromise(t, s2, pred, p, g, Superseded)
	if r.Epoch != 8 || r.Term != 8 {
		t.Fatalf("superseded floor (%d,%d)", r.Epoch, r.Term)
	}
}

// TestCombinePrecedence pins CONFLICT > NEEDS_OPERATOR > SUPERSEDED across
// volumes (RC07 note "All or nothing"; review round 1, NON-BLOCKING 1).
func TestCombinePrecedence(t *testing.T) {
	pred1, pred3 := authority(5, vol1), authority(5, vol2)
	pred2 := authority(5, vol1, vol2)
	for name, c := range map[string]struct {
		e1, t1 uint64
		cand   uint64
		want   Outcome
	}{
		"conflict over superseded":       {10, 10, 10, Conflict},
		"needs operator over superseded": {math.MaxUint64, 20, 11, NeedsOperator},
	} {
		t.Run(name, func(t *testing.T) {
			s := openReady(t, newSim(t, 0, 1), noGrants(), vol1, vol2)
			mustPromise(t, s, pred1, promiseFor(t, pred1, 7, c.e1, c.t1, 1), nil, Accepted)
			mustPromise(t, s, pred3, promiseFor(t, pred3, 6, 12, 12, 1), nil, Accepted)
			mustPromise(t, s, pred2, promiseFor(t, pred2, 8, c.cand, c.cand, 1), nil, c.want)
		})
	}
}

// TestCounterMatchSkipsPromiseTop: a volume whose top is a promise above an
// older counter file is not checked against that counter's configuration
// (review round 1, NON-BLOCKING 2).
func TestCounterMatchSkipsPromiseTop(t *testing.T) {
	ctx := context.Background()
	sim := newSim(t, 0, 1)
	s, err := Open(ctx, sim, cfg)
	if err != nil {
		t.Fatal(err)
	}
	g := noGrants()
	g.set(vol1, id(0x50), 9, 9)
	g.set(vol2, id(0x60), 7, 7)
	for _, v := range []([16]byte){vol1, vol2} {
		if st, err := s.Startup(ctx, Lineage{cluster1, gen1, v}, nil, g); err != nil || st != StartupRecoveryOnly {
			t.Fatalf("startup %v %v", st, err)
		}
	}
	pv2 := authority(5, vol2)
	mustPromise(t, s, pv2, promiseFor(t, pv2, 6, 8, 8, 1), nil, Accepted)
	g.set(vol2, id(0x61), 9, 9) // the new allocation's fresh configuration
	pred := authority(5, vol1, vol2)
	mustPromise(t, s, pred, promiseFor(t, pred, 9, 9, 9, 1), g, Accepted)
}

// The refusal does not depend on the order of the volumes: a floor that
// explains it comes before a registry revision, and the counter floor whose
// grant does not match before a volume that is below the promise.
func TestRefusalWhateverTheOrder(t *testing.T) {
	both := authority(1, vol1, vol2)
	for _, high := range []record.UUID{vol1, vol2} {
		s := openReady(t, newSim(t, 0, 1), noGrants(), vol1, vol2)
		for _, v := range []record.UUID{vol1, vol2} {
			one := authority(1, v)
			if v == high {
				mustPromise(t, s, one, promiseFor(t, one, 7, 9, 9, 1), nil, Accepted)
			} else {
				mustPromise(t, s, one, promiseFor(t, one, 8, 2, 2, 4), nil, Accepted)
			}
		}
		if r := mustPromise(t, s, both, promiseFor(t, both, 9, 5, 5, 3), nil, Superseded); r.Epoch != 9 || r.Term != 9 {
			t.Fatalf("superseded by (%d,%d)", r.Epoch, r.Term)
		}

		g := noGrants()
		g.set(high, id(0x50), 5, 5) // the other volume has no grant, and floor 0
		s = openReady(t, newSim(t, 0, 1), g, vol1, vol2)
		if r := mustPromise(t, s, both, promiseFor(t, both, 9, 5, 5, 3), g, Superseded); r.Epoch != 5 || r.Term != 5 {
			t.Fatalf("no grant: superseded by (%d,%d)", r.Epoch, r.Term)
		}
	}
}

// A promise that was refused for its registry revision stays refused when the
// next start finds the attempt's own grant in etcd (Allocate or Activate wrote
// it; a reservation alone writes none) and writes it as a counter floor. The bound is the revision of the promise that is kept.
func TestLowRevisionAtACounterFloor(t *testing.T) {
	both := authority(1, vol1, vol2)
	for _, kept := range []record.UUID{vol1, vol2} { // the other volume holds no promise
		sim, one, g := newSim(t, 0, 1), authority(1, kept), noGrants()
		s := openReady(t, sim, g, vol1, vol2)
		mustPromise(t, s, one, promiseFor(t, one, 8, 2, 2, 4), g, Accepted)
		mustPromise(t, s, both, promiseFor(t, both, 9, 5, 5, 3), g, LowRevision)
		g.set(vol1, id(0x50), 5, 5)
		g.set(vol2, id(0x51), 5, 5)
		for range 2 { // the second start finds the counter floor on disk
			s = openReady(t, sim, g, vol1, vol2)
			for _, reader := range []GrantReader{g, nil} { // no grant is needed for it
				if r, err := s.Promise(t.Context(), both, promiseFor(t, both, 9, 5, 5, 3), reader); err != nil || r.Outcome != LowRevision || r.Epoch != 5 || r.Term != 5 {
					t.Fatalf("after a restart: %+v, %v", r, err)
				}
			}
		}
		mustPromise(t, s, both, promiseFor(t, both, 9, 5, 5, 4), g, Accepted)
	}
}
